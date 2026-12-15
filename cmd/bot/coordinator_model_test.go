package main

import (
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/providers"
	"reflect"
	"testing"
)

func TestCoordinatorModelChoiceValidation(t *testing.T) {
	for _, s := range []string{
		`null`, `{}`, `{"provider_id":"codex"}`, `{"provider_id":"codex","model_id":""}`,
		`{"provider_id":"invalid","model_id":"x"}`, `{"provider_id":"codex","model_id":"model","token":"fixture"}`,
		`{"provider_id":"codex","model_id":null}`, `{"provider_id":" codex","model_id":"model"}`,
	} {
		if _, err := parseCoordinatorModelChoice(json.RawMessage(s)); err == nil {
			t.Fatalf("invalid input accepted: %s", s)
		}
	}
	c, err := parseCoordinatorModelChoice(json.RawMessage(`{"provider_id":"codex","model_id":"catalog-model"}`))
	if err != nil {
		t.Fatal(err)
	}
	d := providers.ProviderDetection{ProviderID: "codex", Installed: true, LoggedIn: true}
	m := []providers.ModelOption{{ID: "catalog-model", ProviderID: "codex"}}
	if !coordinatorModelAvailable(c, d, m, nil) {
		t.Fatal("available model rejected")
	}
	d.LoggedIn = false
	if coordinatorModelAvailable(c, d, m, nil) {
		t.Fatal("logged-out account accepted")
	}
	d.LoggedIn = true
	m[0].ID = "not-offered"
	if coordinatorModelAvailable(c, d, m, nil) {
		t.Fatal("unlisted model accepted")
	}
	if !coordinatorAdminAction("update_workspace_default_model") {
		t.Fatal("owner guard missing")
	}
}
func TestCoordinatorDefaultModelPersistenceIntegration(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	before := defaultWorkspaceSettings()
	before.Theme = "dark"
	before.MemoryReviewInterval = 48
	before.RetentionDays = 120
	raw, _ := json.Marshal(before)
	if _, err := f.a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir) VALUES($1,$2,$3,$4,$5,'')", f.ws, raw, before.Locale, before.StorageQuotaMB, before.RetentionDays); err != nil {
		t.Fatal(err)
	}
	choice := coordinatorModelChoice{ProviderID: "codex", ModelID: "fixture-catalog-model"}
	if _, err := f.a.persistCoordinatorDefaultModel(ctx, tk, choice); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.a.readWorkspaceSettings(ctx, f.ws)
	if err != nil || got.DefaultProviderID != "codex" || got.DefaultModelID != "fixture-catalog-model" {
		t.Fatal("model not persisted")
	}
	before.DefaultProviderID = "codex"
	before.DefaultModelID = "fixture-catalog-model"
	if !reflect.DeepEqual(got, before) {
		t.Fatalf("unrelated settings altered: %+v", got)
	}
	other := newTenancyFixture(t)
	otherBefore, _, err := f.a.readWorkspaceSettings(ctx, other.ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.persistCoordinatorDefaultModel(ctx, task{ID: tk.ID, Workspace: other.ws, BotID: bot.ID, Revision: tk.Revision}, choice); err == nil {
		t.Fatal("cross workspace accepted")
	}
	if _, err := f.a.persistCoordinatorDefaultModel(ctx, task{ID: tk.ID, Workspace: tk.Workspace, BotID: tk.BotID, Revision: tk.Revision + 1}, choice); err == nil {
		t.Fatal("stale action accepted")
	}
	otherAfter, _, err := f.a.readWorkspaceSettings(ctx, other.ws)
	if err != nil || !reflect.DeepEqual(otherAfter, otherBefore) {
		t.Fatal("foreign workspace altered")
	}
	updated, _, err := f.a.readWorkspaceSettings(ctx, f.ws)
	if err != nil || !reflect.DeepEqual(updated, got) {
		t.Fatal("invalid request modified state")
	}
	var audits int
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND action='workspace.default_model_updated' AND actor_id=$2", f.ws, f.owner.subject).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit missing: %d %v", audits, err)
	}
}

func TestCoordinatorModelRequiresAuthenticatedProviderIntegration(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	act := action{Action: "update_workspace_default_model", Arguments: json.RawMessage(`{"provider_id":"codex","model_id":"unverified-model"}`)}
	if _, err := f.a.performActionV2(context.Background(), f.owner, tk, bot, act, 1); err == nil {
		t.Fatal("model accepted without a provider manager")
	}
	settings, persisted, err := f.a.readWorkspaceSettings(context.Background(), f.ws)
	if err != nil || persisted || settings.DefaultModelID != "" {
		t.Fatal("blocked model request persisted")
	}
	mode, err := f.a.actionPolicy(context.Background(), f.ws, f.bot.ID, act)
	if err != nil || mode != "deny" {
		t.Fatalf("unprivileged model action: %s %v", mode, err)
	}
}
