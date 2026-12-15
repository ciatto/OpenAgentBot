package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type apiTokenView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

func (a *application) listAPITokensHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,name,scopes,last_used_at,revoked_at,created_at
FROM bot_api_tokens WHERE workspace_id=$1 AND revoked_at IS NULL
ORDER BY created_at DESC LIMIT 100`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []apiTokenView{}
	for rows.Next() {
		var tv apiTokenView
		var scopesRaw []byte
		if rows.Scan(&tv.ID, &tv.Name, &scopesRaw, &tv.LastUsedAt, &tv.RevokedAt, &tv.CreatedAt) == nil {
			_ = json.Unmarshal(scopesRaw, &tv.Scopes)
			out = append(out, tv)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (a *application) createAPITokenHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" || len(in.Name) > 80 {
		apiError(w, errInvalid)
		return
	}
	if len(in.Scopes) == 0 {
		in.Scopes = []string{"read", "write"}
	}
	if !validLocalAPIScopes(in.Scopes) {
		writeError(w, http.StatusBadRequest, "INVALID_API_TOKEN_SCOPES", "Use apenas os escopos read e write sem duplicatas.")
		return
	}
	id := newID("tok")
	rawRand, err := randomID(28)
	if err != nil {
		apiError(w, err)
		return
	}
	rawToken := "cbt_" + rawRand
	scopesJSON, _ := json.Marshal(in.Scopes)
	_, err = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_api_tokens(workspace_id,id,name,token_hash,scopes)
VALUES($1,$2,$3,$4,$5)`, who.workspace, id, strings.TrimSpace(in.Name), hashRunnerToken(rawToken), scopesJSON)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":     id,
		"name":   strings.TrimSpace(in.Name),
		"scopes": in.Scopes,
		"token":  rawToken,
	})
}

func (a *application) deleteAPITokenHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `UPDATE bot_api_tokens SET revoked_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (a *application) authenticateLocalAPIToken(ctx context.Context, rawToken string) (actor, []string, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return actor{}, nil, errors.New("token missing")
	}
	var ws, id string
	var scopesRaw []byte
	err := a.db.pool.QueryRow(ctx, `
