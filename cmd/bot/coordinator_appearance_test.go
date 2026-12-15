package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestAppearancePatch(t *testing.T) {
	for _, raw := range []string{`{}`, `null`, `{"theme":null}`, `{"theme":"custom"}`, `{"locale":"invalid"}`, `{"autonomy_default":"autonomous"}`, `{"theme":"dark","retention_days":"1"}`, `{"theme":1}`, `{"locale":"pt-BR"}{}`} {
		if _, err := appearancePatch(json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid patch accepted: %s", raw)
		}
	}
	for _, raw := range []string{`{"theme":"dark"}`, `{"theme":"light","locale":"pt-BR"}`, `{"locale":"ar-SA"}`} {
		if _, err := appearancePatch(json.RawMessage(raw)); err != nil {
			t.Fatalf("valid patch rejected: %s", raw)
		}
	}
	if !coordinatorAdminAction("update_workspace_appearance") || !objectiveRequiresLocalAdministration("Mudar o tema do workspace") {
		t.Fatal("missing appearance administration contract")
	}
}

func TestCoordinatorAppearanceIntegration(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	read := func(ws string) workspaceSettings {
		t.Helper()
		s, _, err := f.a.readWorkspaceSettings(ctx, ws)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := defaultWorkspaceSettings()
	before.MemoryReviewInterval = 42
	before.DefaultProviderID = "fixture-provider"
	before.DefaultModelID = "fixture-model"
	before.RetentionDays = 120
	original, _ := json.Marshal(before)
	if _, err := f.a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir) VALUES($1,$2,$3,$4,$5,'') ON CONFLICT(workspace_id) DO UPDATE SET settings=EXCLUDED.settings,locale=EXCLUDED.locale,storage_quota_mb=EXCLUDED.storage_quota_mb,retention_days=EXCLUDED.retention_days", f.ws, original, before.Locale, before.StorageQuotaMB, before.RetentionDays); err != nil {
		t.Fatal(err)
	}
	other := newTenancyFixture(t)
	// Use the same database pool for an independent workspace.
	otherBefore := read(other.ws)
	act := action{Action: "update_workspace_appearance", Arguments: json.RawMessage(`{"theme":"dark","locale":"en-US"}`)}
	for _, invalid := range []task{
		{ID: tk.ID, Workspace: tk.Workspace, BotID: f.bot.ID, Revision: tk.Revision},
		{ID: tk.ID, Workspace: tk.Workspace, BotID: "ciatto", Revision: tk.Revision + 1},
		{ID: tk.ID, Workspace: tk.Workspace, BotID: "ciatto", Revision: tk.Revision, Callback: true},
		{ID: tk.ID, Workspace: other.ws, BotID: "ciatto", Revision: tk.Revision},
	} {
		if _, err := f.a.updateCoordinatorAppearance(ctx, invalid, act.Arguments); !errors.Is(err, errActionDenied) {
			t.Fatalf("invalid authority accepted: %v", err)
		}
	}
	if !reflect.DeepEqual(read(f.ws), before) {
		t.Fatal("rejected change altered settings")
	}
	mode, err := f.a.actionPolicy(ctx, f.ws, f.bot.ID, act)
	if err != nil || mode != "deny" {
		t.Fatalf("non-coordinator policy: %s %v", mode, err)
	}
	if _, err := f.a.performActionV2(ctx, f.owner, tk, bot, act, 1); err != nil {
		t.Fatal(err)
	}
	expected := before
	expected.Theme = "dark"
	expected.Locale = "en-US"
	if !reflect.DeepEqual(read(f.ws), expected) {
		t.Fatal("appearance change lost unrelated settings")
	}
	if !reflect.DeepEqual(read(other.ws), otherBefore) {
		t.Fatal("cross-workspace change")
	}
	if _, err := f.a.updateCoordinatorAppearance(ctx, tk, json.RawMessage(`{"theme":"light"}`)); err != nil {
		t.Fatal(err)
	}
	expected.Theme = "light"
	if !reflect.DeepEqual(read(f.ws), expected) {
		t.Fatal("partial update lost locale or other preferences")
	}
}

func TestCoordinatorAppearanceDispatchIntegration(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	session, err := f.a.db.open(tk.Session, tk.Workspace+":"+tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Start without a saved preferences row.
	if _, err := f.a.db.pool.Exec(ctx, "DELETE FROM bot_workspace_settings WHERE workspace_id=$1", f.ws); err != nil {
		t.Fatal(err)
	}
	act := action{Action: "update_workspace_appearance", Arguments: json.RawMessage(`{"theme":"dark"}`)}
	dispatch := func(a action, step int) runtimeV2DispatchResult {
		t.Helper()
		result, err := f.a.dispatchRuntimeV2Action(ctx, session, f.owner, tk, bot, a, step, executionBudget{}, false, directReadRecipe{}, "")
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := dispatch(act, 1); result.Skip || result.Result == nil {
		t.Fatal("appearance action did not execute")
	}
	if result := dispatch(act, 2); !result.Skip {
		t.Fatal("completed action was repeated")
	}
	prefs, persisted, err := f.a.readWorkspaceSettings(ctx, f.ws)
	if err != nil || !persisted || prefs.Theme != "dark" || prefs.Locale != "pt-BR" {
		t.Fatal("initial settings not persisted")
	}
	if _, err = f.a.savePolicy(ctx, f.owner, ActionPolicy{BotID: bot.ID, Action: act.Action, Mode: "deny"}, bot.ID); err != nil {
		t.Fatal(err)
	}
	act.Arguments = json.RawMessage(`{"theme":"light"}`)
	if result := dispatch(act, 3); !result.Skip || result.Result != nil {
		t.Fatal("denied action executed")
	}
	after, _, err := f.a.readWorkspaceSettings(ctx, f.ws)
	if err != nil || !reflect.DeepEqual(prefs, after) {
		t.Fatal("denied action changed settings")
	}
	var successful, denied, audits int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FILTER (WHERE status='succeeded'),count(*) FILTER (WHERE status='denied') FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 AND action=$3", f.ws, tk.ID, act.Action).Scan(&successful, &denied); err != nil {
		t.Fatal(err)
	}
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND action='workspace.appearance_updated' AND actor_id=$2", f.ws, f.owner.subject).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if successful != 1 || denied != 1 || audits != 1 {
		t.Fatalf("unexpected receipts or audits: %d/%d/%d", successful, denied, audits)
	}
}
