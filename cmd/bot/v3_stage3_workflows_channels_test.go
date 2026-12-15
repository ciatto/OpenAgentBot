package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
)

func TestV3Stage3WorkflowsVersionsApprovalsGitHubV1AndTeamChannels(t *testing.T) {
	app, srv, client := testParityApp(t)
	_ = app
	v3LocalAuth(t, client, srv.URL)

	// 1. Create Workflow Folder & V1 workflow with approval + model + loop + github
	resp := doJSONReq(t, client, srv.URL, http.MethodPost, "/api/workflow-folders", map[string]any{"name": "Engenharia PRs"})
	if resp.StatusCode != 200 {
		t.Fatalf("folder save status=%d", resp.StatusCode)
	}
	var fld struct {
		ID string `json:"id"`
	}
	v3DecodeJSON(t, resp, &fld)

	ghSecret := "gh-test-hook-secret"
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/workflows", map[string]any{
		"name":         "PR Audit Pipeline",
		"folder_id":    fld.ID,
		"trigger_kind": "github",
		"github_config": map[string]any{
			"webhook_secret": ghSecret,
			"events":         []string{"pull_request"},
		},
		"nodes": []map[string]any{
			{"id": "tr", "kind": "trigger", "label": "PR"},
			{"id": "mdl", "kind": "model", "label": "NoToolsModel", "config": map[string]any{"prompt": "Classify PR"}},
			{"id": "apv", "kind": "approval", "label": "Human Approval"},
			{"id": "gh", "kind": "github", "label": "Comment PR", "config": map[string]any{"action": "comment_pr", "repo": "ciatto/bot", "message": "Reviewed"}},
		},
		"edges": []map[string]any{
			{"id": "e1", "source": "tr", "target": "mdl", "condition": "always"},
			{"id": "e2", "source": "mdl", "target": "apv", "condition": "always"},
			{"id": "e3", "source": "apv", "target": "gh", "condition": "always"},
		},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("save workflow status=%d", resp.StatusCode)
	}
	var wfSave struct {
		Workflow struct {
			ID string `json:"id"`
		} `json:"workflow"`
	}
	v3DecodeJSON(t, resp, &wfSave)

	// Save v2 and restore v1
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/workflows", map[string]any{
		"id":           wfSave.Workflow.ID,
		"name":         "PR Audit Pipeline v2",
		"trigger_kind": "github",
		"github_config": map[string]any{
			"webhook_secret": ghSecret,
			"events":         []string{"pull_request"},
		},
		"nodes": []map[string]any{
			{"id": "tr", "kind": "trigger", "label": "PR"},
			{"id": "mdl", "kind": "model", "label": "NoToolsModel", "config": map[string]any{"prompt": "Classify PR"}},
			{"id": "apv", "kind": "approval", "label": "Human Approval"},
			{"id": "gh", "kind": "github", "label": "Comment PR", "config": map[string]any{"action": "comment_pr", "repo": "ciatto/bot", "message": "Reviewed"}},
		},
		"edges": []map[string]any{
			{"id": "e1", "source": "tr", "target": "mdl", "condition": "always"},
			{"id": "e2", "source": "mdl", "target": "apv", "condition": "always"},
			{"id": "e3", "source": "apv", "target": "gh", "condition": "always"},
		},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("save workflow v2 status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/workflows/"+wfSave.Workflow.ID+"/versions/1/restore", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("restore version status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	// 2. Trigger via GitHub HMAC webhook -> pauses at awaiting_approval
	ghPayload := []byte(`{"action":"opened","pull_request":{"number":77}}`)
	mac := hmac.New(sha256.New, []byte(ghSecret))
	mac.Write(ghPayload)
	ghReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/webhooks/github/"+wfSave.Workflow.ID, bytes.NewReader(ghPayload))
	ghReq.Header.Set("Content-Type", "application/json")
	ghReq.Header.Set("X-GitHub-Event", "pull_request")
	ghReq.Header.Set("X-GitHub-Delivery", "872cd453-b9bb-4bf4-9d15-8f46c8fe4c02")
	ghReq.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	ghResp, err := client.Do(ghReq)
	if err != nil {
		t.Fatal(err)
	}
	if ghResp.StatusCode != 200 {
		t.Fatalf("github webhook status=%d", ghResp.StatusCode)
	}
	var runView struct {
		ID            string `json:"id"`
		Status        string `json:"status"`
		PendingNodeID string `json:"pending_node_id"`
	}
	v3DecodeJSON(t, ghResp, &runView)
	if runView.Status != "awaiting_approval" || runView.PendingNodeID != "apv" {
		t.Fatalf("expected awaiting_approval at apv, got %+v", runView)
	}

	// 3. Approve workflow run via Expanded /v1 Local Scripts API!
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/tokens", map[string]any{"name": "ci-script"})
	if resp.StatusCode != 200 {
		t.Fatalf("create api token status=%d", resp.StatusCode)
	}
	var tokOut struct {
		Token string `json:"token"`
	}
	v3DecodeJSON(t, resp, &tokOut)

	v1ListReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/approvals", nil)
	v1ListReq.Header.Set("Authorization", "Bearer "+tokOut.Token)
	v1ListResp, _ := http.DefaultClient.Do(v1ListReq)
	if v1ListResp.StatusCode != 200 {
		t.Fatalf("/v1/approvals status=%d", v1ListResp.StatusCode)
	}
	v1ListResp.Body.Close()

	v1ApproveReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/approvals/"+runView.ID+"/respond", strings.NewReader(`{"action":"approve"}`))
	v1ApproveReq.Header.Set("Authorization", "Bearer "+tokOut.Token)
	v1ApproveReq.Header.Set("Content-Type", "application/json")
	v1ApproveResp, _ := http.DefaultClient.Do(v1ApproveReq)
	if v1ApproveResp.StatusCode != http.StatusForbidden {
		t.Fatalf("unconfigured mutating GitHub node was approved: %d", v1ApproveResp.StatusCode)
	}
	var refused struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	v3DecodeJSON(t, v1ApproveResp, &refused)
	if refused.Error.Code != "WORKFLOW_GITHUB_WRITE_NOT_APPROVED" {
		t.Fatalf("unexpected denial: %+v", refused)
	}

	// 4. Internal Team Channel leader + delegation + restore & Agent File Transfer
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/groups", map[string]any{
		"name":    "Squad Plataforma",
		"members": []string{"ciatto"},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("create group status=%d", resp.StatusCode)
	}
	var grp struct {
		ID string `json:"id"`
	}
	v3DecodeJSON(t, resp, &grp)

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/groups/"+grp.ID+"/leader", map[string]any{
		"leader_bot_id":     "ciatto",
		"delegation_policy": map[string]any{"allow_reassign": true},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("set group leader status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/agents/transfers", map[string]any{
		"from_bot_id": "ciatto",
		"to_bot_id":   "ciatto",
		"channel_id":  grp.ID,
		"file_name":   "handoff-spec.md",
		"content":     "# Spec\nVerified content",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("agent transfer status=%d", resp.StatusCode)
	}
	resp.Body.Close()
}