SELECT workspace_id,id,scopes FROM bot_api_tokens
WHERE token_hash=$1 AND revoked_at IS NULL`, hashRunnerToken(rawToken)).Scan(&ws, &id, &scopesRaw)
	if err != nil {
		return actor{}, nil, err
	}
	_, _ = a.db.pool.Exec(ctx, `UPDATE bot_api_tokens SET last_used_at=now() WHERE workspace_id=$1 AND id=$2`, ws, id)
	var scopes []string
	_ = json.Unmarshal(scopesRaw, &scopes)

	sessID := ""
	if a.sessions != nil && a.cfg.isLocalOrHybrid() {
		tok := localOperatorToken(a.cfg.encryptionKey, ws)
		if created, _, sErr := createSession(ctx, a.sessions, tok, true); sErr == nil {
			sessID = created
		}
	}
	return actor{workspace: ws, subject: localOperatorSubject, session: sessID, role: "owner"}, scopes, nil
}

// A scoped cbt_ token never inherits the human session's full privileges.
// Unknown or missing scopes fail closed even for legacy persisted tokens.
func validLocalAPIScopes(scopes []string) bool {
	if len(scopes) == 0 || len(scopes) > 2 {
		return false
	}
	seen := map[string]bool{}
	for _, scope := range scopes {
		if (scope != "read" && scope != "write") || seen[scope] {
			return false
		}
		seen[scope] = true
	}
	return true
}
func localAPIScopeAllowed(scopes []string, required string) bool {
	if !validLocalAPIScopes(scopes) {
		return false
	}
	for _, scope := range scopes {
		if scope == required {
			return true
		}
	}
	return false
}

func (a *application) protectLocalAPI(fn func(http.ResponseWriter, *http.Request, actor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(hdr) <= 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
			writeError(w, http.StatusUnauthorized, "TOKEN_REQUIRED", "Envie Authorization: Bearer cbt_...")
			return
		}
		who, scopes, err := a.authenticateLocalAPIToken(r.Context(), hdr[7:])
		if err != nil {
			writeError(w, http.StatusUnauthorized, "INVALID_TOKEN", "API token inválido ou revogado.")
			return
		}
		required := "read"
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			required = "write"
		}
		if !localAPIScopeAllowed(scopes, required) {
			writeError(w, http.StatusForbidden, "API_SCOPE_REQUIRED", "O token não possui permissão "+required+" para esta operação.")
			return
		}
		fn(w, r, who)
	}
}

func (a *application) v1AgentsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	bots, err := a.bots(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": bots})
}

// Read-only tenant-owned groups for declarative CLI drift previews.
// No mutate endpoint is exposed until an approved, CAS-safe apply exists.
func (a *application) v1GroupsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	groups, err := a.groups(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (a *application) v1AgentChatHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Message  string `json:"message"`
		ThreadID string `json:"thread_id"`
		Wait     bool   `json:"wait"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Message) == "" {
		apiError(w, errInvalid)
		return
	}
	bots, err := a.bots(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	var target Bot
	for _, b := range bots {
		if (b.ID == botID || strings.EqualFold(b.Nickname, botID)) && b.Status == "active" {
			target = b
			break
		}
	}
	if target.ID == "" {
		writeError(w, http.StatusNotFound, "AGENT_NOT_FOUND", "Agente não encontrado.")
		return
	}
	threadID := normalizeThreadID(in.ThreadID)
	ids, err := a.enqueueWithOptions(r.Context(), who, target.ID, strings.TrimSpace(in.Message), "", []Bot{target}, newID("v1req"), "", 0, enqueueOptions{
		UserMessage: true,
		ThreadID:    threadID,
	})
	if err != nil {
		apiError(w, err)
		return
	}
	if !in.Wait || len(ids) == 0 {
		writeJSON(w, http.StatusAccepted, map[string]any{"task_ids": ids, "agent_id": target.ID, "status": "queued"})
		return
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		var status, summary string
		_ = a.db.pool.QueryRow(r.Context(), `SELECT status,result_summary FROM bot_tasks WHERE workspace_id=$1 AND id=$2`, who.workspace, ids[0]).Scan(&status, &summary)
		if status == "succeeded" || status == "failed" || status == "cancelled" {
			var reply string
			_ = a.db.pool.QueryRow(r.Context(), `SELECT content FROM bot_messages WHERE workspace_id=$1 AND task_id=$2 AND role='bot' ORDER BY seq DESC LIMIT 1`, who.workspace, ids[0]).Scan(&reply)
			writeJSON(w, http.StatusOK, map[string]any{"task_id": ids[0], "status": status, "reply": reply, "summary": summary})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": ids[0], "status": "running"})
}

func (a *application) v1WorkflowsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	a.workflowsListHTTP(w, r, who)
}

func (a *application) v1WorkflowTriggerHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	var payload map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&payload)
	}
	run, err := a.executeWorkflowByID(r.Context(), who.workspace, wfID, "api_v1", payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, "WORKFLOW_RUN_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *application) v1MemorySearchHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,bot_id,kind,title,content,status FROM bot_memory_items
WHERE workspace_id=$1 AND status='open' AND ($2='' OR bot_id=$2)
  AND ($3='' OR title ILIKE '%'||$3||'%' OR content ILIKE '%'||$3||'%')
ORDER BY updated_at DESC LIMIT 30`, who.workspace, botID, q)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	items := []MemoryItem{}
	for rows.Next() {
		var m MemoryItem
		if rows.Scan(&m.ID, &m.BotID, &m.Kind, &m.Title, &m.Content, &m.Status) == nil {
			items = append(items, m)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}

func (a *application) v1MemoryCreateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in MemoryItem
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Content) == "" {
		apiError(w, errInvalid)
		return
	}
	if in.Kind == "" {
		in.Kind = "note"
	}
	if !validMemoryKind(in.Kind) {
		apiError(w, errInvalid)
		return
	}
	saved, err := a.saveMemoryItem(r.Context(), who, MemoryItem{
		BotID:   strings.TrimSpace(in.BotID),
		Kind:    in.Kind,
		Title:   strings.TrimSpace(in.Title),
		Content: strings.TrimSpace(in.Content),
		Status:  "open",
	}, task{})
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

// v3 Stage 3 Expanded /v1 Local Scripts API: approvals, questions, deliveries & workflow resume

func (a *application) v1ApprovalsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	items := []map[string]any{}
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,task_id,bot_id,action,plugin_id,tool,status,created_at
FROM bot_approvals WHERE workspace_id=$1 AND status='pending' ORDER BY created_at DESC LIMIT 50`, who.workspace)
	if err == nil {
		for rows.Next() {
			var id, tid, bid, act, pid, tool, st string
			var at time.Time
			if rows.Scan(&id, &tid, &bid, &act, &pid, &tool, &st, &at) == nil {
				items = append(items, map[string]any{
					"id": id, "kind": "bot_approval", "task_id": tid, "bot_id": bid,
					"action": act, "plugin_id": pid, "tool": tool, "status": st, "created_at": at,
				})
			}
		}
		rows.Close()
	}
	wfRows, err := a.db.pool.Query(r.Context(), `
SELECT id,workflow_id,pending_node_id,status,started_at
FROM bot_workflow_runs WHERE workspace_id=$1 AND status='awaiting_approval' ORDER BY started_at DESC LIMIT 50`, who.workspace)
	if err == nil {
		for wfRows.Next() {
			var id, wfid, pnode, st string
			var at time.Time
			if wfRows.Scan(&id, &wfid, &pnode, &st, &at) == nil {
				item := map[string]any{
					"id": id, "kind": "workflow_approval", "workflow_id": wfid,
					"pending_node_id": pnode, "status": st, "created_at": at,
				}
				if who.role == "owner" {
					if review, err := a.workflowGithubWriteReview(r.Context(), who.workspace, wfid, id, pnode); err == nil && review != nil {
						item["github_write_review"] = review
					}
				}
				items = append(items, item)
			}
		}
		wfRows.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": items})
}

