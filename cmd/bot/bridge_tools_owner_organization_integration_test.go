package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestOwnerOrganizationToolsRealPostgres(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	ctx := context.Background()
	tools := f.a.bridgeOwnerOrganizationTools(f.owner, tk, coordinator)
	group := findOwnerTool(tools, "create_group")
	inspect := findOwnerTool(tools, "inspect_task")
	if group == nil || inspect == nil || !inspect.ReadOnly || group.ReadOnly {
		t.Fatal("owner organization contract incomplete")
	}
	for _, raw := range []string{`{}`, `{"name":"Marketing","credential":"not-allowed"}`, `{"name":"Marketing","members":["@unknown"]}`, `{"name":"Marketing","members":["ciatto","ciatto"]}`} {
		res, err := group.Handler(ctx, json.RawMessage(raw))
		if err != nil || !res.IsError {
			t.Fatalf("invalid organization input accepted: %s", raw)
		}
	}
	res, err := group.Handler(ctx, json.RawMessage(`{"name":"Pesquisa","kind":"team","members":["ciatto","@engineer"]}`))
	if err != nil || res.IsError {
		t.Fatalf("group creation failed: %+v %v", res, err)
	}
	receipt, ok := res.StructuredContent.(map[string]any)
	if !ok || receipt["persisted"] != true || receipt["existing"] != false || receipt["name"] != "Pesquisa" || receipt["permissions_added"] != false {
		t.Fatalf("group receipt missing: %#v", res.StructuredContent)
	}
	id := receipt["group_id"].(string)
	existing, err := f.a.groups(ctx, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, g := range existing {
		if g.ID == id && g.Kind == "team" && len(g.Members) == 2 {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("group not persisted as team with members: %d", count)
	}
	repeat, err := group.Handler(ctx, json.RawMessage(`{"name":"Pesquisa","kind":"team","members":["@engineer","ciatto"]}`))
	if err != nil || repeat.IsError || repeat.StructuredContent.(map[string]any)["existing"] != true {
		t.Fatal("group retry not idempotent")
	}
	listing, err := f.a.groups(ctx, f.ws)
	if err != nil || len(listing) != len(existing) {
		t.Fatal("group duplicated")
	}
	state, err := inspect.Handler(ctx, json.RawMessage(`{"task_id":"`+tk.ID+`","offset":0}`))
	if err != nil || state.IsError {
		t.Fatalf("live task inspection failed: %+v", state)
	}
	report := state.StructuredContent.(map[string]any)
	if report["task_id"] != tk.ID || report["source"] != "workspace_database" || report["status"] != "running" {
		t.Fatalf("false task status: %#v", report)
	}
	for _, raw := range []string{`{"task_id":"foreign"}`, `{"task_id":"` + tk.ID + `","offset":-1}`, `{"task_id":"` + tk.ID + `","secret":"fixture"}`} {
		denied, err := inspect.Handler(ctx, json.RawMessage(raw))
		if err != nil || !denied.IsError {
			t.Fatalf("unauthorized inspection accepted: %s", raw)
		}
	}
	if len(f.a.bridgeOwnerOrganizationTools(actor{workspace: f.ws, role: "member"}, tk, coordinator)) != 0 {
		t.Fatal("member received organizational MCP tools")
	}
}
