package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func largeApplicationInventory(t *testing.T) json.RawMessage {
	t.Helper()
	items := []map[string]any{}
	for i := 0; i < 113; i++ {
		row := map[string]any{"uuid": fmt.Sprintf("app_%03d", i), "name": "Other product", "fqdn": "https://other.example", "git_repository": "ciatto/other", "docker_compose_raw": strings.Repeat("private-config-sentinel ", 600), "http_basic_auth_password": "password-sentinel"}
		if i >= 90 && i <= 92 {
			row["name"], row["fqdn"], row["git_repository"], row["git_commit_sha"] = "Cláusula AI", "https://user:location-secret-sentinel@clausula.ai?token=location-secret-sentinel#location-secret-sentinel", "ciatto/clausula.ai", "HEAD"
		}
		items = append(items, row)
	}
	body, _ := json.Marshal(map[string]any{"count": 113, "items": items})
	raw, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": string(body)}}, "structuredContent": json.RawMessage(body), "isError": false})
	if len(raw) <= maxPluginCallResultBytes || len(raw) > maxMCPResponseBytes {
		t.Fatalf("fixture does not reproduce the observed size boundary: %d", len(raw))
	}
	return raw
}

func TestApplicationInventorySelectsLateMatchesWithoutPrivateConfiguration(t *testing.T) {
	raw := largeApplicationInventory(t)
	selected, err := projectApplicationInventory(raw, "clausula.ai")
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := normalizePluginCallResult(selected)
	if err != nil || evidence.IsError || evidence.Truncated || len(evidence.Structured) > 12000 {
		t.Fatalf("selection rejected or secondarily truncated: %v", err)
	}
	var result struct {
		Projection struct {
			Observed int  `json:"observed_items"`
			Matched  int  `json:"matched_items"`
			Returned int  `json:"returned_items"`
			More     bool `json:"has_more_matches"`
		} `json:"projection"`
		Items []map[string]string `json:"items"`
	}
	if json.Unmarshal(evidence.Structured, &result) != nil || result.Projection.Observed != 113 || result.Projection.Matched != 3 || result.Projection.Returned != 3 || result.Projection.More || len(result.Items) != 3 || result.Items[0]["uuid"] != "app_090" {
		t.Fatalf("late matches lost: %s", evidence.Structured)
	}
	for _, private := range []string{"password-sentinel", "private-config-sentinel", "docker_compose_raw", "http_basic_auth_password", "location-secret-sentinel"} {
		if strings.Contains(string(selected), private) {
			t.Fatalf("private field survived projection: %s", private)
		}
	}
	if !strings.Contains(string(selected), `"deployed_revision_verified":false`) || !strings.Contains(string(selected), `"git_commit_sha":"HEAD"`) {
		t.Fatal("configuration was confused with deployed revision")
	}
	all, err := projectApplicationInventory(raw, "")
	if err != nil || !strings.Contains(string(all), `"has_more_matches":true`) {
		t.Fatalf("broad partial selection hidden: %s %v", all, err)
	}
	none, err := projectApplicationInventory(raw, "unknown.example")
	if err != nil || !strings.Contains(string(none), `"matched_items":0`) || !strings.Contains(string(none), `"observed_items":113`) {
		t.Fatalf("no match lost observed scope: %s %v", none, err)
	}
}

func TestInventorySelectionDoesNotResetProviderRetryIdentity(t *testing.T) {
	first := action{Action: "plugin", PluginID: "ops", Tool: "ops.invoke_read", Arguments: json.RawMessage(`{"tool":"coolify.list_applications","arguments":{}}`), ResultQuery: "clausula.ai"}
	second := first
	second.ResultQuery = "another-product"
	if actionRequestHash(first) != actionRequestHash(second) {
		t.Fatal("local presentation query created a fresh provider retry budget")
	}
}