func (a *application) v1ApprovalRespondHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Action      string `json:"action"`
		RequestHash string `json:"request_hash"`
	}
	if err := readBody(w, r, &in); err != nil || (in.Action != "approve" && in.Action != "deny") {
		apiError(w, errInvalid)
		return
	}
	if strings.HasPrefix(id, "wfrun_") {
		var wfID, pendingNode string
		if err := a.db.pool.QueryRow(r.Context(), `
SELECT workflow_id,pending_node_id FROM bot_workflow_runs WHERE workspace_id=$1 AND id=$2`, who.workspace, id).
			Scan(&wfID, &pendingNode); err != nil {
			writeError(w, http.StatusNotFound, "APPROVAL_NOT_FOUND", "Aprovação não encontrada.")
			return
		}
		if in.Action == "deny" {
			_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_workflow_runs SET status='failed',error_message='Negado via API /v1',completed_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "failed"})
			return
		}
		if err := a.approveWorkflowGithubWrite(r.Context(), who, wfID, id, pendingNode, in.RequestHash); err != nil {
			writeError(w, http.StatusForbidden, "WORKFLOW_GITHUB_WRITE_NOT_APPROVED", err.Error())
			return
		}
		run, err := a.resumeWorkflowRunInternal(r.Context(), who.workspace, wfID, id, "api_v1_approval", pendingNode)
		if err != nil {
			apiError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, run)
		return
	}
	next := "approved"
	if in.Action == "deny" {
		next = "denied"
	}
	tag, err := a.db.pool.Exec(r.Context(), `
UPDATE bot_approvals SET status=$3,resolved_at=now() WHERE workspace_id=$1 AND id=$2 AND status='pending'`, who.workspace, id, next)
	if err != nil || tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "APPROVAL_NOT_FOUND", "Aprovação não encontrada ou já resolvida.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": next})
}

func (a *application) v1QuestionsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,channel_id,thread_id,sender_id,content,created_at
FROM bot_messages WHERE workspace_id=$1 AND role='bot' AND deleted_at IS NULL AND (content LIKE '%?%' OR tool_calls::text LIKE '%ask_user%')
ORDER BY seq DESC LIMIT 30`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	qs := []map[string]any{}
	for rows.Next() {
		var id, ch, th, sid, content string
		var at time.Time
		if rows.Scan(&id, &ch, &th, &sid, &content, &at) == nil {
			qs = append(qs, map[string]any{"id": id, "channel_id": ch, "thread_id": th, "bot_id": sid, "question": content, "created_at": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"questions": qs})
}

func (a *application) v1QuestionAnswerHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Answer string `json:"answer"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Answer) == "" {
		apiError(w, errInvalid)
		return
	}
	var ch, th, sid string
	if err := a.db.pool.QueryRow(r.Context(), `
SELECT channel_id,thread_id,sender_id FROM bot_messages WHERE workspace_id=$1 AND id=$2`, who.workspace, id).
		Scan(&ch, &th, &sid); err != nil {
		writeError(w, http.StatusNotFound, "QUESTION_NOT_FOUND", "Pergunta não encontrada.")
		return
	}
	bots, _ := a.bots(r.Context(), who.workspace)
	var target Bot
	for _, b := range bots {
		if b.ID == ch || b.ID == sid {
			target = b
			break
		}
	}
	if target.ID == "" {
		writeError(w, http.StatusNotFound, "BOT_NOT_FOUND", "Bot não encontrado.")
		return
	}
	ids, err := a.enqueueWithOptions(r.Context(), who, ch, in.Answer, "", []Bot{target}, newID("v1ans"), "", 0, enqueueOptions{
		UserMessage: true,
		ThreadID:    normalizeThreadID(th),
	})
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"answered": true, "task_ids": ids})
}

func (a *application) v1DeliveriesListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,bot_id,kind,title,content,created_at
FROM bot_memory_items WHERE workspace_id=$1 AND kind IN ('delivery','project') ORDER BY updated_at DESC LIMIT 50`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, bid, kind, title, content string
		var at time.Time
		if rows.Scan(&id, &bid, &kind, &title, &content, &at) == nil {
			out = append(out, map[string]any{"id": id, "bot_id": bid, "kind": kind, "title": title, "content": content, "created_at": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": out})
}

func (a *application) v1WorkflowRunResumeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	runID := strings.TrimSpace(r.PathValue("runId"))
	run, err := a.resumeWorkflowRunInternal(r.Context(), who.workspace, wfID, runID, "api_v1_resume", "")
	if err != nil {
		writeError(w, http.StatusBadRequest, "RESUME_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}
