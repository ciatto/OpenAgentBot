package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
)

func TestGithubDeliveryClaimIdempotentAndReplaysCannotChangeHeader(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	wf := newID("wf")
	_, err := a.db.pool.Exec(ctx, `
 INSERT INTO bot_workflows(workspace_id,id,name,bot_id,trigger_kind,nodes,edges)
 VALUES($1,$2,'one-shot','ciatto','github','[]'::jsonb,'[]'::jsonb)`, who.workspace, wf)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"repository":{"full_name":"ciatto/ciatto-bot"},"action":"opened"}`)
	delivery := "842fa9de-22c7-4b97-8875-59401a5c1e01"
	item, duplicate, err := a.claimGithubWebhookDelivery(ctx, who.workspace, wf, delivery, "pull_request", body)
	if err != nil || duplicate || item.Status != "claimed" {
		t.Fatalf("new claim: %+v duplicate=%v %v", item, duplicate, err)
	}
	if err := a.finalizeGithubWebhookDelivery(ctx, who.workspace, wf, delivery, "run_123", "awaiting_approval"); err != nil {
		t.Fatal(err)
	}
	second, duplicate, err := a.claimGithubWebhookDelivery(ctx, who.workspace, wf, delivery, "pull_request", body)
	if err != nil || !duplicate || second.RunID != "run_123" || second.Status != "recorded" {
		t.Fatalf("duplicate claim produced a new run: %+v %v %v", second, duplicate, err)
	}
	// New forged unsigned delivery header, identical HMAC-signed bytes: same claim.
	alternate, duplicate, err := a.claimGithubWebhookDelivery(ctx, who.workspace, wf, "842fa9de-22c7-4b97-8875-59401a5c1e02", "pull_request", body)
	if err != nil || !duplicate || alternate.DeliveryID != delivery {
		t.Fatalf("modified header bypassed signed-body idempotency: %+v %v %v", alternate, duplicate, err)
	}
	altered := []byte(`{"repository":{"full_name":"foreign/private"},"action":"opened"}`)
	if _, _, err = a.claimGithubWebhookDelivery(ctx, who.workspace, wf, delivery, "pull_request", altered); err == nil {
		t.Fatal("same delivery ID reused with different body")
	}
	if err := a.finalizeGithubWebhookDelivery(ctx, who.workspace, wf, delivery, "run_456", "succeeded"); err == nil {
		t.Fatal("finalized delivery was overwritten")
	}
	var count int
	if err := a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_github_deliveries WHERE workspace_id=$1 AND workflow_id=$2", who.workspace, wf).Scan(&count); err != nil || count != 1 {
		t.Fatalf("replay inserted multiple claims: %d %v", count, err)
	}
	other := testActor(t, a)
	otherWf := newID("wf")
	_, err = a.db.pool.Exec(ctx, `INSERT INTO bot_workflows(workspace_id,id,name,bot_id,trigger_kind,nodes,edges)
 VALUES($1,$2,'other tenant','ciatto','github','[]'::jsonb,'[]'::jsonb)`, other.workspace, otherWf)
	if err != nil {
		t.Fatal(err)
	}
	if _, duplicate, err = a.claimGithubWebhookDelivery(ctx, other.workspace, otherWf, delivery, "pull_request", body); err != nil || duplicate {
		t.Fatalf("one workspace blocked another: %v dup=%v", err, duplicate)
	}
}

func TestGitHubWebhookRefusesAbsentDeliveryAndDeduplicatesSignedEvents(t *testing.T) {
	a, srv, client := testParityApp(t)
	v3LocalAuth(t, client, srv.URL)
	resp := doJSONReq(t, client, srv.URL, "POST", "/api/workflows", map[string]any{
		"name": "Signed github delivery", "trigger_kind": "github",
		"github_config": map[string]any{"events": []string{"push"}, "repositories": []string{"ciatto/ciatto-bot"}},
		"nodes":         []map[string]any{{"id": "tr", "kind": "trigger", "label": "repo"}},
		"edges":         []map[string]any{},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("workflow create %d", resp.StatusCode)
	}
	var created struct {
		Workflow            workflowView `json:"workflow"`
		GitHubWebhookSecret string       `json:"github_webhook_secret"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	payload := []byte(`{"repository":{"full_name":"ciatto/ciatto-bot"},"ref":"refs/heads/main"}`)
	mac := hmac.New(sha256.New, []byte(created.GitHubWebhookSecret))
	mac.Write(payload)
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	webhook := func(delivery string, content []byte) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/webhooks/github/"+created.Workflow.ID, bytes.NewReader(content))
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-Hub-Signature-256", signature)
		if delivery != "" {
			req.Header.Set("X-GitHub-Delivery", delivery)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var decoded map[string]any
		_ = json.NewDecoder(res.Body).Decode(&decoded)
		return res.StatusCode, decoded
	}
	delivery := "a6b9658a-50f0-4457-9e73-6fa16bf48500"
	if status, _ := webhook("", payload); status != 400 {
		t.Fatalf("missing delivery allowed: %d", status)
	}
	if status, _ := webhook("bad", payload); status != 400 {
		t.Fatalf("malformed delivery allowed: %d", status)
	}
	status, first := webhook(delivery, payload)
	if status != 200 || first["status"] != "succeeded" {
		t.Fatalf("first event not executed: %d %#v", status, first)
	}
	status, second := webhook(delivery, payload)
	if status != 200 || second["duplicate"] != true || second["workflow_run_status"] != "succeeded" {
		t.Fatalf("duplicate event re-executed: %d %#v", status, second)
	}
	status, third := webhook("a6b9658a-50f0-4457-9e73-6fa16bf48501", payload)
	if status != 200 || third["duplicate"] != true {
		t.Fatalf("changed unsigned delivery id bypassed replay guard: %d %#v", status, third)
	}
	status, _ = webhook(delivery, []byte(`{"repository":{"full_name":"ciatto/ciatto-bot"},"ref":"different"}`))
	if status != 401 {
		t.Fatalf("bad signature with reused delivery not blocked: %d", status)
	}
	var count int
	if err := a.db.pool.QueryRow(context.Background(), "SELECT count(*) FROM bot_workflow_runs WHERE workflow_id=$1", created.Workflow.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("GitHub duplicate created extra runs: %d %v", count, err)
	}
}
