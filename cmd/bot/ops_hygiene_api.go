package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	safeThemeNameRe  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,40}$`)
	unsafeCSSValueRe = regexp.MustCompile(`(?i)(url\s*\(|expression\s*\(|<script|;|@import|[{}])`)
)

func (a *application) systemStorageHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	settings := a.loadWorkspaceSettings(r.Context(), who.workspace)
	dirs := map[string]string{
		"workspaces": filepath.Join(a.cfg.dataDir, "workspaces", who.workspace),
		"media":      filepath.Join(a.cfg.dataDir, "media", who.workspace),
		"shared":     filepath.Join(a.cfg.dataDir, "shared", who.workspace),
		"themes":     filepath.Join(a.cfg.dataDir, "themes", who.workspace),
		"runtimes":   filepath.Join(a.cfg.dataDir, "runtimes"),
	}
	breakdown := map[string]int64{}
	var totalBytes int64
	for label, root := range dirs {
		var dirBytes int64
		_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, iErr := d.Info(); iErr == nil {
				dirBytes += info.Size()
			}
			return nil
		})
		breakdown[label] = dirBytes
		totalBytes += dirBytes
	}

	var msgCount, mediaCount int64
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_messages WHERE workspace_id=$1`, who.workspace).Scan(&msgCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_media_assets WHERE workspace_id=$1`, who.workspace).Scan(&mediaCount)

	quotaMB := settings.StorageQuotaMB
	if quotaMB <= 0 {
		quotaMB = 2048
	}
	retentionDays := settings.RetentionDays
	if retentionDays <= 0 {
		retentionDays = 90
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total_bytes":       totalBytes,
		"quota_mb":          quotaMB,
		"quota_enforcement": "reporting_only",
		"retention_days":    retentionDays,
		"used_percent":      float64(totalBytes) / float64(int64(quotaMB)*1024*1024) * 100.0,
		"breakdown_bytes":   breakdown,
		"messages_count":    msgCount,
		"media_assets":      mediaCount,
	})
}

func (a *application) systemStorageCleanupHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		OlderThanDays *int `json:"older_than_days"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in)
	}
	days := a.loadWorkspaceSettings(r.Context(), who.workspace).RetentionDays
	if in.OlderThanDays != nil && *in.OlderThanDays >= 0 {
		days = *in.OlderThanDays
	}
	if days <= 0 && in.OlderThanDays == nil {
		days = 90
	}
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)

	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,storage_path,size_bytes FROM bot_media_assets
