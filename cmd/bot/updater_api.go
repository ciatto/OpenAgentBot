package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/updater"
)

func (a *application) systemUpdateCheckHTTP(w http.ResponseWriter, r *http.Request, _ actor) {
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if channel != "beta" {
		channel = "stable"
	}
	manifest := updater.ReleaseManifest{
		Version:  version,
		Channel:  channel,
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
		Notes:    "Versão atual instalada e verificada.",
	}
	if feedURL := strings.TrimSpace(envOr("CIATTO_UPDATE_MANIFEST_URL", "")); feedURL != "" {
		if parsed, err := url.Parse(feedURL); err == nil && parsed.Scheme == "https" {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					_ = json.NewDecoder(http.MaxBytesReader(w, resp.Body, 256<<10)).Decode(&manifest)
				}
			}
		}
	}
	res := updater.CheckUpdate(version, channel, manifest)
	writeJSON(w, http.StatusOK, map[string]any{
		"check":    res,
		"platform": runtime.GOOS,
		"arch":     runtime.GOARCH,
	})
}

func (a *application) systemUpdateApplyHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		StagedPath string `json:"staged_path"`
		TargetPath string `json:"target_path"`
		SHA256     string `json:"sha256"`
		DryRun     bool   `json:"dry_run"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.DryRun || (strings.TrimSpace(in.StagedPath) == "" && strings.TrimSpace(in.SHA256) == "") {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"dry_run": true,
			"version": version,
			"message": "Nenhuma atualização pendente para aplicar neste host.",
		})
		return
	}
	cleanStage := filepath.Clean(strings.TrimSpace(in.StagedPath))
	if strings.Contains(cleanStage, "..") || strings.TrimSpace(in.SHA256) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_UPDATE_PACKAGE", "Caminho staged_path ou sha256 inválido.")
		return
	}
	target := strings.TrimSpace(in.TargetPath)
	if target == "" {
		target = filepath.Join(a.cfg.dataDir, "bin", "ciatto-bot")
	} else {
		cleanTarget := filepath.Clean(target)
		if strings.Contains(cleanTarget, "..") {
			writeError(w, http.StatusBadRequest, "INVALID_TARGET_PATH", "Target path inválido.")
			return
		}
		target = cleanTarget
	}
	backup, err := updater.StageAndApply(cleanStage, target, in.SHA256)
	if err != nil {
		writeError(w, http.StatusBadRequest, "UPDATE_APPLY_FAILED", err.Error())
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'system.update.applied',$3)`,
		who.workspace, who.subject, target)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"applied_to":  target,
		"backup_path": backup,
	})
}
