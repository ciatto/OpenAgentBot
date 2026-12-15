package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

func (a *application) messageForkHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	msgID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Title string `json:"title"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in)
	}

	var channelID, parentThreadID string
	var forkSeq int64
	err := a.db.pool.QueryRow(r.Context(), `
SELECT channel_id,thread_id,seq FROM bot_messages
WHERE workspace_id=$1 AND id=$2`, who.workspace, msgID).Scan(&channelID, &parentThreadID, &forkSeq)
	if err != nil {
		writeError(w, http.StatusNotFound, "MESSAGE_NOT_FOUND", "Mensagem origem não encontrada.")
		return
	}

	branchTitle := strings.TrimSpace(in.Title)
	if branchTitle == "" {
		branchTitle = "Branch #" + msgID
	}
	newThreadID := newID("thr")
	branchID := newID("brn")

	tx, err := a.db.pool.Begin(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	defer tx.Rollback(r.Context())

	if _, err = tx.Exec(r.Context(), `
INSERT INTO bot_threads(workspace_id,id,bot_id,channel_id,title,status)
VALUES($1,$2,$3,$4,$5,'open')`,
		who.workspace, newThreadID, channelID, channelID, truncateUTF8Prefix(branchTitle, 120)); err != nil {
		apiError(w, err)
		return
	}

	rows, err := tx.Query(r.Context(), `
SELECT sender_id,sender_name,role,content,thinking,tool_calls,attachments,reactions,reply_to_id,quiet,metadata,status,task_id,created_at
FROM bot_messages
WHERE workspace_id=$1 AND channel_id=$2 AND thread_id=$3 AND seq<=$4
ORDER BY seq ASC LIMIT 100`, who.workspace, channelID, parentThreadID, forkSeq)
	if err != nil {
		apiError(w, err)
		return
	}
	var copied []Message
	for rows.Next() {
		var m Message
		m.ID = newID("msg")
		m.Channel = channelID
		m.ThreadID = newThreadID
		if rows.Scan(&m.SenderID, &m.Name, &m.Role, &m.Content, &m.Thinking, &m.ToolCalls, &m.Attachments, &m.Reactions, &m.ReplyToID, &m.Quiet, &m.Metadata, &m.Status, &m.TaskID, &m.At) == nil {
			copied = append(copied, m)
		}
	}
	rows.Close()

	for i := range copied {
		if err = insertMessage(r.Context(), tx, who.workspace, &copied[i]); err != nil {
			apiError(w, err)
			return
		}
	}

	if _, err = tx.Exec(r.Context(), `
INSERT INTO bot_message_branches(workspace_id,id,channel_id,parent_thread_id,branch_thread_id,fork_message_id,title)
VALUES($1,$2,$3,$4,$5,$6,$7)`,
		who.workspace, branchID, channelID, parentThreadID, newThreadID, msgID, branchTitle); err != nil {
		apiError(w, err)
		return
	}

	if err = tx.Commit(r.Context()); err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, channelID, map[string]any{"branch_created": branchID, "thread_id": newThreadID})
	writeJSON(w, http.StatusOK, map[string]any{
		"branch": map[string]any{
			"id":               branchID,
			"channel_id":       channelID,
			"parent_thread_id": parentThreadID,
			"branch_thread_id": newThreadID,
			"fork_message_id":  msgID,
			"title":            branchTitle,
			"copied_messages":  len(copied),
		},
		"thread": threadView{
			ID:        newThreadID,
			BotID:     channelID,
			ChannelID: channelID,
			Title:     branchTitle,
			Status:    "open",
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		},
	})
}

func (a *application) channelBranchesListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	chID := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,channel_id,parent_thread_id,branch_thread_id,fork_message_id,title,created_at
FROM bot_message_branches WHERE workspace_id=$1 AND channel_id=$2 ORDER BY created_at DESC LIMIT 50`,
		who.workspace, chID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, ch, pThr, bThr, fMsg, title string
		var created time.Time
		if rows.Scan(&id, &ch, &pThr, &bThr, &fMsg, &title, &created) == nil {
			out = append(out, map[string]any{
				"id":               id,
				"channel_id":       ch,
				"parent_thread_id": pThr,
				"branch_thread_id": bThr,
				"fork_message_id":  fMsg,
				"title":            title,
				"created_at":       created,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"branches": out})
}

