package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

func findCoordinatorReadTool(t *testing.T, specs []mcpbridge.ToolSpec) *mcpbridge.ToolSpec {
	t.Helper()
	for i := range specs {
		if specs[i].QualifiedName() == "ciatto.inspect_workspace" {
			return &specs[i]
		}
	}
	return nil
}

func TestBridgeCoordinatorReadOwnerAndIsolationIntegration(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	var quiet bool
	ownerTool := findCoordinatorReadTool(t, f.a.bridgeDirectTools(f.owner, tk, coordinator, t.TempDir(), false, &mu, &quiet))
	if ownerTool == nil || !ownerTool.Direct || !ownerTool.ReadOnly || !json.Valid(ownerTool.InputSchema) {
		t.Fatal("owner read tool not exposed or malformed")
	}
	for _, tc := range []struct {
		name string
		who  actor
		task task
		bot  Bot
	}{
		{"member", actor{workspace: f.ws, role: "member"}, tk, coordinator},
		{"foreign owner", actor{workspace: "other", role: "owner"}, tk, coordinator},
		{"other bot", f.owner, tk, f.bot},
		{"callback", f.owner, func() task { tk.Callback = true; return tk }(), coordinator},
		{"other task", f.owner, func() task { tk.BotID = f.bot.ID; return tk }(), coordinator},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if spec := findCoordinatorReadTool(t, f.a.bridgeDirectTools(tc.who, tc.task, tc.bot, t.TempDir(), false, &mu, &quiet)); spec != nil {
				t.Fatal("unauthorized read tool advertised")
			}
		})
	}
	result, err := ownerTool.Handler(ctx, json.RawMessage(`{"offset":0}`))
	if err != nil || result.IsError {
		t.Fatalf("owner read failed: %v %v", err, result.IsError)
	}
	view, ok := result.StructuredContent.(map[string]any)
	if !ok || view["source"] != "workspace_database" || view["workspace_id"] != f.ws {
		t.Fatal("not a live tenant-scoped inventory")
	}
	prefs, ok := view["preferences"].(map[string]any)
	if !ok || prefs["persisted"] != false {
		t.Fatal("missing effective preference provenance")
	}
	content, _ := json.Marshal(result)
	if strings.Contains(string(content), "credential") || strings.Contains(string(content), "access_token") {
		t.Fatal("private credential material exposed")
	}
	for _, raw := range []string{`{"offset":-1}`, `{"offset":20000}`, `{"offset":"0"}`, `{"offset":0,"token":"x"}`, `[]`} {
		res, e := ownerTool.Handler(ctx, json.RawMessage(raw))
		if e != nil || !res.IsError {
			t.Fatalf("malformed query accepted: %q: %v", raw, e)
		}
	}
	// Authority is checked *at invocation time*, even though the session was
	// previously registered as a valid owner session.
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_workspace_members SET role='member' WHERE workspace_id=$1 AND subject=$2", f.ws, f.owner.subject); err != nil {
		t.Fatal(err)
	}
	denied, e := ownerTool.Handler(ctx, nil)
	if e != nil || !denied.IsError || denied.StructuredContent != nil {
		t.Fatal("revoked owner retained bridge read privileges")
	}
}