WHERE workspace_id=$1 AND created_at<=$2`, who.workspace, cutoff)
	if err != nil {
		apiError(w, err)
		return
	}
	type item struct {
		id, path string
		size     int64
	}
	var toDelete []item
	for rows.Next() {
		var it item
		if rows.Scan(&it.id, &it.path, &it.size) == nil {
			toDelete = append(toDelete, it)
		}
	}
	rows.Close()

	var freed int64
	var removed int
	for _, it := range toDelete {
		if it.path != "" && strings.HasPrefix(filepath.Clean(it.path), filepath.Clean(a.cfg.dataDir)+string(filepath.Separator)) {
			_ = os.Remove(it.path)
		}
		if _, dErr := a.db.pool.Exec(r.Context(), `DELETE FROM bot_media_assets WHERE workspace_id=$1 AND id=$2`, who.workspace, it.id); dErr == nil {
			freed += it.size
			removed++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"removed_count": removed,
		"freed_bytes":   freed,
		"cutoff_days":   days,
	})
}

func (a *application) systemDiagnosticsExportHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	settings := a.loadWorkspaceSettings(r.Context(), who.workspace)
	ready, readyErr := a.runtimeSchemaReady(r.Context())

	var auditCount, botCount, wfCount int64
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_audit WHERE workspace_id=$1`, who.workspace).Scan(&auditCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bots WHERE workspace_id=$1`, who.workspace).Scan(&botCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_workflows WHERE workspace_id=$1`, who.workspace).Scan(&wfCount)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	addJSON := func(name string, v any) {
		f, err := zw.Create(name)
		if err != nil {
			return
		}
		raw, _ := json.MarshalIndent(v, "", "  ")
		_, _ = f.Write(raw)
	}

	addJSON("summary.json", map[string]any{
		"version":              version,
		"workspace_id":         who.workspace,
		"runtime_schema_ready": ready,
		"schema_error":         errString(readyErr),
		"bots_count":           botCount,
		"workflows_count":      wfCount,
		"audit_entries":        auditCount,
		"exported_at":          time.Now().UTC().Format(time.RFC3339),
	})
	addJSON("settings_sanitized.json", map[string]any{
		"locale":                 settings.Locale,
		"autonomy_default":       settings.AutonomyDefault,
		"memory_review_interval": settings.MemoryReviewInterval,
		"default_provider_id":    settings.DefaultProviderID,
		"theme":                  settings.Theme,
		"storage_quota_mb":       settings.StorageQuotaMB,
		"retention_days":         settings.RetentionDays,
	})
	if a.providers != nil {
		addJSON("providers_detected.json", a.providers.DetectAll(r.Context()))
	}
	_ = zw.Close()

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="ciatto-diagnostics.zip"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func validateLocalThemeMap(vars map[string]string) bool {
	if len(vars) == 0 || len(vars) > 40 {
		return false
	}
	for k, v := range vars {
		if k == "base" {
			if v != "dark" && v != "light" {
				return false
			}
			continue
		}
		if !strings.HasPrefix(k, "--v2-") || unsafeCSSValueRe.MatchString(v) || len(v) > 80 {
			return false
		}
	}
	return true
}

func (a *application) themesDirForWorkspace(ws string) string {
	settings := a.loadWorkspaceSettings(context.Background(), ws)
	if custom := strings.TrimSpace(settings.ThemeDir); custom != "" && !strings.Contains(custom, "..") {
		if strings.HasPrefix(filepath.Clean(custom), filepath.Clean(a.cfg.dataDir)) {
			return filepath.Clean(custom)
		}
	}
	return filepath.Join(a.cfg.dataDir, "themes", ws)
}

func (a *application) localThemesListHTTP(w http.ResponseWriter, _ *http.Request, who actor) {
	dir := a.themesDirForWorkspace(who.workspace)
	entries, err := os.ReadDir(dir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"themes": []any{}, "theme_dir": dir})
		return
	}
	themes := []map[string]any{}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(ent.Name(), ".json")
		if !safeThemeNameRe.MatchString(name) {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(dir, ent.Name()))
		if rErr != nil {
			continue
		}
		var vars map[string]string
		if json.Unmarshal(raw, &vars) == nil && validateLocalThemeMap(vars) {
			themes = append(themes, map[string]any{"name": name, "variables": vars})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"themes": themes, "theme_dir": dir})
}

func (a *application) localThemeSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Name      string            `json:"name"`
		Variables map[string]string `json:"variables"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	name := strings.TrimSpace(in.Name)
	if !safeThemeNameRe.MatchString(name) || !validateLocalThemeMap(in.Variables) {
		writeError(w, http.StatusBadRequest, "INVALID_THEME", "Nome ou variáveis do tema inválidos/inseguros.")
		return
	}
	dir := a.themesDirForWorkspace(who.workspace)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		apiError(w, err)
		return
	}
	raw, _ := json.MarshalIndent(in.Variables, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o600); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "variables": in.Variables})
}

func (a *application) localThemeDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	name := strings.TrimSpace(r.PathValue("name"))
	if !safeThemeNameRe.MatchString(name) {
		apiError(w, errInvalid)
		return
	}
	_ = os.Remove(filepath.Join(a.themesDirForWorkspace(who.workspace), name+".json"))
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}
