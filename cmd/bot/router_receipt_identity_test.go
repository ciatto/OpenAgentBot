package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRouterReceiptsPreserveOnlyAdvertisedRequestedIdentity(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	catalog := `[{"name":"ops.invoke","inputSchema":{"type":"object"}},{"name":"ops.invoke_read","inputSchema":{"type":"object"}},{"name":"github.get_tree","inputSchema":{"type":"object"}},{"name":"github.create_branch","inputSchema":{"type":"object"}}]`
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp',tools=$3::jsonb WHERE workspace_id=$1 AND id=$2", f.ws, plugin, catalog); err != nil {
		t.Fatal(err)
	}
	write := action{Action: "plugin", PluginID: plugin, Tool: "ops.invoke", Arguments: json.RawMessage(`{"tool":"github.create_branch","arguments":{"token":"secret-token-sentinel","repo":"private-repo-sentinel"}}`)}
	identity := f.a.routerReceiptIdentity(ctx, f.ws, write)
	raw, _ := json.Marshal(identity)
	if identity["requested_inner_tool"] != "github.create_branch" || identity["request_identity_only"] != true || strings.Contains(string(raw), "secret-token") || strings.Contains(string(raw), "private-repo") || strings.Contains(string(raw), "arguments") {
		t.Fatalf("identity=%s", raw)
	}
	id, err := f.a.reservePluginIntent(ctx, tk, "ciatto", 0, write, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.a.finishPluginIntent(ctx, tk, id, "unknown", "transport error", 0); err != nil {
		t.Fatal(err)
	}
	read := action{Action: "plugin", PluginID: plugin, Tool: "ops.invoke_read", Arguments: json.RawMessage(`{"tool":"github.get_tree","arguments":{"password":"nested-secret-sentinel"}}`)}
	if err = f.a.recordActionReceipt(ctx, tk, "ciatto", 1, read, "failed", "private-provider-report", 0, ""); err != nil {
		t.Fatal(err)
	}
	result, err := f.a.inspectCoordinatorTask(ctx, tk, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	rows := result.(map[string]any)["receipts"].([]map[string]any)
	if len(rows) != 2 || rows[0]["status"] != "unknown" || rows[0]["requested_inner_tool"] != "github.create_branch" || rows[1]["requested_inner_tool"] != "github.get_tree" || rows[1]["request_identity_only"] != true {
		t.Fatalf("inspection=%#v", rows)
	}
	raw, _ = json.Marshal(result)
	for _, secret := range []string{"secret-token-sentinel", "nested-secret-sentinel", "private-repo-sentinel", "private-provider-report", "arguments"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("inspection leaked %s: %s", secret, raw)
		}
	}
	receipts, err := f.a.receiptContext(ctx, tk)
	if err != nil || !strings.Contains(receipts, "requested_inner_tool=github.create_branch (request identity only)") {
		t.Fatalf("replayed identity lost: %s %v", receipts, err)
	}
	// Extra diagnostics never reconcile a mutation's uncertain effect.
	if state, err := f.a.actionReplayGuard(ctx, tk, write); err != nil || state != "outcome_unknown" {
		t.Fatalf("write guard weakened: %s %v", state, err)
	}
	for _, args := range []string{`{"tool":"sk_unregistered_secret"}`, `{"tool":"github.get_tree","tool":"github.create_branch"}`, `{"tool":"Bearer private secret"}`, `{"tool":"github.not_registered"}`} {
		bad := read
		bad.Arguments = json.RawMessage(args)
		if projection := f.a.routerReceiptIdentity(ctx, f.ws, bad); len(projection) != 0 {
			t.Fatalf("unsafe identity accepted: %#v", projection)
		}
	}
	if projection := f.a.routerReceiptIdentity(ctx, newID("foreign"), read); len(projection) != 0 {
		t.Fatalf("foreign plugin projected: %#v", projection)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint='https://example.com/mcp' WHERE workspace_id=$1 AND id=$2", f.ws, plugin); err != nil {
		t.Fatal(err)
	}
	if projection := f.a.routerReceiptIdentity(ctx, f.ws, read); len(projection) != 0 {
		t.Fatalf("spoofed router projected: %#v", projection)
	}
}
