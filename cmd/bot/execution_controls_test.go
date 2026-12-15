package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestPlannerControlsReflectDurableCountersAndTheirScopes(t *testing.T) {
	f, coordinator, parent := coordinatorFixture(t)
	ctx := context.Background()
	budget := standardExecutionBudget()
	raw, _ := json.Marshal(budget)
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET execution_budget=$3 WHERE workspace_id=$1 AND id=$2", f.ws, parent.ID, raw); err != nil {
		t.Fatal(err)
	}
	worker := reviewWorker(t, f, parent, coordinator, 0)
	if _, err := f.a.enqueue(ctx, f.owner, f.bot.ID, "unrelated direct parent", "ciatto", []Bot{f.bot}, "different-parent:delegate:0", parent.RootID, 1, false); err != nil {
		t.Fatal(err)
	}
	if err := f.a.recordActionReceipt(ctx, worker, f.bot.ID, 0, action{Action: "plugin", PluginID: builtinPluginID, Tool: "web_fetch"}, "failed", "read failed", 0, ""); err != nil {
		t.Fatal(err)
	}
	failures, err := f.a.toolFailureCount(ctx, parent)
	if err != nil || failures != 1 {
		t.Fatalf("failure count=%d %v", failures, err)
	}
	forged := parent
	forged.RootID = "untrusted-root"
	text, err := f.a.plannerExecutionControls(ctx, forged, budget, 12, 3, failures)
	if err != nil {
		t.Fatal(err)
	}
	_, data, _ := strings.Cut(text, "\n")
	data, _, _ = strings.Cut(data, "\n")
	var controls map[string]any
	if err = json.Unmarshal([]byte(data), &controls); err != nil {
		t.Fatal(err)
	}
	steps := controls["steps"].(map[string]any)
	delegations := controls["delegations"].(map[string]any)
	failed := controls["tool_failures"].(map[string]any)
	if steps["scope"] != "current_execution" || steps["configured_limit"] != float64(8) || steps["effective_limit"] != float64(12) || steps["remaining"] != float64(9) {
		t.Fatalf("steps=%#v", steps)
	}
	if delegations["scope"] != "current_task" || delegations["used"] != float64(1) || delegations["remaining"] != float64(2) {
		t.Fatalf("delegations=%#v", delegations)
	}
	if failed["scope"] != "root_chain" || failed["used"] != float64(1) || failed["remaining"] != float64(1) || controls["financial_limit"] != false || controls["snapshot_not_reservation"] != true {
		t.Fatalf("controls=%#v", controls)
	}
	// A fresh request is not charged the old chain's failures or delegations.
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='succeeded' WHERE workspace_id=$1 AND id=$2", f.ws, parent.ID); err != nil {
		t.Fatal(err)
	}
	ids, err := f.a.enqueue(ctx, f.owner, "ciatto", "Investigue novamente, somente leitura", "", []Bot{coordinator}, newID("request"), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	fresh := parent
	fresh.ID = ids[0]
	if failures, err = f.a.toolFailureCount(ctx, fresh); err != nil || failures != 0 {
		t.Fatalf("old chain budget leaked: %d %v", failures, err)
	}
	text, err = f.a.plannerExecutionControls(ctx, fresh, budget, 8, 0, failures)
	if err != nil || !strings.Contains(text, `"used":0`) || strings.Contains(text, "unrelated direct parent") {
		t.Fatalf("fresh=%s %v", text, err)
	}
}