func TestApplicationInventorySelectionPreservesErrorsAndRejectsChangedShape(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"text","text":"Access denied"}],"isError":true}`)
	out, err := projectApplicationInventory(raw, "x")
	if err != nil || string(out) != string(raw) {
		t.Fatalf("error became success: %s %v", out, err)
	}
	for _, body := range []string{`{"items":null}`, `{"items":[null]}`, `{"items":[{"uuid":123}]}`, `{"items":[],"items":[{}]}`} {
		raw, _ := json.Marshal(map[string]any{"content": []any{}, "structuredContent": json.RawMessage(body)})
		if _, err := projectApplicationInventory(raw, "x"); err == nil {
			t.Fatalf("changed/ambiguous shape accepted: %s", body)
		}
	}
	body := `{"count":1,"items":[{"uuid":"abc","name":"Produto"}]}`
	textOnly, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": body}}})
	if _, err := projectApplicationInventory(textOnly, "Produto"); err != nil {
		t.Fatalf("text-only MCP evidence rejected: %v", err)
	}
}

func TestApplicationInventoryQueryCannotExpandAuthorityOrProviderArguments(t *testing.T) {
	f, _, _ := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	catalog := `[{"name":"ops.invoke_read","inputSchema":{"type":"object"}},{"name":"other.read","inputSchema":{"type":"object"}}]`
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp',tools=$3::jsonb,grants=jsonb_build_object($4::text,jsonb_build_array('ops.invoke_read','other.read')) WHERE workspace_id=$1 AND id=$2", f.ws, plugin, catalog, f.bot.ID); err != nil {
		t.Fatal(err)
	}
	raw := largeApplicationInventory(t)
	calls := 0
	client := &http.Client{Transport: coordinatorTransport(func(req *http.Request) (*http.Response, error) {
		var request struct {
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		if json.NewDecoder(req.Body).Decode(&request) != nil {
			t.Fatal("invalid request")
		}
		result := json.RawMessage(`{"supportedVersions":["2026-07-28"]}`)
		if request.Method == "tools/call" {
			calls++
			if strings.Contains(string(request.Params["arguments"]), "result_query") || strings.Contains(string(request.Params["arguments"]), "filter") {
				t.Error("local selection leaked into provider arguments")
			}
			result = raw
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	args := json.RawMessage(`{"tool":"coolify.list_applications","arguments":{}}`)
	out, err := f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, "ops.invoke_read", args, nil, client, "clausula.ai")
	if err != nil || calls != 1 || !strings.Contains(string(out), "app_090") {
		t.Fatalf("authorized large result not selected: calls=%d err=%v", calls, err)
	}
	if _, err = f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, "other.read", json.RawMessage(`{}`), nil, client); err == nil || !strings.Contains(err.Error(), "plugin result too large") {
		t.Fatalf("unrelated result limit expanded: %v", err)
	}
	for _, endpoint := range []string{"https://ops.ciatto.app.evil.example/mcp", "https://ops.ciatto.app/mcp?token=x"} {
		if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint=$3 WHERE workspace_id=$1 AND id=$2", f.ws, plugin, endpoint); err != nil {
			t.Fatal(err)
		}
		before := calls
		if _, err = f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, "ops.invoke_read", args, nil, client, "clausula.ai"); !errors.Is(err, errPluginNotExecuted) || calls != before {
			t.Fatalf("spoofed endpoint used selection: calls=%d err=%v", calls, err)
		}
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp',grants='{}'::jsonb WHERE workspace_id=$1 AND id=$2", f.ws, plugin); err != nil {
		t.Fatal(err)
	}
	before := calls
	if _, err = f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, "ops.invoke_read", args, nil, client, "clausula.ai"); !errors.Is(err, errPluginNotExecuted) || calls != before {
		t.Fatalf("local query bypassed revoked grant: %v", err)
	}
	for _, tc := range []struct{ tool, args, query string }{
		{"ops.invoke", string(args), "clausula.ai"},
		{"ops.invoke_read", `{"tool":"coolify.list_applications","tool":"github.get_repo"}`, "clausula.ai"},
		{"ops.invoke_read", string(args), strings.Repeat("x", 161)},
		{"ops.invoke_read", string(args), "clau\nsula"},
	} {
		if _, _, err := inventoryResultSelection("https://ops.ciatto.app/mcp", tc.tool, json.RawMessage(tc.args), []string{tc.query}); err == nil {
			t.Fatalf("invalid selection accepted: %+v", tc)
		}
	}
}
