package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/runner"
	"github.com/jackc/pgx/v5"
)

type queueItem struct {
	ID          string          `json:"id"`
	ChannelID   string          `json:"channel_id"`
	ThreadID    string          `json:"thread_id"`
	BotID       string          `json:"bot_id"`
	SenderID    string          `json:"sender_id"`
	Content     string          `json:"content"`
	Attachments json.RawMessage `json:"attachments,omitempty"`
	Position    int64           `json:"position"`
	Status      string          `json:"status"`
	TaskID      string          `json:"task_id,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

type threadView struct {
	ID        string    `json:"id"`
	BotID     string    `json:"bot_id"`
	ChannelID string    `json:"channel_id"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type folderView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	SortOrder int    `json:"sort_order"`
}

type workspaceSettings struct {
	AutonomyDefault      string `json:"autonomy_default"`
	MemoryReviewInterval int    `json:"memory_review_interval"`
	DefaultProviderID    string `json:"default_provider_id"`
	DefaultModelID       string `json:"default_model_id"`
	Theme                string `json:"theme"`
	CustomThemeJSON      string `json:"custom_theme_json,omitempty"`
	Locale               string `json:"locale,omitempty"`
	StorageQuotaMB       int    `json:"storage_quota_mb,omitempty"`
	RetentionDays        int    `json:"retention_days,omitempty"`
	ThemeDir             string `json:"theme_dir,omitempty"`
}

func defaultWorkspaceSettings() workspaceSettings {
	return workspaceSettings{
		AutonomyDefault:      providers.AutonomyAutonomous,
		MemoryReviewInterval: 20,
		Theme:                "system",
		Locale:               "pt-BR",
		StorageQuotaMB:       2048,
		RetentionDays:        90,
	}
}

func (a *application) loadWorkspaceSettings(ctx context.Context, ws string) workspaceSettings {
	out, _, err := a.readWorkspaceSettings(ctx, ws)
	if err != nil {
		return defaultWorkspaceSettings()
	}
	return out
}

// Unlike the compatibility loader, an administrative inspection must not
// present a database failure as confirmed default configuration.
func (a *application) readWorkspaceSettings(ctx context.Context, ws string) (workspaceSettings, bool, error) {
	out := defaultWorkspaceSettings()
	var raw []byte
	var loc, tdir string
	var quota, ret int
	if err := a.db.pool.QueryRow(ctx, `SELECT settings,locale,storage_quota_mb,retention_days,theme_dir FROM bot_workspace_settings WHERE workspace_id=$1`, ws).
		Scan(&raw, &loc, &quota, &ret, &tdir); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, false, nil
		}
		return workspaceSettings{}, false, err
	} else {
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &out); err != nil {
				return workspaceSettings{}, false, err
			}
		}
		if loc != "" && out.Locale == "" {
			out.Locale = loc
		}
		if quota > 0 && out.StorageQuotaMB == 0 {
			out.StorageQuotaMB = quota
		}
		if ret > 0 && out.RetentionDays == 0 {
			out.RetentionDays = ret
		}
		if tdir != "" && out.ThemeDir == "" {
			out.ThemeDir = tdir
		}
	}
	if out.AutonomyDefault == "" {
		out.AutonomyDefault = providers.AutonomyAutonomous
	}
	if out.Theme == "" {
		out.Theme = "system"
	}
	if out.Locale == "" {
		out.Locale = "pt-BR"
	}
	if out.StorageQuotaMB <= 0 {
		out.StorageQuotaMB = 2048
	}
	if out.RetentionDays <= 0 {
		out.RetentionDays = 90
	}
	return out, true, nil
}