func (a *application) restoreThreadHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var tv threadView
	err := a.db.pool.QueryRow(r.Context(), `
UPDATE bot_threads SET status='open',updated_at=now()
WHERE workspace_id=$1 AND id=$2
RETURNING id,bot_id,channel_id,title,status,created_at,updated_at`, who.workspace, id).
		Scan(&tv.ID, &tv.BotID, &tv.ChannelID, &tv.Title, &tv.Status, &tv.CreatedAt, &tv.UpdatedAt)
	if err != nil {
		writeError(w, http.StatusNotFound, "THREAD_NOT_FOUND", "Thread não encontrada.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": true, "thread": tv})
}

func (a *application) sideAskHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		BotID          string `json:"bot_id"`
		ChannelID      string `json:"channel_id"`
		ThreadID       string `json:"thread_id"`
		Question       string `json:"question"`
		ContextExcerpt string `json:"context_excerpt"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Question) == "" || len(in.Question) > 1200 || len(in.ContextExcerpt) > 3000 {
		apiError(w, errInvalid)
		return
	}
	var targetBot Bot
	if bots, err := a.bots(r.Context(), who.workspace); err == nil {
		for _, b := range bots {
			if b.ID == strings.TrimSpace(in.BotID) || (in.BotID == "" && b.Status == "active") {
				targetBot = b
				break
			}
		}
	}
	locale := a.loadWorkspaceSettings(r.Context(), who.workspace).Locale
	prompt := strings.TrimSpace(in.Question)
	if strings.TrimSpace(in.ContextExcerpt) != "" {
		prompt = "Contexto:\n" + strings.TrimSpace(in.ContextExcerpt) + "\n\nPergunta rápida (Side-Ask): " + prompt
	}
	answer, quickErr := a.runQuickVoiceOrSideReply(r.Context(), who, targetBot, prompt, locale)
	if quickErr != nil {
		writeError(w, http.StatusServiceUnavailable, "SIDEASK_UNAVAILABLE", "A pergunta paralela não foi executada: provedor indisponível.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ephemeral": true,
		"bot_id":    targetBot.ID,
		"model":     quickReplyModelAlias(targetBot),
		"answer":    answer,
	})
}

// Shared Tables CRUD & CSV/JSON Export

type sharedTableColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"` // text | number | boolean | status | date
}

