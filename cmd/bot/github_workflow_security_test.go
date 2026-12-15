package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestGitHubEventVocabularyRejectsUnknownEvents(t *testing.T) {
	if !githubSupportedEvents["issues"] || !githubSupportedEvents["pull_request"] || !githubSupportedEvents["push"] {
		t.Fatal("legitimate GitHub events missing from allowlist")
	}
	for _, unknown := range []string{"pull_request.opened", "made_up_webhook", "", "PUSH"} {
		if githubSupportedEvents[unknown] {
			t.Fatalf("invalid event %q accepted", unknown)
		}
	}
}

func TestGithubRepositoryFilter(t *testing.T) {
	in := map[string]any{"repository": map[string]any{"full_name": "Ciatto/CIATTO-AI"}}
	if !githubRepositoryAllowed([]string{"ciatto/ciatto-bot", "ciatto/ciatto-ai"}, in) {
		t.Fatal("configured second repo was ignored")
	}
	if githubRepositoryAllowed([]string{"ciatto/ciatto-bot"}, in) {
		t.Fatal("unconfigured repository admitted")
	}
	if githubRepositoryAllowed([]string{"ciatto/ciatto-ai"}, map[string]any{}) {
		t.Fatal("missing repository admitted")
	}
	if !githubRepositoryAllowed(nil, in) {
		t.Fatal("legacy signed workflow with no repository filter stopped")
	}
}