func (a *application) loadFolders(ctx context.Context, ws string) ([]folderView, error) {
	rows, err := a.db.pool.Query(ctx, `SELECT id,name,color,sort_order FROM bot_sidebar_folders WHERE workspace_id=$1 ORDER BY sort_order,created_at`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []folderView{}
	for rows.Next() {
		var f folderView
		if err := rows.Scan(&f.ID, &f.Name, &f.Color, &f.SortOrder); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (a *application) loadThreads(ctx context.Context, ws, botID string) ([]threadView, error) {
	q := `SELECT id,bot_id,channel_id,title,status,created_at,updated_at FROM bot_threads WHERE workspace_id=$1 AND status='open'`
	args := []any{ws}
	if botID != "" {
		q += " AND bot_id=$2"
		args = append(args, botID)
	}
	q += " ORDER BY updated_at DESC LIMIT 200"
	rows, err := a.db.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []threadView{}
	for rows.Next() {
		var tv threadView
		if err := rows.Scan(&tv.ID, &tv.BotID, &tv.ChannelID, &tv.Title, &tv.Status, &tv.CreatedAt, &tv.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, tv)
	}
	return out, rows.Err()
}

func (a *application) loadQueueItems(ctx context.Context, ws, channel, thread string) ([]queueItem, error) {
	q := `SELECT id,channel_id,thread_id,bot_id,sender_id,content,attachments,position,status,task_id,created_at
FROM bot_message_queue WHERE workspace_id=$1 AND status IN ('queued','paused')`
	args := []any{ws}
	if channel != "" {
		q += " AND channel_id=$2"
		args = append(args, channel)
		if thread != "" {
			q += " AND thread_id=$3"
			args = append(args, thread)
		}
	}
	q += " ORDER BY position ASC LIMIT 100"
	rows, err := a.db.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []queueItem{}
	for rows.Next() {
		var qi queueItem
		if err := rows.Scan(&qi.ID, &qi.ChannelID, &qi.ThreadID, &qi.BotID, &qi.SenderID, &qi.Content, &qi.Attachments, &qi.Position, &qi.Status, &qi.TaskID, &qi.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, qi)
	}
	return out, rows.Err()
}

func (a *application) loadUnreadCounts(ctx context.Context, ws, subject string) map[string]int {
	counts := map[string]int{}
	rows, err := a.db.pool.Query(ctx, `
SELECT m.channel_id, count(*)::int
FROM bot_messages m
LEFT JOIN bot_channel_reads r ON r.workspace_id=m.workspace_id AND r.actor_subject=$2 AND r.channel_id=m.channel_id
WHERE m.workspace_id=$1 AND m.deleted_at IS NULL AND NOT m.quiet AND m.role='bot'
  AND m.seq > COALESCE(r.last_read_seq, 0)
GROUP BY m.channel_id`, ws, subject)
	if err != nil {
		return counts
	}
	defer rows.Close()
	for rows.Next() {
		var ch string
		var n int
		if rows.Scan(&ch, &n) == nil && n > 0 {
			counts[ch] = n
		}
	}
	return counts
}

func (a *application) loadContextStates(ctx context.Context, ws string) []map[string]any {
	rows, err := a.db.pool.Query(ctx, `
SELECT bot_id,channel_id,thread_id,provider_id,account_id,model_id,context_used_tokens,context_window_tokens,context_breakdown,last_compacted_at,updated_at
FROM bot_provider_sessions WHERE workspace_id=$1 AND active=true`, ws)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var botID, chID, thID, provID, acctID, modID string
		var used, win int64
		var breakdown json.RawMessage
		var compacted *time.Time
		var updated time.Time
		if rows.Scan(&botID, &chID, &thID, &provID, &acctID, &modID, &used, &win, &breakdown, &compacted, &updated) == nil {
			out = append(out, map[string]any{
				"bot_id":                botID,
				"channel_id":            chID,
				"thread_id":             thID,
				"provider_id":           provID,
				"account_id":            acctID,
				"model_id":              modID,
				"context_used_tokens":   used,
				"context_window_tokens": win,
				"context_breakdown":     breakdown,
				"last_compacted_at":     compacted,
				"updated_at":            updated,
			})
		}
	}
	return out
}

func (a *application) queueListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	items, err := a.loadQueueItems(r.Context(), who.workspace, r.URL.Query().Get("channel"), r.URL.Query().Get("thread"))
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": items})
}

func (a *application) queueEnqueueOrSteerHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ChannelID   string          `json:"channel_id"`
		ThreadID    string          `json:"thread_id"`
		BotID       string          `json:"bot_id"`
		Content     string          `json:"content"`
		Attachments json.RawMessage `json:"attachments"`
		Mode        string          `json:"mode"` // queue | steer
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Content) == "" || len(in.Content) > maxTaskInputBytes {
		apiError(w, errInvalid)
		return
	}
	in.ThreadID = normalizeThreadID(in.ThreadID)
	if in.BotID == "" {
		in.BotID = in.ChannelID
	}
	if len(in.Attachments) == 0 {
		in.Attachments = json.RawMessage(`[]`)
	}
	if strings.EqualFold(strings.TrimSpace(in.Mode), "steer") {
		if err := a.steerRunningSession(r.Context(), who, in.ChannelID, in.ThreadID, in.BotID, in.Content); err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"steered": true})
			return
		}
	}
	id := newID("qmsg")
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_message_queue(workspace_id,id,channel_id,thread_id,bot_id,sender_id,content,attachments,status)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,'queued')`,
		who.workspace, id, in.ChannelID, in.ThreadID, in.BotID, who.subject, strings.TrimSpace(in.Content), in.Attachments)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, in.ChannelID, map[string]any{"queue_changed": true})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "queued"})
}

func (a *application) steerRunningSession(ctx context.Context, who actor, channelID, threadID, botID, text string) error {
	sessionKey := runtimeSessionKey(who.workspace, botID, channelID, normalizeThreadID(threadID))
	var runnerID string
	_ = a.db.pool.QueryRow(ctx, `SELECT runner_id FROM bots WHERE workspace_id=$1 AND id=$2`, who.workspace, botID).Scan(&runnerID)
	var err error
	if runnerID != "" && a.runners != nil {
		_, err = a.runners.dispatch(ctx, runnerID, runner.JobAssignment{
			Kind:        "steer",
			WorkspaceID: who.workspace,
			BotID:       botID,
			SessionKey:  sessionKey,
			Text:        text,
		}, nil)
	} else if a.providers != nil {
		err = a.providers.Steer(ctx, sessionKey, text)
	} else {
		return errors.New("no active session")
	}
	if err != nil {
		return err
	}
	// Persist user steer message in the chat log so transcript stays truthful.
	msg := Message{
		ID: newID("msg"), Channel: channelID, ThreadID: normalizeThreadID(threadID),
		SenderID: who.subject, Name: "Você (steer)", Role: "user", Content: text, Status: "complete", At: time.Now().UTC(),
	}
	_ = a.persistStandaloneMessage(ctx, who.workspace, &msg)
	return nil
}

func (a *application) queueItemActionHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	act := strings.TrimSpace(r.PathValue("action"))
	if id == "" {
		apiError(w, errInvalid)
		return
	}
	var qi queueItem
	err := a.db.pool.QueryRow(r.Context(), `
