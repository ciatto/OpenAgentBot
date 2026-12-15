package main

import (
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/providers"
	"strings"
	"time"
)

type coordinatorModelChoice struct {
	ProviderID string `json:"provider_id"`
	ModelID    string `json:"model_id"`
}

func parseCoordinatorModelChoice(raw json.RawMessage) (coordinatorModelChoice, error) {
	var c coordinatorModelChoice
	if len(raw) == 0 || len(raw) > 512 {
		return c, errInvalid
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || len(m) != 2 {
		return c, errInvalid
	}
	if _, ok := m["provider_id"]; !ok {
		return c, errInvalid
	}
	if _, ok := m["model_id"]; !ok {
		return c, errInvalid
	}
	if json.Unmarshal(raw, &c) != nil || c.ProviderID == "" || c.ModelID == "" || len(c.ProviderID) > 64 || len(c.ModelID) > 160 || c.ProviderID != strings.TrimSpace(c.ProviderID) || c.ModelID != strings.TrimSpace(c.ModelID) {
		return coordinatorModelChoice{}, errInvalid
	}
	switch c.ProviderID {
	case providers.ProviderCodex, providers.ProviderAntigravity, providers.ProviderClaude:
	default:
		return coordinatorModelChoice{}, errInvalid
	}
	return c, nil
}
func coordinatorModelAvailable(c coordinatorModelChoice, d providers.ProviderDetection, models []providers.ModelOption, err error) bool {
	if err != nil || !d.Installed || !d.LoggedIn || d.ProviderID != c.ProviderID {
		return false
	}
	for _, m := range models {
		if m.ID == c.ModelID && m.ID != "" && (m.ProviderID == "" || m.ProviderID == c.ProviderID) {
			return true
		}
	}
	return false
}
func (a *application) updateCoordinatorDefaultModel(ctx context.Context, t task, raw json.RawMessage) (any, error) {
	c, err := parseCoordinatorModelChoice(raw)
	if err != nil {
		return nil, err
	}
	if _, err = a.coordinatorOwner(ctx, t); err != nil {
		return nil, err
	}
	if a.providers == nil {
		return nil, errInvalid
	}
	d, ok := a.providers.Driver(c.ProviderID)
	if !ok {
		return nil, errInvalid
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	detected := d.Detect(timeoutCtx)
	if !detected.Installed || !detected.LoggedIn || detected.ProviderID != c.ProviderID {
		return nil, errInvalid
	}
	models, err := d.ListModels(timeoutCtx, providers.AccountConfig{ProviderID: c.ProviderID, ID: "default"})
	if !coordinatorModelAvailable(c, detected, models, err) {
		return nil, errInvalid
	}
	return a.persistCoordinatorDefaultModel(ctx, t, c)
}
func (a *application) persistCoordinatorDefaultModel(ctx context.Context, t task, c coordinatorModelChoice) (any, error) {
	who, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return nil, err
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := a.checkCoordinatorOwnerTx(ctx, tx, who, t); err != nil {
		return nil, err
	}
	defaults, _ := json.Marshal(defaultWorkspaceSettings())
	patch, _ := json.Marshal(map[string]string{"default_provider_id": c.ProviderID, "default_model_id": c.ModelID})
	var p, m string
	err = tx.QueryRow(ctx, `INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir)
 VALUES($1,$2::jsonb || $3::jsonb,'pt-BR',2048,90,'')
 ON CONFLICT(workspace_id) DO UPDATE SET settings=bot_workspace_settings.settings || $3::jsonb,updated_at=now()
 WHERE jsonb_typeof(bot_workspace_settings.settings)='object'
 RETURNING settings->>'default_provider_id',settings->>'default_model_id'`, t.Workspace, defaults, patch).Scan(&p, &m)
	if err != nil {
		return nil, err
	}
	if p != c.ProviderID || m != c.ModelID {
		return nil, errInvalid
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'workspace.default_model_updated',$1)", t.Workspace, who.subject); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	a.emitWorkspaceWake(ctx, t.Workspace, "", map[string]any{"settings_updated": true})
	return map[string]any{"default_provider_id": p, "default_model_id": m, "persisted": true, "verification": "authenticated_runtime_catalog"}, nil
}
