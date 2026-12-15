package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

// GitHub workflow reads deliberately use only the canonical Ciatto Ops read
// router and a tool explicitly granted to the workflow's bot. Never turn
// a webhook payload or an untrusted node configuration into a write tool.
type githubReadRequest struct {
	PluginID  string
	Tool      string
	Repo      string
	Number    int
	Arguments json.RawMessage
}

func validGitHubReadRepo(repo string) bool {
	return githubRepoPattern.MatchString(repo) && !strings.Contains(repo, "..") && !strings.HasPrefix(repo, ".")
}

func githubWorkflowReadPlan(node workflows.Node, input map[string]any, source string, cfg githubWorkflowConfig) (githubReadRequest, error) {
	if node.Kind != "github" {
		return githubReadRequest{}, errors.New("GITHUB_READ_ONLY: node type mismatch")
	}
	action := stringCfg(node.Config, "action")
	var tool, numberKey string
	switch action {
	case "get_issue":
		tool, numberKey = "github.get_issue", "issue_number"
	case "get_pull_request":
		tool, numberKey = "github.get_pull_request", "pull_number"
	default:
		return githubReadRequest{}, errors.New("GITHUB_ACTION_NOT_CONNECTED: GitHub mutation requires owner approval and durable external receipt")
	}
	pluginID := strings.TrimSpace(stringCfg(node.Config, "plugin_id"))
	if pluginID == "" || len(pluginID) > 140 {
		return githubReadRequest{}, errors.New("GITHUB_READ_PLUGIN_REQUIRED: configure a granted Ciatto Ops connector")
	}
	if len(cfg.Repositories) == 0 {
		return githubReadRequest{}, errors.New("GITHUB_REPOSITORY_ALLOWLIST_REQUIRED: configure approved repositories")
	}
	repo := strings.TrimSpace(stringCfg(node.Config, "repo"))
	if repo == "same_as_trigger" {
		if !strings.HasPrefix(source, "github:") {
			return githubReadRequest{}, errors.New("GITHUB_SIGNED_TRIGGER_REQUIRED")
		}
		info, ok := input["repository"].(map[string]any)
		if !ok {
			return githubReadRequest{}, errors.New("GITHUB_SIGNED_REPOSITORY_MISSING")
		}
		repo, _ = info["full_name"].(string)
	}
	if !validGitHubReadRepo(repo) {
		return githubReadRequest{}, errors.New("GITHUB_REPOSITORY_INVALID")
	}
	if !githubRepositoryAllowed(cfg.Repositories, map[string]any{"repository": map[string]any{"full_name": repo}}) {
		return githubReadRequest{}, errors.New("GITHUB_REPOSITORY_DENIED")
	}
	number, err := githubWorkflowReadNumber(node.Config[numberKey])
	if err != nil && strings.HasPrefix(source, "github:") {
		// Do not infer an issue or PR number from arbitrary webhook fields.
		key := "issue"
		if action == "get_pull_request" {
			key = "pull_request"
		}
		obj, ok := input[key].(map[string]any)
		if ok {
			number, err = githubWorkflowReadNumber(obj["number"])
		}
	}
	if err != nil {
		return githubReadRequest{}, errors.New("GITHUB_ITEM_NUMBER_REQUIRED")
	}
	owner, name, _ := strings.Cut(repo, "/")
	params := map[string]any{"owner": owner, "repo": name, numberKey: number}
	args, _ := json.Marshal(map[string]any{"tool": tool, "arguments": params})
	return githubReadRequest{PluginID: pluginID, Tool: tool, Repo: repo, Number: number, Arguments: args}, nil
}

func githubWorkflowReadNumber(v any) (int, error) {
	var n int
	switch value := v.(type) {
	case int:
		n = value
	case float64:
		if value != float64(int64(value)) {
			return 0, errInvalid
		}
		n = int(value)
	case json.Number:
		k, err := strconv.Atoi(string(value))
		if err != nil {
			return 0, errInvalid
		}
		n = k
	case string:
		k, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return 0, errInvalid
		}
		n = k
	default:
		return 0, errInvalid
	}
	if n <= 0 || n > 1_000_000_000 {
		return 0, errInvalid
	}
	return n, nil
}