SELECT id,channel_id,thread_id,bot_id,content FROM bot_message_queue WHERE workspace_id=$1 AND id=$2`, who.workspace, id).
		Scan(&qi.ID, &qi.ChannelID, &qi.ThreadID, &qi.BotID, &qi.Content)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	switch act {
	case "pause":
		_, err = a.db.pool.Exec(r.Context(), `UPDATE bot_message_queue SET status='paused' WHERE workspace_id=$1 AND id=$2 AND status='queued'`, who.workspace, id)
	case "resume":
		_, err = a.db.pool.Exec(r.Context(), `UPDATE bot_message_queue SET status='queued' WHERE workspace_id=$1 AND id=$2 AND status='paused'`, who.workspace, id)
	case "steer":
		if sErr := a.steerRunningSession(r.Context(), who, qi.ChannelID, qi.ThreadID, qi.BotID, qi.Content); sErr != nil {
			writeError(w, http.StatusConflict, "NO_ACTIVE_TURN", "Nenhum turno ativo aceitou direcionamento agora; o item permanece na fila.")
			return
		}
		_, err = a.db.pool.Exec(r.Context(), `UPDATE bot_message_queue SET status='steered' WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	default:
		apiError(w, errInvalid)
		return
	}
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, qi.ChannelID, map[string]any{"queue_changed": true})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *application) queueDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `UPDATE bot_message_queue SET status='cancelled' WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"queue_changed": true})
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
}

func (a *application) reactMessageHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Emoji string `json:"emoji"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Emoji) == "" || len(in.Emoji) > 16 {
		apiError(w, errInvalid)
		return
	}
	emoji := strings.TrimSpace(in.Emoji)
	var channel string
	var raw json.RawMessage
	err := a.db.pool.QueryRow(r.Context(), `SELECT channel_id,reactions FROM bot_messages WHERE workspace_id=$1 AND id=$2 AND deleted_at IS NULL`, who.workspace, id).Scan(&channel, &raw)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	type reaction struct {
		Emoji string   `json:"emoji"`
		Users []string `json:"users"`
	}
	var list []reaction
	_ = json.Unmarshal(raw, &list)
	updated := false
	for i := range list {
		if list[i].Emoji == emoji {
			foundIdx := -1
			for j, u := range list[i].Users {
				if u == who.subject {
					foundIdx = j
					break
				}
			}
			if foundIdx >= 0 {
				list[i].Users = append(list[i].Users[:foundIdx], list[i].Users[foundIdx+1:]...)
			} else {
				list[i].Users = append(list[i].Users, who.subject)
			}
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, reaction{Emoji: emoji, Users: []string{who.subject}})
	}
	filtered := list[:0]
	for _, item := range list {
		if len(item.Users) > 0 {
			filtered = append(filtered, item)
		}
	}
	b, _ := json.Marshal(filtered)
	_, err = a.db.pool.Exec(r.Context(), `UPDATE bot_messages SET reactions=$3 WHERE workspace_id=$1 AND id=$2`, who.workspace, id, b)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, channel, map[string]any{"message_updated": id})
	writeJSON(w, http.StatusOK, map[string]any{"reactions": json.RawMessage(b)})
}

