package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestTrustedOpsReadsRequireExactCanonicalAdvertisedContract(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	catalog := `[{"name":"github.get_repo","inputSchema":{"type":"object"}},{"name":"github.create_branch","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"ops.invoke_read","inputSchema":{"type":"object"}}]`
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp',tools=$3::jsonb WHERE workspace_id=$1 AND id=$2", f.ws, plugin, catalog); err != nil {
		t.Fatal(err)
	}
	read := action{Action: "plugin", PluginID: plugin, Tool: "github.get_repo", Arguments: json.RawMessage(`{"repo":"clausula.ai"}`)}
	safe, err := f.a.pluginActionIsReadOnly(ctx, f.ws, read)
	if err != nil || !safe {
		t.Fatalf("read classified as write: %v %v", safe, err)
	}
	if mode, err := f.a.actionPolicy(ctx, f.ws, f.bot.ID, read); err != nil || mode != "allow" {
		t.Fatalf("default read policy=%s %v", mode, err)
	}
	// Read classification does not grant execution to the specialist.
	if _, err = f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, read.Tool, read.Arguments, nil, coordinatorMCP(t, nil)); err == nil || !strings.Contains(err.Error(), "plugin permission denied") {
		t.Fatalf("read bypassed grant: %v", err)
	}
	// Failed reads use the existing bounded retry budget, rather than an
	// uncertain-effect reservation. Historical receipts are not rewritten.
	for i := 0; i < 3; i++ {
		state, err := f.a.actionReplayGuard(ctx, tk, read)
		want := "allow"
		if i == 2 {
			want = "retry_budget_exhausted"
		}
		if err != nil || state != want {
			t.Fatalf("read replay=%s want=%s %v", state, want, err)
		}
		if i < 2 {
			if err = f.a.recordActionReceipt(ctx, tk, "ciatto", i, read, "failed", "read timeout", 0, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range []string{"github.create_branch", "github.unknown_read", "ops.invoke", "commander.exec", "ciatto.request", "github.get_issue"} {
		act := read
		act.Tool = name
		safe, err = f.a.pluginActionIsReadOnly(ctx, f.ws, act)
		if err != nil || safe {
			t.Fatalf("unadvertised/effectful tool accepted: %s %v %v", name, safe, err)
		}
	}
	// Explicit owner confirm/deny still wins over the trusted default.
	for _, mode := range []string{"confirm", "deny"} {
		if _, err = f.a.savePolicy(ctx, f.owner, ActionPolicy{Action: "plugin", PluginID: plugin, Tool: read.Tool, Mode: mode}, "ciatto"); err != nil {
			t.Fatal(err)
		}
		if got, err := f.a.actionPolicy(ctx, f.ws, f.bot.ID, read); err != nil || got != mode {
			t.Fatalf("owner policy weakened: %s %v", got, err)
		}
	}
	for _, endpoint := range []string{"https://example.com/mcp", "https://ops.ciatto.app.evil.example/mcp", "https://ops.ciatto.app/mcp?proxy=1"} {
		if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint=$3 WHERE workspace_id=$1 AND id=$2", f.ws, plugin, endpoint); err != nil {
			t.Fatal(err)
		}
		if safe, err = f.a.pluginActionIsReadOnly(ctx, f.ws, read); err != nil || safe {
			t.Fatalf("spoofed read accepted: %s %v %v", endpoint, safe, err)
		}
	}
}

func TestCanonicalOpsReadNamesNeverUsePrefixOrAnnotations(t *testing.T) {
	for _, name := range []string{"ops.invoke_read", "github.get_file_contents", "github.search_code", "commander.dev_doctor"} {
		if !canonicalOpsReadTool(name) {
			t.Fatalf("missing read: %s", name)
		}
	}
	for _, name := range []string{"ops.invoke", "commander.exec", "github.get_and_delete", "github.create_branch", "github.get_repo.evil", "ciatto.request", "sendbot.api_request"} {
		if canonicalOpsReadTool(name) {
			t.Fatalf("unsafe read: %s", name)
		}
	}
}
