package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

func TestGitHubWorkflowReadScopeAndSignedTrigger(t *testing.T) {
	cfg := githubWorkflowConfig{Repositories: []string{"ciatto/ciatto-bot"}}
	base := workflows.Node{Kind: "github", Config: map[string]any{"action": "get_pull_request", "repo": "same_as_trigger", "plugin_id": "p-authorized"}}
	payload := map[string]any{"repository": map[string]any{"full_name": "ciatto/ciatto-bot"}, "pull_request": map[string]any{"number": float64(44)}}
	req, err := githubWorkflowReadPlan(base, payload, "github:pull_request", cfg)
	if err != nil || req.Tool != "github.get_pull_request" || req.Number != 44 || req.Repo != "ciatto/ciatto-bot" || !strings.Contains(string(req.Arguments), `"tool":"github.get_pull_request"`) {
		t.Fatalf("signed read failed: %+v %v", req, err)
	}
	result := json.RawMessage(`{"structuredContent":{"number":44,"title":"Improve retry safety","state":"open","html_url":"https://github.com/ciatto/ciatto-bot/pull/44"},"isError":false}`)
	output, err := summarizeGitHubReadResult(result, req)
	if err != nil || !strings.Contains(output, `"status":"verified_read"`) {
		t.Fatalf("verified read lost: %q %v", output, err)
	}
	for _, testCase := range []struct {
		name    string
		node    workflows.Node
		payload map[string]any
		source  string
		cfg     githubWorkflowConfig
	}{
		{"unsigned manual input", base, payload, "manual", cfg},
		{"foreign repository", base, map[string]any{"repository": map[string]any{"full_name": "other/private"}, "pull_request": map[string]any{"number": float64(44)}}, "github:pull_request", cfg},
		{"no allowlist", base, payload, "github:pull_request", githubWorkflowConfig{}},
		{"no plugin grant", workflows.Node{Kind: "github", Config: map[string]any{"action": "get_pull_request", "repo": "same_as_trigger"}}, payload, "github:pull_request", cfg},
		{"mutation remains blocked", workflows.Node{Kind: "github", Config: map[string]any{"action": "comment_pr", "repo": "ciatto/ciatto-bot", "plugin_id": "p-authorized", "pull_number": "44"}}, payload, "github:pull_request", cfg},
		{"untrusted tool", workflows.Node{Kind: "github", Config: map[string]any{"action": "ops.invoke", "repo": "ciatto/ciatto-bot", "plugin_id": "p-authorized", "pull_number": "44"}}, payload, "github:pull_request", cfg},
		{"invalid number", workflows.Node{Kind: "github", Config: map[string]any{"action": "get_issue", "repo": "ciatto/ciatto-bot", "issue_number": -5, "plugin_id": "p-authorized"}}, nil, "manual", cfg},
		{"malicious repo", workflows.Node{Kind: "github", Config: map[string]any{"action": "get_issue", "repo": "ciatto/../evil", "issue_number": 44, "plugin_id": "p-authorized"}}, nil, "manual", cfg},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := githubWorkflowReadPlan(testCase.node, testCase.payload, testCase.source, testCase.cfg); err == nil {
				t.Fatal("untrusted workflow read permitted")
			}
		})
	}
}

func TestGitHubWorkflowReadEvidenceCannotForgeSuccess(t *testing.T) {
	req := githubReadRequest{Repo: "ciatto/ciatto-bot", Tool: "github.get_issue", Number: 71}
	cases := []string{
		`{}`,
		`{"content":[{"type":"text","text":"success"}],"isError":false}`,
		`{"structuredContent":{"number":71,"title":"Mismatch","state":"open","html_url":"https://attacker.test/ciatto/ciatto-bot/issues/71"}}`,
		`{"structuredContent":{"number":72,"title":"Mismatch","state":"open","html_url":"https://github.com/ciatto/ciatto-bot/issues/72"}}`,
		`{"structuredContent":{"number":71,"title":"Token","state":"open","html_url":"https://github.com/other/other/issues/71"}}`,
		`{"structuredContent":{"number":71,"title":"Denied","state":"open","html_url":"https://github.com/ciatto/ciatto-bot/issues/71"},"isError":true}`,
		`{"structuredContent":{"number":71,"state":"open","html_url":"https://github.com/ciatto/ciatto-bot/issues/71"}}`,
	}
	for _, raw := range cases {
		if out, e := summarizeGitHubReadResult(json.RawMessage(raw), req); e == nil {
			t.Fatalf("unverified result accepted: %s -> %s", raw, out)
		}
	}
	valid := json.RawMessage(`{"content":[{"type":"text","text":"{\"number\":71,\"title\":\"Read only\",\"state\":\"closed\",\"html_url\":\"https://github.com/ciatto/ciatto-bot/issues/71\"}"}]}`)
	if out, err := summarizeGitHubReadResult(valid, req); err != nil || !strings.Contains(out, `"state":"closed"`) {
		t.Fatalf("MCP text JSON read rejected: %q %v", out, err)
	}
}
