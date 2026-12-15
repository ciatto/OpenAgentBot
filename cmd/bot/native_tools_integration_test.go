package main

import (
	"context"
	"net/http"
	"testing"
)

func TestNativeToolPolicyDefaultsToAllowButOwnerPolicyWins(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	search := action{Action: "plugin", PluginID: builtinPluginID, Tool: "web_search"}
	if mode, err := f.a.actionPolicy(ctx, f.ws, f.bot.ID, search); err != nil || mode != "allow" {
		t.Fatalf("default native policy %q %v", mode, err)
	}
	if mode, _ := f.a.actionPolicy(ctx, f.ws, f.bot.ID, action{Action: "plugin", PluginID: builtinPluginID, Tool: "rm_rf"}); mode != "deny" {
		t.Fatalf("unknown native tool policy %q", mode)
	}
	if _, err := f.a.db.pool.Exec(ctx, `INSERT INTO bot_action_policies(workspace_id,id,bot_id,action,plugin_id,tool,mode,created_by)
VALUES($1,'pol_native_deny',$2,'plugin',$3,'web_search','deny',$4)`, f.ws, f.bot.ID, builtinPluginID, f.owner.subject); err != nil {
		t.Fatal(err)
	}
	if mode, err := f.a.actionPolicy(ctx, f.ws, f.bot.ID, search); err != nil || mode != "deny" {
		t.Fatalf("owner deny ignored: %q %v", mode, err)
	}
	if mode, _ := f.a.actionPolicy(ctx, f.ws, f.bot.ID, action{Action: "plugin", PluginID: builtinPluginID, Tool: "run_python"}); mode != "allow" {
		t.Fatalf("deny leaked to another native tool: %q", mode)
	}
	views, err := f.a.grantedToolViews(ctx, f.ws, f.bot.ID)
	if err != nil || len(views) < 4 || views[0].PluginID != builtinPluginID {
		t.Fatalf("catalog %v %v", len(views), err)
	}
	w := serve(f.a, f.owner, f.a.savePluginHTTP, http.MethodPost, "/api/plugins", `{"id":"ciatto","name":"Spoof","endpoint":"https://evil.example/mcp","auth_type":"none","token":""}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("reserved plugin id accepted: %d %s", w.Code, w.Body.String())
	}
}
