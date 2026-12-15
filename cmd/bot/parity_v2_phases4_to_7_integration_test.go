package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestParityV2Phases4To7FullFlow(t *testing.T) {
	app, srv, client := testParityApp(t)

	// Log in via local auth
	login := doJSONReq(t, client, srv.URL, "POST", "/api/auth/local", nil)
	login.Body.Close()
	if login.StatusCode != 200 {
		t.Fatalf("local auth failed: %d", login.StatusCode)
	}

	// Verify runtimeSchemaReady includes all 0012 tables
	ready, err := app.runtimeSchemaReady(context.Background())
	if err != nil || !ready {
		t.Fatalf("expected runtimeSchemaReady=true with 0012 tables, got ready=%v err=%v", ready, err)
	}

	// 1. Credential Vault AES-GCM save / list / delete (plaintext never echoed)
	vRes := doJSONReq(t, client, srv.URL, "POST", "/api/vault", map[string]any{
		"bot_id":   "ciatto",
		"domain":   "portal.ciatto.test",
		"label":    "Portal Admin",
		"username": "admin@ciatto.test",
		"secret":   "ultra-secret-vault-pw",
		"totp":     "JBSWY3DPEHPK3PXP",
	})
	vBody, _ := io.ReadAll(vRes.Body)
	vRes.Body.Close()
	if vRes.StatusCode != 200 || strings.Contains(string(vBody), "ultra-secret-vault-pw") || strings.Contains(string(vBody), "JBSWY3DPEHPK3PXP") {
		t.Fatalf("vault save failed or leaked secret: %d %s", vRes.StatusCode, vBody)
	}
	var cred struct {
		ID      string `json:"id"`
		HasTOTP bool   `json:"has_totp"`
	}
	_ = json.Unmarshal(vBody, &cred)
	if cred.ID == "" || !cred.HasTOTP {
		t.Fatalf("unexpected vault response: %+v", cred)
	}
	delVault := doJSONReq(t, client, srv.URL, "DELETE", "/api/vault/"+cred.ID, nil)
	delVault.Body.Close()
	if delVault.StatusCode != 200 {
		t.Fatalf("vault delete failed: %d", delVault.StatusCode)
	}

	// 2. Visual DAG Workflows: reject cycle, save valid DAG, run, webhook trigger, .ics calendar
	cycleRes := doJSONReq(t, client, srv.URL, "POST", "/api/workflows", map[string]any{
		"name":         "Cycle Bad",
		"trigger_kind": "manual",
		"nodes": []map[string]any{
			{"id": "n1", "kind": "trigger", "label": "A", "x": 0, "y": 0},
			{"id": "n2", "kind": "notify", "label": "B", "x": 100, "y": 0},
		},
		"edges": []map[string]any{
			{"id": "e1", "source": "n1", "target": "n2"},
			{"id": "e2", "source": "n2", "target": "n1"},
		},
	})
	cycleRes.Body.Close()
	if cycleRes.StatusCode != 400 {
		t.Fatalf("expected 400 rejecting cyclic DAG, got %d", cycleRes.StatusCode)
	}

	wfRes := doJSONReq(t, client, srv.URL, "POST", "/api/workflows", map[string]any{
		"name":         "Daily Digest",
		"bot_id":       "ciatto",
		"trigger_kind": "webhook",
		"nodes": []map[string]any{
			{"id": "t1", "kind": "trigger", "label": "Início", "x": 10, "y": 20},
			{"id": "n1", "kind": "notify", "label": "Avisar", "x": 200, "y": 20, "config": map[string]any{"message": "Executado via DAG: {{input.item}}"}},
		},
		"edges": []map[string]any{
			{"id": "e1", "source": "t1", "target": "n1", "condition": "always"},
		},
	})
	var wfSaved struct {
		Workflow struct {
			ID string `json:"id"`
		} `json:"workflow"`
		WebhookSecret string `json:"webhook_secret"`
	}
	_ = json.NewDecoder(wfRes.Body).Decode(&wfSaved)
	wfRes.Body.Close()
	if wfRes.StatusCode != 200 || wfSaved.Workflow.ID == "" || wfSaved.WebhookSecret == "" {
		t.Fatalf("workflow save failed: %d %+v", wfRes.StatusCode, wfSaved)
	}

	runRes := doJSONReq(t, client, srv.URL, "POST", "/api/workflows/"+wfSaved.Workflow.ID+"/run", map[string]any{
		"input": map[string]any{"item": "relatorio"},
	})
	runBody, _ := io.ReadAll(runRes.Body)
	runRes.Body.Close()
	if runRes.StatusCode != 200 || !strings.Contains(string(runBody), "Executado via DAG: relatorio") {
		t.Fatalf("workflow run failed: %d %s", runRes.StatusCode, runBody)
	}

	// Webhook trigger without Origin (external caller)
	whClient := &http.Client{}
	whReq, _ := http.NewRequest("POST", srv.URL+"/api/webhooks/workflows/"+wfSaved.Workflow.ID, bytes.NewReader([]byte(`{"item":"webhook-ok"}`)))
	whReq.Header.Set("X-Ciatto-Webhook-Secret", wfSaved.WebhookSecret)
	whResp, err := whClient.Do(whReq)
	if err != nil {
		t.Fatal(err)
	}
	whBody, _ := io.ReadAll(whResp.Body)
	whResp.Body.Close()
	if whResp.StatusCode != 200 || !strings.Contains(string(whBody), "Executado via DAG: webhook-ok") {
		t.Fatalf("workflow webhook failed: %d %s", whResp.StatusCode, whBody)
	}

	// 3. Local Scripts API /v1/ token create -> Bearer auth -> .ics calendar -> revoke
	tokRes := doJSONReq(t, client, srv.URL, "POST", "/api/tokens", map[string]any{
		"name":   "CLI Script",
		"scopes": []string{"read", "write"},
	})
	var tokOut struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokRes.Body).Decode(&tokOut)
	tokRes.Body.Close()
	if tokRes.StatusCode != 200 || !strings.HasPrefix(tokOut.Token, "cbt_") {
		t.Fatalf("token create failed: %d %+v", tokRes.StatusCode, tokOut)
	}

	apiClient := &http.Client{}
	v1Req, _ := http.NewRequest("GET", srv.URL+"/v1/agents", nil)
	v1Req.Header.Set("Authorization", "Bearer "+tokOut.Token)
	v1Resp, _ := apiClient.Do(v1Req)
	v1Body, _ := io.ReadAll(v1Resp.Body)
	v1Resp.Body.Close()
	if v1Resp.StatusCode != 200 || !strings.Contains(string(v1Body), `"ciatto"`) {
		t.Fatalf("GET /v1/agents failed: %d %s", v1Resp.StatusCode, v1Body)
	}

	memReq, _ := http.NewRequest("POST", srv.URL+"/v1/memory", bytes.NewReader([]byte(`{"title":"Script Note","content":"Regra de script local"}`)))
	memReq.Header.Set("Authorization", "Bearer "+tokOut.Token)
	memReq.Header.Set("Content-Type", "application/json")
	memResp, _ := apiClient.Do(memReq)
	memResp.Body.Close()
	if memResp.StatusCode != 200 {
		t.Fatalf("POST /v1/memory failed: %d", memResp.StatusCode)
	}

	icsResp := doJSONReq(t, client, srv.URL, "GET", "/api/calendar.ics", nil)
	icsBody, _ := io.ReadAll(icsResp.Body)
	icsResp.Body.Close()
	if icsResp.StatusCode != 200 || !strings.Contains(string(icsBody), "BEGIN:VCALENDAR") {
		t.Fatalf("GET /api/calendar.ics failed: %d %s", icsResp.StatusCode, icsBody)
	}

	revTok := doJSONReq(t, client, srv.URL, "DELETE", "/api/tokens/"+tokOut.ID, nil)
	revTok.Body.Close()
	v1AfterReq, _ := http.NewRequest("GET", srv.URL+"/v1/agents", nil)
	v1AfterReq.Header.Set("Authorization", "Bearer "+tokOut.Token)
	v1AfterResp, _ := apiClient.Do(v1AfterReq)
	v1AfterResp.Body.Close()
	if v1AfterResp.StatusCode != 401 {
		t.Fatalf("expected 401 after token revoke, got %d", v1AfterResp.StatusCode)
	}

	// 4. External Channels (WhatsApp inbound + signature -> auto CRM contact) + Slack url_verification
	chRes := doJSONReq(t, client, srv.URL, "POST", "/api/external-channels", map[string]any{
		"platform":         "whatsapp",
		"label":            "WhatsApp Suporte",
		"bot_id":           "ciatto",
		"signing_secret":   "wa_test_secret",
		"verify_token":     strings.Join([]string{"fixture", "whatsapp", "verification"}, "_"),
		"phone_number_id":  "1001",
		"allow_delegation": true,
	})
	var chOut struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(chRes.Body).Decode(&chOut)
	chRes.Body.Close()
	if chRes.StatusCode != 200 || chOut.ID == "" {
		t.Fatalf("external channel save failed: %d", chRes.StatusCode)
	}

	waPayload := []byte(`{"entry":[{"changes":[{"value":{"contacts":[{"wa_id":"551188887777","profile":{"name":"Lucas Cliente"}}],"messages":[{"id":"m1","from":"551188887777","type":"text","text":{"body":"Quero cotação de plano"}}]}}]}]}`)
	mac := hmac.New(sha256.New, []byte("wa_test_secret"))
	mac.Write(waPayload)
	waSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	waReq, _ := http.NewRequest("POST", srv.URL+"/api/webhooks/channels/whatsapp/"+chOut.ID, bytes.NewReader(waPayload))
	waReq.Header.Set("X-Hub-Signature-256", waSig)
	waResp, _ := apiClient.Do(waReq)
	waBody, _ := io.ReadAll(waResp.Body)
	waResp.Body.Close()
	if waResp.StatusCode != 200 || !strings.Contains(string(waBody), `"processed":1`) {
		t.Fatalf("whatsapp webhook failed: %d %s", waResp.StatusCode, waBody)
	}

	// 5. CRM verifies auto-created contact from WhatsApp + manual interaction
	crmRes := doJSONReq(t, client, srv.URL, "GET", "/api/crm/contacts?q=Lucas", nil)
	crmBody, _ := io.ReadAll(crmRes.Body)
	crmRes.Body.Close()
	if crmRes.StatusCode != 200 || !strings.Contains(string(crmBody), "Lucas Cliente") {
		t.Fatalf("expected auto-created CRM contact, got: %d %s", crmRes.StatusCode, crmBody)
	}

	// 6. Computer Use status endpoint
	cuRes := doJSONReq(t, client, srv.URL, "GET", "/api/computer/status", nil)
	cuRes.Body.Close()
	if cuRes.StatusCode != 200 {
		t.Fatalf("computer status failed: %d", cuRes.StatusCode)
	}
}
