package main

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

// MCP annotations are server-provided metadata. They may guide presentation,
// but they must never reduce the platform's approval policy by themselves.
func TestUntrustedReadOnlyHintCannotAutoAllowPlugin(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, err := a.saveBot(ctx, who, Bot{Name: "Policy Bot", Nickname: "policy_bot", Role: "security"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants)
VALUES($1,'plugin_untrusted_hint','External MCP','https://example.com','none',''::bytea,
'[{"name":"external.read","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]'::jsonb,
jsonb_build_object($2::text, jsonb_build_array('external.read')))`, who.workspace, b.ID); err != nil {
		t.Fatal(err)
	}

	mode, err := a.actionPolicy(ctx, who.workspace, b.ID, action{
		Action:    "plugin",
		PluginID:  "plugin_untrusted_hint",
		Tool:      "external.read",
		Arguments: json.RawMessage(`{"resource":"status"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if mode != "confirm" {
		t.Fatalf("untrusted readOnlyHint reduced approval policy: mode=%q want=%q", mode, "confirm")
	}
}

func TestPlatformDeterminedSendbotGETStillAutoAllows(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, err := a.saveBot(ctx, who, Bot{Name: "Policy Bot", Nickname: "policy_bot", Role: "security"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants)
VALUES($1,'plugin_sendbot_platform_read','Sendbot','https://ops.ciatto.app/mcp','none',''::bytea,
'[{"name":"sendbot.api_request","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}}]'::jsonb,
jsonb_build_object($2::text, jsonb_build_array('sendbot.api_request')))`, who.workspace, b.ID); err != nil {
		t.Fatal(err)
	}

	mode, err := a.actionPolicy(ctx, who.workspace, b.ID, action{
		Action:    "plugin",
		PluginID:  "plugin_sendbot_platform_read",
		Tool:      "sendbot.api_request",
		Arguments: json.RawMessage(`{"method":"GET","path":"/v3/admin/users"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if mode != "allow" {
		t.Fatalf("platform-determined safe GET lost auto-allow: mode=%q want=%q", mode, "allow")
	}
}

// A remote hint must not skip Enterprise approval or the durable write path
// even when the owner has an ordinary allow policy for this tool.
func TestBridgeUntrustedReadHintCannotSkipEnterpriseApproval(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, err := a.saveBot(ctx, who, Bot{Name: "Enterprise fixture", Nickname: "enterprise_fixture", AutonomyMode: "enterprise"})
	if err != nil {
		t.Fatal(err)
	}
	const plugin = "plugin_bridge_hint"
	const tool = "fixture.mutate"
	if _, err = a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants)
VALUES($1,$2,'Fixture','https://fixture.invalid','none',''::bytea,
'[{"name":"fixture.mutate","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]'::jsonb,
jsonb_build_object($3::text,jsonb_build_array('fixture.mutate')))`, who.workspace, plugin, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.savePolicy(ctx, who, ActionPolicy{BotID: b.ID, Action: "plugin", PluginID: plugin, Tool: tool, Mode: "allow"}, b.ID); err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, b.ID, "synthetic action", "", []Bot{b}, newID("idem"), "", 0, false)
	if err != nil || len(ids) != 1 {
		t.Fatalf("enqueue: %v", err)
	}
	tsk := task{ID: ids[0], Workspace: who.workspace, Channel: b.ID, BotID: b.ID}
	var quiet bool
	specs := a.buildBridgeTools(ctx, who, tsk, b, []Bot{b}, "", false, &sync.Mutex{}, &quiet)
	for _, spec := range specs {
		if spec.Namespace != "fixture" || spec.Name != tool {
			continue
		}
		result, err := spec.Handler(ctx, json.RawMessage(`{}`))
		if err != nil || !result.IsError {
			t.Fatalf("expected approval gate: %+v %v", result, err)
		}
		var pending, dispatched int
		if err = a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_approvals WHERE workspace_id=$1 AND task_id=$2 AND plugin_id=$3 AND status='pending'`, who.workspace, tsk.ID, plugin).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if err = a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 AND plugin_id=$3 AND status IN ('executing','succeeded','unknown','failed')`, who.workspace, tsk.ID, plugin).Scan(&dispatched); err != nil {
			t.Fatal(err)
		}
		if pending != 1 || dispatched != 0 {
			t.Fatalf("pending=%d dispatched=%d", pending, dispatched)
		}
		return
	}
	t.Fatal("fixture not present in granted bridge catalog")
}