func (a *application) pinMessageHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Pinned *bool `json:"pinned"`
	}
	_ = readBody(w, r, &in)
	var channel string
	var current bool
	if err := a.db.pool.QueryRow(r.Context(), `SELECT channel_id,pinned FROM bot_messages WHERE workspace_id=$1 AND id=$2`, who.workspace, id).Scan(&channel, &current); err != nil {
		apiError(w, errInvalid)
		return
	}
	next := !current
	if in.Pinned != nil {
		next = *in.Pinned
	}
	if _, err := a.db.pool.Exec(r.Context(), `UPDATE bot_messages SET pinned=$3 WHERE workspace_id=$1 AND id=$2`, who.workspace, id, next); err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, channel, map[string]any{"message_pinned": id, "pinned": next})
	writeJSON(w, http.StatusOK, map[string]bool{"pinned": next})
}

func (a *application) deleteMessageHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var channel string
	if err := a.db.pool.QueryRow(r.Context(), `UPDATE bot_messages SET deleted_at=now() WHERE workspace_id=$1 AND id=$2 AND deleted_at IS NULL RETURNING channel_id`, who.workspace, id).Scan(&channel); err != nil {
		apiError(w, errInvalid)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, channel, map[string]any{"message_deleted": id})
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) searchMessagesHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"messages": []Message{}})
		return
	}
	rows, err := a.db.pool.Query(ctxOr(r), `
SELECT seq,id,channel_id,thread_id,sender_id,sender_name,role,content,status,task_id,created_at
FROM bot_messages
WHERE workspace_id=$1 AND deleted_at IS NULL AND ($2='' OR channel_id=$2) AND content ILIKE '%' || $3 || '%'
ORDER BY seq DESC LIMIT 50`, who.workspace, channel, q)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if rows.Scan(&m.Seq, &m.ID, &m.Channel, &m.ThreadID, &m.SenderID, &m.Name, &m.Role, &m.Content, &m.Status, &m.TaskID, &m.At) == nil {
			out = append(out, m)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

func ctxOr(r *http.Request) context.Context { return r.Context() }

func (a *application) markChannelReadHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	channel := strings.TrimSpace(r.PathValue("id"))
	if channel == "" {
		apiError(w, errInvalid)
		return
	}
	var maxSeq int64
	_ = a.db.pool.QueryRow(r.Context(), `SELECT COALESCE(max(seq),0) FROM bot_messages WHERE workspace_id=$1 AND channel_id=$2`, who.workspace, channel).Scan(&maxSeq)
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_channel_reads(workspace_id,actor_subject,channel_id,last_read_seq)
VALUES($1,$2,$3,$4)
ON CONFLICT(workspace_id,actor_subject,channel_id) DO UPDATE SET last_read_seq=GREATEST(bot_channel_reads.last_read_seq,EXCLUDED.last_read_seq),updated_at=now()`,
		who.workspace, who.subject, channel, maxSeq)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel_id": channel, "last_read_seq": maxSeq})
}

func (a *application) saveSkillFromMessageHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var botID string
	var metaBytes []byte
	if err := a.db.pool.QueryRow(r.Context(), `SELECT sender_id,metadata FROM bot_messages WHERE workspace_id=$1 AND id=$2`, who.workspace, id).Scan(&botID, &metaBytes); err != nil {
		apiError(w, errInvalid)
		return
	}
	var meta struct {
		SkillSuggestion *struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Procedure   string `json:"procedure"`
		} `json:"skill_suggestion"`
	}
	if json.Unmarshal(metaBytes, &meta) != nil || meta.SkillSuggestion == nil {
		apiError(w, errInvalid)
		return
	}
	saved, err := a.saveSkill(r.Context(), who, Skill{
		BotID:       botID,
		Name:        meta.SkillSuggestion.Name,
		Description: meta.SkillSuggestion.Description,
		Procedure:   meta.SkillSuggestion.Procedure,
		SourceKind:  "learned",
		TrustLevel:  "workspace",
	}, task{})
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"skill_saved": saved.ID})
	writeJSON(w, http.StatusOK, saved)
}

func (a *application) foldersHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	folders, err := a.loadFolders(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

func (a *application) saveFolderHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in folderView
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" || len(in.Name) > 60 {
		apiError(w, errInvalid)
		return
	}
	if in.ID == "" {
		in.ID = newID("fld")
	}
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_sidebar_folders(workspace_id,id,name,color,sort_order)
VALUES($1,$2,$3,$4,$5)
ON CONFLICT(workspace_id,id) DO UPDATE SET name=EXCLUDED.name,color=EXCLUDED.color,sort_order=EXCLUDED.sort_order`,
		who.workspace, in.ID, strings.TrimSpace(in.Name), strings.TrimSpace(in.Color), in.SortOrder)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"folder_changed": in.ID})
	writeJSON(w, http.StatusOK, in)
}