func (a *application) sharedTablesListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,name,description,schema_json,rows_json,owner_bot_id,shared_with,revision,created_at,updated_at
FROM bot_shared_tables WHERE workspace_id=$1 ORDER BY updated_at DESC LIMIT 100`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, desc, ownerBot string
		var schemaJSON, rowsJSON, sharedWith json.RawMessage
		var rev int
		var created, updated time.Time
		if rows.Scan(&id, &name, &desc, &schemaJSON, &rowsJSON, &ownerBot, &sharedWith, &rev, &created, &updated) == nil {
			out = append(out, map[string]any{
				"id":           id,
				"name":         name,
				"description":  desc,
				"schema_json":  schemaJSON,
				"rows_json":    rowsJSON,
				"owner_bot_id": ownerBot,
				"shared_with":  sharedWith,
				"revision":     rev,
				"created_at":   created,
				"updated_at":   updated,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tables": out})
}

func (a *application) sharedTableSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID          string              `json:"id"`
		Name        string              `json:"name"`
		Description string              `json:"description"`
		Schema      []sharedTableColumn `json:"schema_json"`
		OwnerBotID  string              `json:"owner_bot_id"`
		SharedWith  []string            `json:"shared_with"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("tbl")
	}
	if len(in.Schema) == 0 {
		in.Schema = []sharedTableColumn{
			{Key: "item", Label: "Item", Type: "text"},
			{Key: "status", Label: "Status", Type: "status"},
		}
	}
	schemaBytes, _ := json.Marshal(in.Schema)
	sharedBytes, _ := json.Marshal(in.SharedWith)
	if len(sharedBytes) == 0 || string(sharedBytes) == "null" {
		sharedBytes = []byte(`[]`)
	}
	var rev int
	err := a.db.pool.QueryRow(r.Context(), `
INSERT INTO bot_shared_tables(workspace_id,id,name,description,schema_json,rows_json,owner_bot_id,shared_with,revision)
VALUES($1,$2,$3,$4,$5,'[]'::jsonb,$6,$7,1)
ON CONFLICT(workspace_id,id) DO UPDATE SET
  name=EXCLUDED.name,
  description=EXCLUDED.description,
  schema_json=EXCLUDED.schema_json,
  owner_bot_id=EXCLUDED.owner_bot_id,
  shared_with=EXCLUDED.shared_with,
  revision=bot_shared_tables.revision+1,
  updated_at=now()
RETURNING revision`,
		who.workspace, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.Description), schemaBytes, strings.TrimSpace(in.OwnerBotID), sharedBytes).Scan(&rev)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":          id,
		"name":        strings.TrimSpace(in.Name),
		"description": strings.TrimSpace(in.Description),
		"schema_json": in.Schema,
		"revision":    rev,
	})
}

func (a *application) sharedTableGetHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var name, desc, ownerBot string
	var schemaJSON, rowsJSON, sharedWith json.RawMessage
	var rev int
	var created, updated time.Time
	err := a.db.pool.QueryRow(r.Context(), `
SELECT name,description,schema_json,rows_json,owner_bot_id,shared_with,revision,created_at,updated_at
FROM bot_shared_tables WHERE workspace_id=$1 AND id=$2`, who.workspace, id).
		Scan(&name, &desc, &schemaJSON, &rowsJSON, &ownerBot, &sharedWith, &rev, &created, &updated)
	if err != nil {
		writeError(w, http.StatusNotFound, "TABLE_NOT_FOUND", "Tabela compartilhada não encontrada.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":           id,
		"name":         name,
		"description":  desc,
		"schema_json":  schemaJSON,
		"rows_json":    rowsJSON,
		"owner_bot_id": ownerBot,
		"shared_with":  sharedWith,
		"revision":     rev,
		"created_at":   created,
		"updated_at":   updated,
	})
}

func (a *application) sharedTableDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_shared_tables WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) upsertSharedTableRow(ctx context.Context, who actor, tableID, rowID string, values map[string]any) (string, []map[string]any, int, error) {
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return "", nil, 0, err
	}
	defer tx.Rollback(ctx)

	var rowsRaw []byte
	var rev int
	err = tx.QueryRow(ctx, `
SELECT rows_json,revision FROM bot_shared_tables
WHERE workspace_id=$1 AND id=$2 FOR UPDATE`, who.workspace, tableID).Scan(&rowsRaw, &rev)
	if err != nil {
		return "", nil, 0, err
	}
	var current []map[string]any
	_ = json.Unmarshal(rowsRaw, &current)

	if strings.TrimSpace(rowID) == "" {
		if existing, ok := values["id"].(string); ok && strings.TrimSpace(existing) != "" {
			rowID = strings.TrimSpace(existing)
		} else {
			rowID = newID("row")
		}
	}
	values["id"] = rowID

	replaced := false
	for i := range current {
		if fmt.Sprint(current[i]["id"]) == rowID {
			current[i] = values
			replaced = true
			break
		}
	}
	if !replaced {
		current = append(current, values)
	}
	nextBytes, _ := json.Marshal(current)
	var nextRev int
	err = tx.QueryRow(ctx, `
UPDATE bot_shared_tables SET rows_json=$3,revision=revision+1,updated_at=now()
WHERE workspace_id=$1 AND id=$2 RETURNING revision`, who.workspace, tableID, nextBytes).Scan(&nextRev)
	if err != nil {
		return "", nil, 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", nil, 0, err
	}
	return rowID, current, nextRev, nil
}

func (a *application) sharedTableRowUpsertHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	tableID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		RowID  string         `json:"row_id"`
		Values map[string]any `json:"values"`
	}
	if err := readBody(w, r, &in); err != nil || in.Values == nil {
		apiError(w, errInvalid)
		return
	}
	rowID, rows, rev, err := a.upsertSharedTableRow(r.Context(), who, tableID, in.RowID, in.Values)
	if err != nil {
		writeError(w, http.StatusNotFound, "TABLE_ROW_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"row_id": rowID, "revision": rev, "rows": rows})
}

func (a *application) sharedTableRowDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	tableID := strings.TrimSpace(r.PathValue("id"))
	rowID := strings.TrimSpace(r.PathValue("rowId"))
	tx, err := a.db.pool.Begin(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	defer tx.Rollback(r.Context())

	var rowsRaw []byte
	err = tx.QueryRow(r.Context(), `SELECT rows_json FROM bot_shared_tables WHERE workspace_id=$1 AND id=$2 FOR UPDATE`,
		who.workspace, tableID).Scan(&rowsRaw)
	if err != nil {
		writeError(w, http.StatusNotFound, "TABLE_NOT_FOUND", "Tabela não encontrada.")
		return
	}
	var current []map[string]any
	_ = json.Unmarshal(rowsRaw, &current)
	filtered := make([]map[string]any, 0, len(current))
	for _, row := range current {
		if fmt.Sprint(row["id"]) != rowID {
			filtered = append(filtered, row)
		}
	}
	nextBytes, _ := json.Marshal(filtered)
	_, err = tx.Exec(r.Context(), `UPDATE bot_shared_tables SET rows_json=$3,revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2`,
		who.workspace, tableID, nextBytes)
	if err != nil {
		apiError(w, err)
		return
	}
	_ = tx.Commit(r.Context())
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) sharedTableExportHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	var name string
	var schemaRaw, rowsRaw []byte
	err := a.db.pool.QueryRow(r.Context(), `
SELECT name,schema_json,rows_json FROM bot_shared_tables WHERE workspace_id=$1 AND id=$2`,
		who.workspace, id).Scan(&name, &schemaRaw, &rowsRaw)
	if err != nil {
		writeError(w, http.StatusNotFound, "TABLE_NOT_FOUND", "Tabela não encontrada.")
		return
	}
	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.json"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rowsRaw)
		return
	}

	var cols []sharedTableColumn
	var rows []map[string]any
	_ = json.Unmarshal(schemaRaw, &cols)
	_ = json.Unmarshal(rowsRaw, &rows)
	headers := make([]string, 0, len(cols)+1)
	headers = append(headers, "id")
	seen := map[string]bool{"id": true}
	for _, c := range cols {
		if c.Key != "" && !seen[c.Key] {
			headers = append(headers, c.Key)
			seen[c.Key] = true
		}
	}
	extra := []string{}
	for _, row := range rows {
		for k := range row {
			if !seen[k] {
				extra = append(extra, k)
				seen[k] = true
			}
		}
	}
	sort.Strings(extra)
	headers = append(headers, extra...)

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write(headers)
	for _, row := range rows {
		rec := make([]string, len(headers))
		for i, h := range headers {
			if v, ok := row[h]; ok && v != nil {
				rec[i] = fmt.Sprint(v)
			}
		}
		_ = cw.Write(rec)
	}
	cw.Flush()
	_ = name
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
