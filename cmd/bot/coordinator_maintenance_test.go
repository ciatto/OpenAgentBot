package main

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestCoordinatorMaintenanceValidation(t *testing.T) {
	for _, s := range []string{
		`null`, `{}`, `{"memory_review_interval":-1}`, `{"memory_review_interval":201}`,
		`{"storage_quota_mb":0}`, `{"storage_quota_mb":102401}`,
		`{"retention_days":1}`, `{"storage_quota_mb":512,"locale":"en-US"}`,
	} {
		if _, err := parseCoordinatorMaintenance(json.RawMessage(s)); err == nil {
			t.Fatalf("invalid accepted: %s", s)
		}
	}
	for _, s := range []string{`{"memory_review_interval":0}`, `{"memory_review_interval":60}`, `{"storage_quota_mb":2048}`, `{"memory_review_interval":20,"storage_quota_mb":1024}`} {
		if _, err := parseCoordinatorMaintenance(json.RawMessage(s)); err != nil {
			t.Fatal(err)
		}
	}
	if !coordinatorAdminAction("update_workspace_maintenance") {
		t.Fatal("owner gate missing")
	}
}
func TestCoordinatorMaintenancePersistenceIntegration(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	before := defaultWorkspaceSettings()
	before.Theme = "dark"
	before.DefaultProviderID = "codex"
	before.DefaultModelID = "fixture-model"
	before.RetentionDays = 180
	raw, _ := json.Marshal(before)
	if _, err := f.a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir) VALUES($1,$2,$3,$4,$5,'')", f.ws, raw, before.Locale, before.StorageQuotaMB, before.RetentionDays); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.updateCoordinatorMaintenance(ctx, tk, json.RawMessage(`{"memory_review_interval":45}`)); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.a.readWorkspaceSettings(ctx, f.ws)
	before.MemoryReviewInterval = 45
	if err != nil || !reflect.DeepEqual(got, before) {
		t.Fatalf("partial update lost settings: %+v %v", got, err)
	}
	if _, err := f.a.updateCoordinatorMaintenance(ctx, tk, json.RawMessage(`{"storage_quota_mb":4096}`)); err != nil {
		t.Fatal(err)
	}
	before.StorageQuotaMB = 4096
	got, _, err = f.a.readWorkspaceSettings(ctx, f.ws)
	if err != nil || !reflect.DeepEqual(got, before) {
		t.Fatal("quota update lost preferences")
	}
	if _, err := f.a.updateCoordinatorMaintenance(ctx, task{ID: tk.ID, Workspace: tk.Workspace, BotID: tk.BotID, Revision: tk.Revision + 1}, json.RawMessage(`{"storage_quota_mb":512}`)); err == nil {
		t.Fatal("stale task accepted")
	}
	var audits int
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND actor_id=$2 AND action='workspace.maintenance_updated'", f.ws, f.owner.subject).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("audit mismatch %d %v", audits, err)
	}
}

func TestCoordinatorMaintenanceDispatchAndPolicyIntegration(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	session, err := f.a.db.open(tk.Session, tk.Workspace+":"+tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	act := action{Action: "update_workspace_maintenance", Arguments: json.RawMessage(`{"memory_review_interval":60}`)}
	dispatch := func(step int) runtimeV2DispatchResult {
		t.Helper()
		result, err := f.a.dispatchRuntimeV2Action(ctx, session, f.owner, tk, bot, act, step, executionBudget{}, false, directReadRecipe{}, "")
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := dispatch(1); result.Skip || result.Result == nil {
		t.Fatal("maintenance not executed")
	}
	if result := dispatch(2); !result.Skip {
		t.Fatal("replayed operation was not blocked")
	}
	saved, _, err := f.a.readWorkspaceSettings(ctx, f.ws)
	if err != nil || saved.MemoryReviewInterval != 60 {
		t.Fatal("maintenance not persisted")
	}
	if _, err = f.a.savePolicy(ctx, f.owner, ActionPolicy{BotID: bot.ID, Action: act.Action, Mode: "deny"}, bot.ID); err != nil {
		t.Fatal(err)
	}
	act.Arguments = json.RawMessage(`{"memory_review_interval":90}`)
	if result := dispatch(3); !result.Skip || result.Result != nil {
		t.Fatal("denied operation executed")
	}
	after, _, err := f.a.readWorkspaceSettings(ctx, f.ws)
	if err != nil || !reflect.DeepEqual(saved, after) {
		t.Fatal("denied operation changed preferences")
	}
	var success, denied, audit int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FILTER (WHERE status='succeeded'),count(*) FILTER (WHERE status='denied') FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 AND action=$3", f.ws, tk.ID, act.Action).Scan(&success, &denied); err != nil {
		t.Fatal(err)
	}
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND action='workspace.maintenance_updated'", f.ws).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if success != 1 || denied != 1 || audit != 1 {
		t.Fatalf("receipts/audit unexpected: %d/%d/%d", success, denied, audit)
	}
}