func (a *application) deleteFolderHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bots SET folder_id='' WHERE workspace_id=$1 AND folder_id=$2`, who.workspace, id)
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_sidebar_folders WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"folder_deleted": id})
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) workspaceSettingsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	writeJSON(w, http.StatusOK, a.loadWorkspaceSettings(r.Context(), who.workspace))
}

func (a *application) saveWorkspaceSettingsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in workspaceSettings
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.AutonomyDefault == "" {
		in.AutonomyDefault = providers.AutonomyAutonomous
	}
	if in.AutonomyDefault != providers.AutonomyAutonomous && in.AutonomyDefault != providers.AutonomySupervised && in.AutonomyDefault != providers.AutonomyEnterprise {
		apiError(w, errInvalid)
		return
	}
	if in.Theme == "" {
		in.Theme = "system"
	}
	if strings.TrimSpace(in.Locale) == "" {
		in.Locale = "pt-BR"
	}
	if in.StorageQuotaMB <= 0 {
		in.StorageQuotaMB = 2048
	}
	if in.RetentionDays <= 0 {
		in.RetentionDays = 90
	}
	if len(in.CustomThemeJSON) > 32<<10 || (strings.TrimSpace(in.CustomThemeJSON) != "" && !json.Valid([]byte(in.CustomThemeJSON))) {
		apiError(w, errInvalid)
		return
	}
	raw, _ := json.Marshal(in)
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_workspace_settings(workspace_id,settings,locale,storage_quota_mb,retention_days,theme_dir) VALUES($1,$2,$3,$4,$5,$6)
ON CONFLICT(workspace_id) DO UPDATE SET
  settings=EXCLUDED.settings,
  locale=EXCLUDED.locale,
  storage_quota_mb=EXCLUDED.storage_quota_mb,
  retention_days=EXCLUDED.retention_days,
  theme_dir=EXCLUDED.theme_dir,
  updated_at=now()`, who.workspace, raw, in.Locale, in.StorageQuotaMB, in.RetentionDays, in.ThemeDir)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"settings_updated": true})
	writeJSON(w, http.StatusOK, in)
}

