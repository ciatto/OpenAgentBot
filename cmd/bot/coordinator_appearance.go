package main

import (
	"context"
	"encoding/json"
)

func appearancePatch(raw json.RawMessage) (map[string]string, error) {
	var patch map[string]string
	if len(raw) > 1024 || json.Unmarshal(raw, &patch) != nil || len(patch) == 0 || len(patch) > 2 {
		return nil, errInvalid
	}
	for key, value := range patch {
		switch key {
		case "theme":
			switch value {
			case "dark", "light", "system":
			default:
				return nil, errInvalid
			}
		case "locale":
			switch value {
			case "pt-BR", "en-US", "es-ES", "fr-FR", "de-DE", "it-IT", "ja-JP", "ko-KR", "zh-CN", "ru-RU", "nl-NL", "pl-PL", "tr-TR", "ar-SA", "he-IL":
			default:
				return nil, errInvalid
			}
		default:
			return nil, errInvalid
		}
	}
	return patch, nil
}

// Update only the requested presentation fields. The existing runtime
// dispatch retains approval and replay checks; the coordinator authority is
// revalidated inside the transaction before any persistent changes.
func (a *application) updateCoordinatorAppearance(ctx context.Context, t task, raw json.RawMessage) (any, error) {
	patch, err := appearancePatch(raw)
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
	if err := a.checkCoordinatorOwnerTx(ctx, tx, who, t); err != nil {
		return nil, err
	}
	defaults := defaultWorkspaceSettings()
	initial, err := json.Marshal(defaults)
	if err != nil {
		return nil, err
	}
	change, err := json.Marshal(patch)
	if err != nil {
		return nil, err
	}
	var theme, locale string
	// A single upsert merges the current JSON object, rather than overwriting
	// a snapshot that may have been read before another preference change.
	err = tx.QueryRow(ctx, `
INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir)
VALUES($1,$2::jsonb || $3::jsonb,COALESCE($3::jsonb->>'locale',$4),$5,$6,'')
ON CONFLICT(workspace_id) DO UPDATE SET
 settings=bot_workspace_settings.settings || $3::jsonb,
 locale=COALESCE($3::jsonb->>'locale',bot_workspace_settings.locale),
 updated_at=now()
WHERE jsonb_typeof(bot_workspace_settings.settings)='object'
RETURNING COALESCE(NULLIF(settings->>'theme',''),'system'),COALESCE(NULLIF(settings->>'locale',''),locale)`,
		t.Workspace, initial, change, defaults.Locale, defaults.StorageQuotaMB, defaults.RetentionDays).Scan(&theme, &locale)
	if err != nil {
		return nil, err
	}
	if (patch["theme"] != "" && theme != patch["theme"]) || (patch["locale"] != "" && locale != patch["locale"]) {
		return nil, errInvalid
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'workspace.appearance_updated',$1)", t.Workspace, who.subject); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	a.emitWorkspaceWake(ctx, t.Workspace, "", map[string]any{"settings_updated": true})
	return map[string]any{"updated_fields": patch, "theme": theme, "locale": locale, "persisted": true}, nil
}