func summarizeGitHubReadResult(raw json.RawMessage, requested githubReadRequest) (string, error) {
	evidence, err := normalizePluginCallResult(raw)
	if err != nil || evidence.IsError || evidence.Truncated {
		return "", errors.New("GITHUB_READ_FAILED: connector result is missing, failed or truncated")
	}
	var obj map[string]any
	candidates := []string{string(evidence.Structured), evidence.Text}
	for _, payload := range candidates {
		if json.Unmarshal([]byte(payload), &obj) == nil && len(obj) > 0 {
			break
		}
	}
	if len(obj) == 0 {
		return "", errors.New("GITHUB_READ_UNVERIFIED: connector returned no structured evidence")
	}
	// Some MCP connectors return the tool output as nested JSON data.
	if nested, ok := obj["data"].(map[string]any); ok {
		obj = nested
	}
	n, err := githubWorkflowReadNumber(obj["number"])
	if err != nil || n != requested.Number {
		return "", errors.New("GITHUB_READ_UNVERIFIED: issue/PR number mismatched")
	}
	title, _ := obj["title"].(string)
	state, _ := obj["state"].(string)
	link, _ := obj["html_url"].(string)
	if len(title) == 0 || len(title) > 350 || len(state) > 80 || link == "" {
		return "", errors.New("GITHUB_READ_UNVERIFIED: incomplete GitHub metadata")
	}
	parsed, err := url.Parse(link)
	path := strings.TrimSuffix(strings.ToLower(parsed.Path), "/")
	expected := "/" + strings.ToLower(requested.Repo)
	if requested.Tool == "github.get_issue" {
		expected += "/issues/"
	} else {
		expected += "/pull/"
	}
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || path != expected+strconv.Itoa(n) {
		return "", errors.New("GITHUB_READ_UNVERIFIED: GitHub URL does not match approved target")
	}
	out, _ := json.Marshal(map[string]any{"status": "verified_read", "action": requested.Tool, "repository": requested.Repo, "number": n, "title": title, "state": state, "url": link})
	return string(out), nil
}

func (a *application) workflowGithubRead(ctx context.Context, ws, wfID, botID, source string, node workflows.Node, input map[string]any) (string, error) {
	return a.workflowGithubReadWithClient(ctx, ws, wfID, botID, source, node, input, safeHTTP())
}

// The injectable client is only for isolated integration tests. Production
// always selects safeHTTP and never accepts a transport from node config.
func (a *application) workflowGithubReadWithClient(ctx context.Context, ws, wfID, botID, source string, node workflows.Node, input map[string]any, httpClient *http.Client) (string, error) {
	var raw json.RawMessage
	if err := a.db.pool.QueryRow(ctx, "SELECT github_config FROM bot_workflows WHERE workspace_id=$1 AND id=$2", ws, wfID).Scan(&raw); err != nil {
		return "", errInvalid
	}
	var cfg githubWorkflowConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return "", errors.New("GITHUB_CONFIG_UNAVAILABLE")
	}
	request, err := githubWorkflowReadPlan(node, input, source, cfg)
	if err != nil {
		return "", err
	}
	if botID == "" {
		return "", errors.New("GITHUB_BOT_REQUIRED")
	}
	var endpoint string
	if err = a.db.pool.QueryRow(ctx, "SELECT endpoint FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", ws, request.PluginID).Scan(&endpoint); err != nil || !canonicalCiattoOpsEndpoint(endpoint) {
		return "", errors.New("GITHUB_CANONICAL_OPS_REQUIRED")
	}
	// callPlugin verifies the live plugin tool catalog, bot-specific grants,
	// server-side OAuth credentials and re-checks revocation before dispatch.
	response, err := a.callPluginWithClient(ctx, ws, botID, request.PluginID, "ops.invoke_read", request.Arguments, nil, httpClient)
	if err != nil {
		return "", fmt.Errorf("GITHUB_READ_FAILED: %w", err)
	}
	return summarizeGitHubReadResult(response, request)
}