func (a *application) botThreadsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	threads, err := a.loadThreads(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": threads})
}

func (a *application) createBotThreadHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		ChannelID string `json:"channel_id"`
		Title     string `json:"title"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.ChannelID == "" {
		in.ChannelID = botID
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Nova conversa lateral"
	}
	tv := threadView{
		ID:        newID("thr"),
		BotID:     botID,
		ChannelID: in.ChannelID,
		Title:     truncateUTF8Prefix(title, 120),
		Status:    "open",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_threads(workspace_id,id,bot_id,channel_id,title,status) VALUES($1,$2,$3,$4,$5,'open')`,
		who.workspace, tv.ID, tv.BotID, tv.ChannelID, tv.Title)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, tv.ChannelID, map[string]any{"thread_created": tv.ID})
	writeJSON(w, http.StatusOK, tv)
}

func (a *application) archiveThreadHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `UPDATE bot_threads SET status='archived',updated_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"thread_archived": id})
	writeJSON(w, http.StatusOK, map[string]bool{"archived": true})
}

func (a *application) compactBotContextHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		ChannelID string `json:"channel_id"`
		ThreadID  string `json:"thread_id"`
	}
	_ = readBody(w, r, &in)
	if in.ChannelID == "" {
		in.ChannelID = botID
	}
	threadID := normalizeThreadID(in.ThreadID)
	bots, err := a.bots(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	var bot Bot
	for _, b := range bots {
		if b.ID == botID {
			bot = b
			break
		}
	}
	if bot.ID == "" {
		apiError(w, errInvalid)
		return
	}
	var nativeID, provID, acctID string
	_ = a.db.pool.QueryRow(r.Context(), `SELECT native_session_id,provider_id,account_id FROM bot_provider_sessions WHERE workspace_id=$1 AND bot_id=$2 AND channel_id=$3 AND thread_id=$4`,
		who.workspace, bot.ID, in.ChannelID, threadID).Scan(&nativeID, &provID, &acctID)
	if provID == "" {
		provID = bot.ProviderID
	}
	if acctID == "" {
		acctID = bot.ProviderAccountID
	}
	sessionKey := runtimeSessionKey(who.workspace, bot.ID, in.ChannelID, threadID)
	wd := bot.WorkspaceDir
	if wd == "" {
		wd = filepath.Join(a.cfg.dataDir, "workspaces", who.workspace, bot.ID)
	}
	_ = os.MkdirAll(wd, 0755)
	newNativeID := nativeID
	if a.providers != nil && provID != "" && provID != providers.ProviderCiattoAI {
		acct, _ := a.findAccountConfig(r.Context(), who.workspace, provID, acctID)
		if resID, cErr := a.providers.Compact(r.Context(), acct, sessionKey, nativeID, wd); cErr == nil {
			newNativeID = resID
		}
	}
	_, _ = a.db.pool.Exec(r.Context(), `