func TestGithubWorkflowMultiRepoSignedAndSecretEncrypted(t *testing.T) {
	a, srv, client := testParityApp(t)
	v3LocalAuth(t, client, srv.URL)
	reqBody := map[string]any{
		"name": "Multi GitHub", "trigger_kind": "github",
		"github_config": map[string]any{
			"events":       []string{"push", "pull_request"},
			"repositories": []string{"ciatto/ciatto-bot", "ciatto/ciatto-ai"},
		},
		"nodes": []map[string]any{{"id": "tr", "kind": "trigger", "label": "Github"}},
		"edges": []map[string]any{},
	}
	response := doJSONReq(t, client, srv.URL, http.MethodPost, "/api/workflows", reqBody)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d", response.StatusCode)
	}
	var created struct {
		Workflow            workflowView `json:"workflow"`
		GitHubWebhookSecret string       `json:"github_webhook_secret"`
	}
	v3DecodeJSON(t, response, &created)
	if len(created.GitHubWebhookSecret) < 24 || created.Workflow.ID == "" {
		t.Fatal("workflow did not return one-time github signing credential")
	}
	if strings.Contains(string(created.Workflow.GitHubConfig), created.GitHubWebhookSecret) ||
		strings.Contains(string(created.Workflow.GitHubConfig), "webhook_secret_sealed") {
		t.Fatal("secret leaked in workflow response")
	}
	var persisted []byte
	if err := a.db.pool.QueryRow(t.Context(), "SELECT github_config FROM bot_workflows WHERE id=$1", created.Workflow.ID).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(persisted, []byte("webhook_secret_sealed")) || bytes.Contains(persisted, []byte(created.GitHubWebhookSecret)) {
		t.Fatal("github signing key was not encrypted at rest")
	}
	webhook := func(ev string, payload []byte, signature string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/webhooks/github/"+created.Workflow.ID, bytes.NewReader(payload))
		req.Header.Set("X-GitHub-Event", ev)
		req.Header.Set("X-GitHub-Delivery", "842fa9de-22c7-4b97-8875-59401a5c1e01")
		if signature != "" {
			req.Header.Set("X-Hub-Signature-256", signature)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&v)
		resp.Body.Close()
		return resp.StatusCode, v
	}
	sign := func(body []byte) string {
		h := hmac.New(sha256.New, []byte(created.GitHubWebhookSecret))
		h.Write(body)
		return "sha256=" + hex.EncodeToString(h.Sum(nil))
	}
	allowed := []byte(`{"repository":{"full_name":"CIATTO/CIATTO-AI"},"ref":"refs/heads/main"}`)
	if status, _ := webhook("push", allowed, ""); status != http.StatusUnauthorized {
		t.Fatalf("unsigned GitHub request accepted: %d", status)
	}
	if status, _ := webhook("push", allowed, "sha256="+strings.Repeat("0", 64)); status != http.StatusUnauthorized {
		t.Fatalf("wrong signature accepted: %d", status)
	}
	if status, _ := webhook("", allowed, sign(allowed)); status != http.StatusBadRequest {
		t.Fatalf("missing event header accepted: %d", status)
	}
	if status, out := webhook("issues", allowed, sign(allowed)); status != http.StatusOK || out["ignored"] != true {
		t.Fatalf("unconfigured event accepted: %d %+v", status, out)
	}
	foreign := []byte(`{"repository":{"full_name":"outsider/other"},"ref":"refs/heads/main"}`)
	if status, out := webhook("push", foreign, sign(foreign)); status != http.StatusOK || out["ignored"] != true {
		t.Fatalf("unconfigured repository accepted: %d %+v", status, out)
	}
	if status, out := webhook("push", allowed, sign(allowed)); status != http.StatusOK || out["status"] != "succeeded" {
		t.Fatalf("configured second repository did not execute: %d %+v", status, out)
	}
	var count int
	if err := a.db.pool.QueryRow(t.Context(), "SELECT count(*) FROM bot_workflow_runs WHERE workflow_id=$1", created.Workflow.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("ignored GitHub events wrote runs: count=%d err=%v", count, err)
	}
	reqBody["id"] = created.Workflow.ID
	response = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/workflows", reqBody)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("edit status=%d", response.StatusCode)
	}
	var edited struct {
		GitHubWebhookSecret string `json:"github_webhook_secret"`
	}
	v3DecodeJSON(t, response, &edited)
	if edited.GitHubWebhookSecret != "" {
		t.Fatal("workflow edit rotated signing secret without operator action")
	}
	if status, _ := webhook("push", allowed, sign(allowed)); status != http.StatusOK {
		t.Fatalf("saved workflow signing key changed: %d", status)
	}
	// Credentials may only be sent once, never by the workflow-list endpoint.
	response = doJSONReq(t, client, srv.URL, http.MethodGet, "/api/workflows", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatal(response.StatusCode)
	}
	var listed map[string]any
	v3DecodeJSON(t, response, &listed)
	raw, _ := json.Marshal(listed)
	if bytes.Contains(raw, []byte(created.GitHubWebhookSecret)) || bytes.Contains(raw, []byte("webhook_secret_sealed")) {
		t.Fatal("secret leaked through workflow listing")
	}
}

func TestGitHubWebhookRejectsOldUnsignedConfiguration(t *testing.T) {
	app, srv, client := testParityApp(t)
	v3LocalAuth(t, client, srv.URL)
	res := doJSONReq(t, client, srv.URL, http.MethodPost, "/api/workflows", map[string]any{
		"name": "Unsigned Legacy", "trigger_kind": "github",
		"nodes": []map[string]any{{"id": "tr", "kind": "trigger", "label": "GitHub"}},
		"edges": []map[string]any{},
	})
	var created struct {
		Workflow struct {
			ID string `json:"id"`
		} `json:"workflow"`
	}
	v3DecodeJSON(t, res, &created)
	_, err := app.db.pool.Exec(t.Context(), `UPDATE bot_workflows SET github_config='{"events":["push"]}'::jsonb WHERE id=$1`, created.Workflow.ID)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/webhooks/github/"+created.Workflow.ID, strings.NewReader(`{"repository":{"full_name":"owner/repo"}}`))
	req.Header.Set("X-GitHub-Event", "push")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned legacy webhook runs code: status=%d", resp.StatusCode)
	}
}
