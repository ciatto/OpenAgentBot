package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func (a *application) resolveBotWorkDir(ctx context.Context, ws, botID string) (Bot, string, error) {
	bots, err := a.bots(ctx, ws)
	if err != nil {
		return Bot{}, "", err
	}
	for _, b := range bots {
		if b.ID == botID {
			wd := strings.TrimSpace(b.WorkspaceDir)
			if wd == "" {
				wd = filepath.Join(a.cfg.dataDir, "workspaces", ws, botID)
			}
			return b, wd, nil
		}
	}
	return Bot{}, "", errInvalid
}

// resolveContainedPath guarantees no path traversal or symlink escape leaves workDir.
func resolveContainedPath(workDir, rel string) (string, error) {
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(rel)
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, `\`) {
		return "", errors.New("path escapes bot workspace")
	}
	for _, seg := range strings.Split(strings.ReplaceAll(trimmed, `\`, "/"), "/") {
		if seg == ".." {
			return "", errors.New("path escapes bot workspace")
		}
	}
	absRoot, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		absRoot, err = filepath.Abs(workDir)
		if err != nil {
			return "", err
		}
	}
	cleanRel := strings.TrimPrefix(filepath.Clean("/"+trimmed), "/")
	if cleanRel == "." || cleanRel == "" {
		return absRoot, nil
	}
	candidate := filepath.Join(absRoot, cleanRel)
	if resolved, evalErr := filepath.EvalSymlinks(candidate); evalErr == nil {
		if resolved != absRoot && !strings.HasPrefix(resolved, absRoot+string(filepath.Separator)) {
			return "", errors.New("path escapes bot workspace")
		}
		return resolved, nil
	}
	parent := filepath.Dir(candidate)
	if resolvedParent, evalErr := filepath.EvalSymlinks(parent); evalErr == nil {
		if resolvedParent != absRoot && !strings.HasPrefix(resolvedParent, absRoot+string(filepath.Separator)) {
			return "", errors.New("path escapes bot workspace")
		}
	}
	if candidate != absRoot && !strings.HasPrefix(candidate, absRoot+string(filepath.Separator)) {
		return "", errors.New("path escapes bot workspace")
	}
	return candidate, nil
}

func (a *application) botFilesHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	bot, wd, err := a.resolveBotWorkDir(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	if bot.RunnerID != "" && a.runners != nil {
		batch, dErr := a.runners.dispatch(r.Context(), bot.RunnerID, runner.JobAssignment{
			Kind:        "list_files",
			WorkspaceID: who.workspace,
			BotID:       bot.ID,
			Path:        rel,
		}, nil)
		if dErr != nil {
			writeError(w, http.StatusBadGateway, "RUNNER_FAILED", dErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"path": rel, "entries": json.RawMessage(batch.Data)})
		return
	}

	target, err := resolveContainedPath(wd, rel)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	items, err := os.ReadDir(target)
	if err != nil {
		apiError(w, err)
		return
	}
	type fileEntry struct {
		Name     string    `json:"name"`
		Path     string    `json:"path"`
		IsDir    bool      `json:"is_dir"`
		Size     int64     `json:"size"`
		Modified time.Time `json:"modified"`
	}
	entries := make([]fileEntry, 0, len(items))
	for _, it := range items {
		if it.Name() == ".git" || it.Name() == "node_modules" {
			continue
		}
		info, _ := it.Info()
		size := int64(0)
		var mod time.Time
		if info != nil {
			size = info.Size()
			mod = info.ModTime().UTC()
		}
		entryPath := it.Name()
		if rel != "" && rel != "." {
			entryPath = filepath.ToSlash(filepath.Join(rel, it.Name()))
		}
		entries = append(entries, fileEntry{
			Name:     it.Name(),
			Path:     entryPath,
			IsDir:    it.IsDir(),
			Size:     size,
			Modified: mod,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	writeJSON(w, http.StatusOK, map[string]any{"workspace_dir": wd, "path": rel, "entries": entries})
}

func (a *application) botFileContentHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if rel == "" {
		apiError(w, errInvalid)
		return
	}
	bot, wd, err := a.resolveBotWorkDir(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	if bot.RunnerID != "" && a.runners != nil {
		batch, dErr := a.runners.dispatch(r.Context(), bot.RunnerID, runner.JobAssignment{
			Kind:        "read_file",
			WorkspaceID: who.workspace,
			BotID:       bot.ID,
			Path:        rel,
		}, nil)
		if dErr != nil {
			writeError(w, http.StatusBadGateway, "RUNNER_FAILED", dErr.Error())
			return
		}
		var out map[string]any
		_ = json.Unmarshal(batch.Data, &out)
		writeJSON(w, http.StatusOK, out)
		return
	}
	target, err := resolveContainedPath(wd, rel)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		apiError(w, errInvalid)
		return
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(target)))
		http.ServeFile(w, r, target)
		return
	}
	const maxRead = 10 << 20
	if info.Size() > maxRead {
		writeError(w, http.StatusBadRequest, "FILE_TOO_LARGE", "Arquivo excede o limite de visualização de 10 MB.")
		return
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		apiError(w, err)
		return
	}
	mimeType := http.DetectContentType(raw)
	isText := strings.HasPrefix(mimeType, "text/") || strings.Contains(mimeType, "json") || strings.Contains(mimeType, "xml") || isTextExtension(target)
	if !isText {
		writeJSON(w, http.StatusOK, map[string]any{
			"path":      rel,
			"name":      filepath.Base(target),
			"size":      info.Size(),
			"mime_type": mimeType,
			"binary":    true,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      rel,
		"name":      filepath.Base(target),
		"size":      info.Size(),
		"mime_type": mimeType,
		"content":   string(raw),
	})
}

func isTextExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ts", ".tsx", ".js", ".jsx", ".go", ".py", ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".sql", ".css", ".html", ".sh", ".env", ".swift", ".rs":
		return true
	}
	return false
}

func (a *application) botFileUploadHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	_, wd, err := a.resolveBotWorkDir(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 26<<20)
	if err := r.ParseMultipartForm(25 << 20); err != nil {
		apiError(w, errInvalid)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	defer file.Close()

	base := filepath.Base(strings.TrimSpace(header.Filename))
	if base == "" || base == "." || base == ".." {
		base = "upload.bin"
	}
	rel := filepath.Join("uploads", newID("up")+"_"+base)
	dest, err := resolveContainedPath(wd, rel)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		apiError(w, err)
		return
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		apiError(w, err)
		return
	}
	n, copyErr := io.Copy(out, io.LimitReader(file, 25<<20))
	closeErr := out.Close()
	if copyErr != nil {
		apiError(w, copyErr)
		return
	}
	if closeErr != nil {
		apiError(w, closeErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":      base,
		"path":      filepath.ToSlash(rel),
		"full_path": dest,
		"size":      n,
		"url":       fmt.Sprintf("/api/bots/%s/files/content?path=%s&download=1", botID, url.QueryEscape(filepath.ToSlash(rel))),
	})
}

func (a *application) botGitDiffHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	bot, wd, err := a.resolveBotWorkDir(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	if bot.RunnerID != "" && a.runners != nil {
		batch, dErr := a.runners.dispatch(r.Context(), bot.RunnerID, runner.JobAssignment{
			Kind:        "git_diff",
			WorkspaceID: who.workspace,
			BotID:       bot.ID,
		}, nil)
		if dErr != nil {
			writeError(w, http.StatusBadGateway, "RUNNER_FAILED", dErr.Error())
			return
		}
		var out map[string]any
		_ = json.Unmarshal(batch.Data, &out)
		writeJSON(w, http.StatusOK, out)
		return
	}
	if err := os.MkdirAll(wd, 0755); err != nil {
		apiError(w, err)
		return
	}
	cctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	statusOut, err := exec.CommandContext(cctx, "git", "-C", wd, "status", "--porcelain").CombinedOutput()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"is_repo": false, "status": "", "diff": ""})
		return
	}
	diffOut, _ := exec.CommandContext(cctx, "git", "-C", wd, "diff").CombinedOutput()
	diffStr := string(diffOut)
	if len(diffStr) > 512<<10 {
		diffStr = diffStr[:512<<10] + "\n... [diff truncado]"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"is_repo": true,
		"status":  string(statusOut),
		"diff":    diffStr,
	})
}