UPDATE bot_provider_sessions
SET native_session_id=$5, context_used_tokens=0, last_compacted_at=now(), updated_at=now()
WHERE workspace_id=$1 AND bot_id=$2 AND channel_id=$3 AND thread_id=$4`,
		who.workspace, bot.ID, in.ChannelID, threadID, newNativeID)
	msg := Message{
		ID: newID("msg"), Channel: in.ChannelID, ThreadID: threadID, SenderID: bot.ID, Name: bot.Name, Role: "system",
		Content: "Contexto compactado com preservação do histórico recente.", Status: "complete", At: time.Now().UTC(),
	}
	_ = a.persistStandaloneMessage(r.Context(), who.workspace, &msg)
	writeJSON(w, http.StatusOK, map[string]any{"compacted": true, "native_session_id": newNativeID})
}

func (a *application) resetBotContextHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		ChannelID string `json:"channel_id"`
		ThreadID  string `json:"thread_id"`
	}
	_ = readBody(w, r, &in)
	if in.ChannelID == "" {
		in.ChannelID = botID
	}
	threadID := normalizeThreadID(in.ThreadID)
	sessionKey := runtimeSessionKey(who.workspace, botID, in.ChannelID, threadID)
	if a.providers != nil {
		_ = a.providers.Interrupt(r.Context(), sessionKey)
	}
	_, _ = a.db.pool.Exec(r.Context(), `
