package main

import (
	"context"
	"encoding/json"
)

func parseCoordinatorMaintenance(raw json.RawMessage) (map[string]int, error) {
	var patch map[string]int
	if len(raw) == 0 || len(raw) > 512 || json.Unmarshal(raw, &patch) != nil || len(patch) < 1 || len(patch) > 2 {
		return nil, errInvalid
	}
	for k, v := range patch {
		switch k {
		case "memory_review_interval":
			if v < 0 || v > 200 {
				return nil, errInvalid
			}
		case "storage_quota_mb":
			if v < 128 || v > 102400 {
				return nil, errInvalid
			}
		default:
			return nil, errInvalid
		}
	}
	return patch, nil
}
func (a *application) updateCoordinatorMaintenance(ctx context.Context, t task, raw json.RawMessage) (any, error) {
	patch, err := parseCoordinatorMaintenance(raw)
	if err != nil {
		return nil, err
	}
	who, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return nil, err
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = a.checkCoordinatorOwnerTx(ctx, tx, who, t); err != nil {
		return nil, err
	}
	defaults, _ := json.Marshal(defaultWorkspaceSettings())
	change, _ := json.Marshal(patch)
	var interval, quota int
	err = tx.QueryRow(ctx, `
 INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir)
 VALUES($1,$2::jsonb||$3::jsonb,'pt-BR',COALESCE(($3::jsonb->>'storage_quota_mb')::integer,2048),90,'')
 ON CONFLICT(workspace_id) DO UPDATE SET
 settings=bot_workspace_settings.settings||$3::jsonb,
 storage_quota_mb=COALESCE(($3::jsonb->>'storage_quota_mb')::integer,bot_workspace_settings.storage_quota_mb),
 updated_at=now()
 WHERE jsonb_typeof(bot_workspace_settings.settings)='object'
 RETURNING COALESCE((settings->>'memory_review_interval')::integer,20),storage_quota_mb`,
		t.Workspace, defaults, change).Scan(&interval, &quota)
	if err != nil {
		return nil, err
	}
	if x, ok := patch["memory_review_interval"]; ok && interval != x {
		return nil, errInvalid
	}
	if x, ok := patch["storage_quota_mb"]; ok && quota != x {
		return nil, errInvalid
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'workspace.maintenance_updated',$1)", t.Workspace, who.subject); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	a.emitWorkspaceWake(ctx, t.Workspace, "", map[string]any{"settings_updated": true})
	return map[string]any{"updated_fields": patch, "memory_review_interval": interval, "storage_quota_mb": quota, "persisted": true, "memory_review_unit": "turns", "memory_review_execution": "not_certified", "storage_quota_enforcement": "reporting_only"}, nil
}
