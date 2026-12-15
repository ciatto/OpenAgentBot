package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type githubWorkflowConfig struct {
	WebhookSecret       string   `json:"webhook_secret,omitempty"` // legacy or inbound-only; never emit to clients
	WebhookSecretSealed string   `json:"webhook_secret_sealed,omitempty"`
	Events              []string `json:"events,omitempty"`
	Repositories        []string `json:"repositories,omitempty"`
}

var githubRepoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
var githubEventPattern = regexp.MustCompile(`^[a-z][a-z_]{0,50}$`)

// GitHub delivers a finite event vocabulary. Reject typos such as
// "pull_request.opened" at save time instead of silently creating workflows
// that never execute. Action subtypes are inside the signed JSON payload.
var githubSupportedEvents = map[string]bool{
	"push": true, "pull_request": true, "pull_request_review": true,
	"pull_request_review_comment": true, "issues": true, "issue_comment": true,
	"release": true, "workflow_run": true, "check_run": true, "check_suite": true,
	"create": true, "delete": true, "fork": true, "star": true, "watch": true,
	"status": true, "deployment": true, "deployment_status": true,
	"discussion": true, "discussion_comment": true, "repository": true,
	"repository_dispatch": true, "ping": true, "label": true, "member": true,
	"commit_comment": true, "branch_protection_rule": true,
}

func (a *application) prepareGithubWorkflowConfig(ctx context.Context, workspace, workflowID string, raw json.RawMessage) (json.RawMessage, string, error) {
	var cfg githubWorkflowConfig
	if len(raw) > 0 && json.Unmarshal(raw, &cfg) != nil {
		return nil, "", fmt.Errorf("configuração GitHub inválida")
	}
	// Ciphertexts are only inherited from an existing DB row; clients must
	// never supply arbitrary encrypted credentials.
	if cfg.WebhookSecretSealed != "" {
		return nil, "", fmt.Errorf("segredo interno do GitHub não é editável")
	}
	if len(cfg.Events) > 20 || len(cfg.Repositories) > 20 {
		return nil, "", fmt.Errorf("limite de 20 eventos e 20 repositórios")
	}
	seenEvents := map[string]bool{}
	for i, event := range cfg.Events {
		event = strings.ToLower(strings.TrimSpace(event))
		if !githubEventPattern.MatchString(event) || !githubSupportedEvents[event] || seenEvents[event] {
			return nil, "", fmt.Errorf("evento GitHub inválido ou duplicado")
		}
		seenEvents[event] = true
		cfg.Events[i] = event
	}
	seenRepos := map[string]bool{}
	for i, repo := range cfg.Repositories {
		repo = strings.TrimSpace(repo)
		normalized := strings.ToLower(repo)
		if !githubRepoPattern.MatchString(repo) || seenRepos[normalized] ||
			strings.HasPrefix(repo, ".") || strings.Contains(repo, "..") {
			return nil, "", fmt.Errorf("repositório GitHub inválido ou duplicado")
		}
		seenRepos[normalized] = true
		cfg.Repositories[i] = repo
	}
	var oldRaw []byte
	// Keep the signing key on edits, including when an older UI does not
	// include it. Never allow a caller to directly inject ciphertext.
	if e := a.db.pool.QueryRow(ctx, `SELECT github_config FROM bot_workflows WHERE workspace_id=$1 AND id=$2`, workspace, workflowID).Scan(&oldRaw); e == nil {
		var previous githubWorkflowConfig
		if json.Unmarshal(oldRaw, &previous) == nil {
			if cfg.WebhookSecret == "" {
				cfg.WebhookSecretSealed = previous.WebhookSecretSealed
				cfg.WebhookSecret = previous.WebhookSecret
			}
		}
	}
	rawOnce := ""
	if cfg.WebhookSecretSealed == "" {
		if cfg.WebhookSecret == "" {
			token, err := randomID(24)
			if err != nil {
				return nil, "", err
			}
			cfg.WebhookSecret = "ghsec_" + token
			rawOnce = cfg.WebhookSecret
		}
		if len(cfg.WebhookSecret) < 16 || len(cfg.WebhookSecret) > 256 {
			return nil, "", fmt.Errorf("segredo GitHub inválido")
		}
		sealed, err := a.db.seal(cfg.WebhookSecret, workspace+":github-workflow:"+workflowID)
		if err != nil {
			return nil, "", err
		}
		cfg.WebhookSecretSealed = base64.StdEncoding.EncodeToString(sealed)
	}
	cfg.WebhookSecret = ""
	out, err := json.Marshal(cfg)
	return out, rawOnce, err
}

func (a *application) githubWorkflowSecret(workspace, workflowID string, raw []byte) (string, githubWorkflowConfig, error) {
	var cfg githubWorkflowConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", cfg, err
	}
	if cfg.WebhookSecretSealed == "" {
		// Existing raw credentials still verify. All newly saved workflows
		// replace them with encrypted material.
		if len(cfg.WebhookSecret) < 16 {
			return "", cfg, fmt.Errorf("GitHub webhook não possui segredo")
		}
		return cfg.WebhookSecret, cfg, nil
	}
	ciphertext, err := base64.StdEncoding.DecodeString(cfg.WebhookSecretSealed)
	if err != nil {
		return "", cfg, err
	}
	secret, err := a.db.open(ciphertext, workspace+":github-workflow:"+workflowID)
	if err != nil || len(secret) < 16 {
		return "", cfg, fmt.Errorf("segredo GitHub indisponível")
	}
	return secret, cfg, nil
}

func sanitizedGithubWorkflowConfig(raw json.RawMessage) json.RawMessage {
	var cfg githubWorkflowConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return json.RawMessage(`{}`)
	}
	cfg.WebhookSecret = ""
	cfg.WebhookSecretSealed = ""
	b, err := json.Marshal(cfg)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

func githubRepositoryAllowed(repos []string, payload map[string]any) bool {
	if len(repos) == 0 {
		return true
	}
	repository, ok := payload["repository"].(map[string]any)
	if !ok {
		return false
	}
	fullName, ok := repository["full_name"].(string)
	if !ok {
		return false
	}
	for _, allowed := range repos {
		if strings.EqualFold(strings.TrimSpace(fullName), allowed) {
			return true
		}
	}
	return false
}