DELETE FROM bot_provider_sessions WHERE workspace_id=$1 AND bot_id=$2 AND channel_id=$3 AND thread_id=$4`,
		who.workspace, botID, in.ChannelID, threadID)
	msg := Message{
		ID: newID("msg"), Channel: in.ChannelID, ThreadID: threadID, SenderID: botID, Name: "Sistema", Role: "system",
		Content: "Nova sessão de contexto iniciada a partir deste ponto.", Status: "complete", At: time.Now().UTC(),
		Metadata: json.RawMessage(`{"context_reset":true}`),
	}
	_ = a.persistStandaloneMessage(r.Context(), who.workspace, &msg)
	writeJSON(w, http.StatusOK, map[string]bool{"reset": true})
}

func (a *application) generateBotProfileHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Prompt     string `json:"prompt"`
		ProviderID string `json:"provider_id"`
		AccountID  string `json:"account_id"`
		ModelID    string `json:"model_id"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Prompt) == "" {
		apiError(w, errInvalid)
		return
	}
	settings := a.loadWorkspaceSettings(r.Context(), who.workspace)
	provID := strings.TrimSpace(in.ProviderID)
	if provID == "" {
		provID = settings.DefaultProviderID
	}
	acctID := strings.TrimSpace(in.AccountID)
	if acctID == "" {
		acctID = "default"
	}
	modelID := strings.TrimSpace(in.ModelID)
	if modelID == "" {
		modelID = settings.DefaultModelID
	}

	profilePrompt := "Gere o perfil completo de um agente de IA persistente em JSON estrito (sem markdown) baseado na descrição abaixo.\n" +
		"Descrição do usuário: " + strings.TrimSpace(in.Prompt) + "\n" +
		"Responda apenas JSON válido no formato:\n" +
		`{"name":"Nome curto","nickname":"apelido_sem_espacos","role":"Função clara","capabilities":["..."],"responsibilities":["..."],"instructions":"Instruções detalhadas e práticas de trabalho","personality":["pragmatico","analitico"]}` +
		"\nPersonalidades permitidas (máximo 3): acolhedor, espertalhao, serio, formal, extrovertido, brincalhao, curioso, criativo, analitico, metodico, estrategico, pragmatico, calmo, reservado, empatico, protetor, otimista, determinado, explorador, diplomatico, questionador, detalhista, espontaneo, sonhador."

	var rawOut string
	if a.providers != nil && provID != "" && provID != providers.ProviderCiattoAI {
		acct, _ := a.findAccountConfig(r.Context(), who.workspace, provID, acctID)
		res, err := a.providers.RunTurnWithFailover(r.Context(), providers.TurnExecutionInput{
			Primary:  providers.ProviderTarget{ProviderID: provID, AccountID: acctID, ModelID: modelID},
			Accounts: []providers.AccountConfig{acct},
			Request: providers.TurnRequest{
				SessionKey:   "profile_gen_" + newID("pg"),
				WorkspaceID:  who.workspace,
				WorkDir:      os.TempDir(),
				Prompt:       profilePrompt,
				AutonomyMode: providers.AutonomyAutonomous,
			},
		}, nil)
		if err == nil {
			rawOut = res.Result.Text
		}
	}
	if rawOut == "" && a.cfg.aiClientSecret != "" {
		gen, err := a.generateDetailedV2(withAIWorkspace(r.Context(), who.workspace), profilePrompt, newID("pg"), "plan", modelRouteSetting("CIATTO_BOT_MODEL_ECONOMY", "openai/gpt-6-luna"), "", 900)
		if err == nil {
			rawOut = gen.Output
		}
	}

	draft := Bot{
		Name:              "Assistente",
		Nickname:          "assistente",
		Role:              "Especialista dedicado",
		Capabilities:      []string{"Análise", "Execução"},
		Responsibilities:  []string{"Cumprir objetivos com autonomia e clareza"},
		Instructions:      "Trabalhe de forma objetiva, verifique suas entregas e mantenha o usuário informado.",
		Personality:       []string{"pragmatico", "analitico"},
		Status:            "active",
		ProviderID:        provID,
		ProviderAccountID: acctID,
		ModelID:           modelID,
		AutonomyMode:      settings.AutonomyDefault,
	}
	if rawOut != "" {
		cleaned := trimModelJSONV2(rawOut)
		if start := strings.IndexByte(cleaned, '{'); start >= 0 {
			if end := strings.LastIndexByte(cleaned, '}'); end > start {
				cleaned = cleaned[start : end+1]
			}
		}
		var parsed Bot
		if json.Unmarshal([]byte(cleaned), &parsed) == nil && strings.TrimSpace(parsed.Name) != "" {
			draft.Name = parsed.Name
			if parsed.Nickname != "" {
				draft.Nickname = strings.ToLower(strings.ReplaceAll(parsed.Nickname, "-", "_"))
			}
			if parsed.Role != "" {
				draft.Role = parsed.Role
			}
			if len(parsed.Capabilities) > 0 {
				draft.Capabilities = parsed.Capabilities
			}
			if len(parsed.Responsibilities) > 0 {
				draft.Responsibilities = parsed.Responsibilities
			}
			if parsed.Instructions != "" {
				draft.Instructions = parsed.Instructions
			}
			if len(parsed.Personality) > 0 && validPersonality(parsed.Personality) {
				draft.Personality = parsed.Personality
			}
		}
	} else {
		// Deterministic heuristic draft from user prompt when no model is currently signed in yet.
		words := strings.Fields(strings.TrimSpace(in.Prompt))
		if len(words) > 0 {
			title := strings.Title(strings.ToLower(words[0]))
			if len(title) >= 3 && len(title) <= 24 {
				draft.Name = title
				draft.Nickname = strings.ToLower(regexpNonAlnum(title))
			}
		}
		draft.Instructions = "Objetivo configurado pelo usuário: " + strings.TrimSpace(in.Prompt)
	}
	if draft.ProviderID == "" {
		draft.ProviderID = providers.ProviderCiattoAI
	}
	writeJSON(w, http.StatusOK, draft)
}

func regexpNonAlnum(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	res := b.String()
	if len(res) < 2 || res[0] < 'a' || res[0] > 'z' {
		return "bot_" + res
	}
	if len(res) > 20 {
		return res[:20]
	}
	return res
}

func (a *application) emitWorkspaceWake(ctx context.Context, ws, channel string, payload any) {
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if err := emit(ctx, tx, ws, channel, "workspace", payload); err == nil {
		if tx.Commit(ctx) == nil {
			a.eventStreams.notify(ws)
		}
	}
}

func (a *application) persistStandaloneMessage(ctx context.Context, ws string, m *Message) error {
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := insertMessage(ctx, tx, ws, m); err != nil {
		return err
	}
	if err := emit(ctx, tx, ws, m.Channel, "message", m); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	a.eventStreams.notify(ws)
	return nil
}
