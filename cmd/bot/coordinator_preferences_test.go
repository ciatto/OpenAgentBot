package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCoordinatorPreferenceProjection(t *testing.T) {
	s := defaultWorkspaceSettings()
	s.Theme = "dark"
	s.DefaultProviderID = "fixture-provider"
	s.DefaultModelID = "fixture-model"
	s.ThemeDir = "/private/fixture-directory"
	s.CustomThemeJSON = "{\"fixture\":\"private-theme\"}"
	out := coordinatorPreferenceOverview(s, true)
	if out["theme"] != "dark" || out["persisted"] != true || out["default_model_id"] != "fixture-model" {
		t.Fatalf("unexpected preference overview: %v", out)
	}
	if out["memory_review_unit"] != "turns" || out["memory_review_execution"] != "not_certified" || out["storage_quota_enforcement"] != "reporting_only" {
		t.Fatal("maintenance runtime status overclaimed")
	}
	if out["general_preferences_write_available_in_chat"] != false {
		t.Fatal("inventory must not announce an unsupported action")
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-theme", "fixture-directory", "theme_dir", "custom_theme_json"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("unexpected field: %s", forbidden)
		}
	}
	if coordinatorPreferenceOverview(defaultWorkspaceSettings(), false)["persisted"] != false {
		t.Fatal("defaults presented as persisted")
	}
}

func TestCoordinatorPreferenceInventoryIntegration(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	read := func() map[string]any {
		t.Helper()
		result, err := f.a.inspectCoordinatorWorkspace(ctx, tk, action{})
		if err != nil {
			t.Fatal(err)
		}
		return result.(map[string]any)["preferences"].(map[string]any)
	}
	if _, err := f.a.db.pool.Exec(ctx, "DELETE FROM bot_workspace_settings WHERE workspace_id=$1", f.ws); err != nil {
		t.Fatal(err)
	}
	if read()["persisted"] != false {
		t.Fatal("default settings presented as persisted")
	}
	if _, err := f.a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir) VALUES($1,$2,'pt-BR',2048,90,'')", f.ws, []byte("{\"theme\":\"dark\",\"memory_review_interval\":42}")); err != nil {
		t.Fatal(err)
	}
	prefs := read()
	if prefs["persisted"] != true || prefs["theme"] != "dark" || prefs["memory_review_interval"] != 42 {
		t.Fatalf("unexpected preferences: %v", prefs)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := f.a.readWorkspaceSettings(cancelled, f.ws); err == nil {
		t.Fatal("database cancellation masked as default settings")
	}
}
