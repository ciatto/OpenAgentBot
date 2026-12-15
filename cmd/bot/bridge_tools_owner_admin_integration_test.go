package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"net/http"
	"strings"
	"testing"
)

func findOwnerTool(specs []mcpbridge.ToolSpec, name string) *mcpbridge.ToolSpec {
	for i := range specs {
		if specs[i].QualifiedName() == "ciatto."+name {
			return &specs[i]
		}
	}
	return nil
}

func TestOwnerAdminBridgeRealPostgresCreateAndUpdate(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	bot.ProviderID = "codex"
	bot.ProviderAccountID = "default"
	bot.ModelID = "fixture-model"
	ctx := context.Background()
	specs := f.a.bridgeOwnerAdminTools(f.owner, tk, bot)
	create := findOwnerTool(specs, "create_bot")
	update := findOwnerTool(specs, "update_bot")
	if create == nil || update == nil || !create.Direct || create.ReadOnly || !json.Valid(create.InputSchema) {
		t.Fatal("native write tools not available for live owner")
	}
	for _, raw := range []string{"", " ", "{}", "[]", "null", `{"name":"Lara","token":"secret"}`, `{"name":123}`, `{"name":"Lara"} {}`} {
		result, err := create.Handler(ctx, json.RawMessage(raw))
		if err != nil || !result.IsError {
			t.Fatalf("invalid body %q accepted: %v %v", raw, err, result.IsError)
		}
	}
	result, err := create.Handler(ctx, json.RawMessage(`{"name":"Lara","role":"Assistente de pesquisa"}`))
	if err != nil || result.IsError {
		t.Fatalf("failed real create: %+v %v", result, err)
	}
	payload, ok := result.StructuredContent.(map[string]any)
	if !ok || payload["persisted"] != true || payload["existing"] != false || payload["nickname"] != "lara" || payload["provider_id"] != "codex" || payload["model_id"] != "fixture-model" {
		t.Fatalf("wrong create receipt: %#v", result.StructuredContent)
	}
	botID, ok := payload["bot_id"].(string)
	if !ok || botID == "" {
		t.Fatal("missing bot id")
	}
	bots, err := f.a.bots(ctx, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range bots {
		if b.ID != botID {
			continue
		}
		found = true
		if b.Name != "Lara" || b.Role != "Assistente de pesquisa" || b.Nickname != "lara" || b.ProviderID != "codex" || b.ModelID != "fixture-model" || b.Revision != 1 {
			t.Fatalf("persisted wrong bot: %+v", b)
		}
	}
	if !found {
		t.Fatal("Lara not saved to PostgreSQL")
	}
	repeated, err := create.Handler(ctx, json.RawMessage(`{"name":"Lara"}`))
	if err != nil || repeated.IsError {
		t.Fatal("duplicate request failed instead of reading persisted bot")
	}
	repeatPayload := repeated.StructuredContent.(map[string]any)
	if repeatPayload["existing"] != true || repeatPayload["bot_id"] != botID {
		t.Fatal("idempotency did not return same bot")
	}
	check, err := f.a.bots(ctx, f.ws)
	if err != nil || len(check) != len(bots) {
		t.Fatal("duplicate bot inserted")
	}
	renamed, err := update.Handler(ctx, json.RawMessage(`{"target":"@lara","expected_revision":1,"role":"Pesquisa e relatórios"}`))
	if err != nil || renamed.IsError || renamed.StructuredContent.(map[string]any)["revision"] != int64(2) {
		t.Fatalf("rename failed: %+v %v", renamed, err)
	}
	stale, err := update.Handler(ctx, json.RawMessage(`{"target":"@lara","expected_revision":1,"role":"Overwrite"}`))
	if err != nil || !stale.IsError {
		t.Fatal("stale revision accepted")
	}
	second, err := create.Handler(ctx, json.RawMessage(`{"name":"Radar"}`))
	if err != nil || second.IsError {
		t.Fatalf("second creation failed: %+v %v", second, err)
	}
	third, err := create.Handler(ctx, json.RawMessage(`{"name":"Third"}`))
	if err != nil || !third.IsError {
		t.Fatal("unbounded autonomous growth accepted")
	}
	var admitted int
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND actor_id=$2 AND action='bot.created.autonomous'", f.ws, tk.ID).Scan(&admitted); err != nil || admitted != 2 {
		t.Fatalf("missing durable autonomous receipts: %d %v", admitted, err)
	}
	for _, tc := range []struct {
		name string
		who  actor
		task task
		bot  Bot
	}{
		{"member", actor{workspace: f.ws, role: "member"}, tk, bot},
		{"foreign", actor{workspace: "foreign", role: "owner"}, tk, bot},
		{"other bot", f.owner, tk, f.bot},
		{"callback", f.owner, func() task { x := tk; x.Callback = true; return x }(), bot},
	} {
		if len(f.a.bridgeOwnerAdminTools(tc.who, tc.task, tc.bot)) > 0 {
			t.Fatalf("untrusted context advertised mutation: %s", tc.name)
		}
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled' WHERE workspace_id=$1 AND id=$2", f.ws, tk.ID); err != nil {
		t.Fatal(err)
	}
	denied, err := create.Handler(ctx, json.RawMessage(`{"name":"After expiry"}`))
	if err != nil || !denied.IsError {
		t.Fatal("closed task retained write authority")
	}
}

func TestOwnerNativeCreateExposedThroughRealMCPTransport(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	bridge, err := mcpbridge.NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close(context.Background())
	session, err := bridge.CreateSession(mcpbridge.SessionOptions{SessionName: "ciatto", Tools: f.a.bridgeOwnerAdminTools(f.owner, tk, coordinator)})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name, args string) map[string]any {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
		req, err := http.NewRequestWithContext(context.Background(), "POST", session.URL, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+session.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var data map[string]any
		if err = json.NewDecoder(resp.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("unexpected HTTP status %d: %#v", resp.StatusCode, data)
		}
		return data
	}
	result := call("ciatto.create_bot", `{"name":"Radar","nickname":"radar","role":"Monitoramento"}`)
	payload, ok := result["result"].(map[string]any)
	if !ok || payload["isError"] == true {
		t.Fatalf("MCP create failed: %#v", result)
	}
	bots, err := f.a.bots(context.Background(), f.ws)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, b := range bots {
		if b.Nickname == "radar" && b.Role == "Monitoramento" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("MCP call did not commit exactly one Radar: %d", count)
	}
	rejected := call("ciatto.create_bot", `{"name":"Hidden","credential":"malicious"}`)
	if !strings.Contains(fmt.Sprint(rejected), "isError") {
		t.Fatalf("invalid call produced no error evidence: %#v", rejected)
	}
}
