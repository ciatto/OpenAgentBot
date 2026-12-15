package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *application) groupSetLeaderHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		LeaderBotID      string         `json:"leader_bot_id"`
		DelegationPolicy map[string]any `json:"delegation_policy"`
		RemoteServerURL  string         `json:"remote_server_url"`
	}
	if err := readBody(w, r, &in); err != nil || id == "" {
		apiError(w, errInvalid)
		return
	}
	polJSON, _ := json.Marshal(in.DelegationPolicy)
	tag, err := a.db.pool.Exec(r.Context(), `
UPDATE bot_groups SET leader_bot_id=$3,delegation_policy=$4::jsonb,remote_server_url=$5 WHERE workspace_id=$1 AND id=$2`,
		who.workspace, id, strings.TrimSpace(in.LeaderBotID), string(polJSON), strings.TrimSpace(in.RemoteServerURL))
	if err != nil {
		apiError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "GROUP_NOT_FOUND", "Canal/Grupo não encontrado.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"group_id": id, "leader_bot_id": in.LeaderBotID, "delegation_policy": in.DelegationPolicy})
}

func (a *application) groupDelegateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	groupID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		FromBotID    string `json:"from_bot_id"`
		ToBotID      string `json:"to_bot_id"`
		Objective    string `json:"objective"`
		ReassignTask string `json:"reassign_task_id"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.ToBotID) == "" || strings.TrimSpace(in.Objective) == "" {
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
		if b.ID == in.ToBotID && b.Status == "active" {
			target = b
			break
		}
	}
	if target.ID == "" {
		writeError(w, http.StatusNotFound, "TARGET_BOT_NOT_FOUND", "Bot destino não encontrado.")
		return
	}
	if strings.TrimSpace(in.ReassignTask) != "" {
		_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_tasks SET status='cancelled',result_summary='Reatribuída pelo líder do canal' WHERE workspace_id=$1 AND id=$2`, who.workspace, strings.TrimSpace(in.ReassignTask))
	}
	ids, err := a.enqueueWithOptions(r.Context(), who, groupID, in.Objective, in.FromBotID, []Bot{target}, newID("gdel"), newID("groot"), 1, enqueueOptions{})
	if err != nil {
		apiError(w, err)
		return
	}
	m := Message{
		ID: newID("msg"), Channel: groupID, ThreadID: "main", SenderID: in.FromBotID, Name: "Delegação do Canal", Role: "system",
		Content: fmt.Sprintf("Tarefa delegada para @%s: %s", target.Nickname, in.Objective), Status: "complete", At: time.Now().UTC(),
	}
	_ = a.persistStandaloneMessage(r.Context(), who.workspace, &m)
	writeJSON(w, http.StatusOK, map[string]any{"delegated": true, "task_ids": ids, "to_bot_id": target.ID})
}

func (a *application) groupRestoreHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var rev int64
	var snapBytes []byte
	if err := a.db.pool.QueryRow(r.Context(), `
SELECT r.revision,r.snapshot FROM bot_groups g
JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group'
WHERE g.workspace_id=$1 AND g.id=$2`, who.workspace, id).Scan(&rev, &snapBytes); err != nil {
		writeError(w, http.StatusNotFound, "GROUP_NOT_FOUND", "Grupo não encontrado.")
		return
	}
	var snap map[string]any
	_ = json.Unmarshal(snapBytes, &snap)
	snap["archived"] = false
	nextSnap, _ := json.Marshal(snap)
	nextRev := rev + 1
	_, err := a.db.pool.Exec(r.Context(), `UPDATE bot_groups SET revision=$3 WHERE workspace_id=$1 AND id=$2`, who.workspace, id, nextRev)
	if err == nil {
		_, _ = a.db.pool.Exec(r.Context(), `INSERT INTO bot_revisions(workspace_id,resource_id,revision,kind,snapshot) VALUES($1,$2,$3,'group',$4)`,
			who.workspace, id, nextRev, string(nextSnap))
	}
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"group_restored": id})
	writeJSON(w, http.StatusOK, map[string]any{"restored": true, "id": id, "revision": nextRev})
}

func (a *application) agentTransfersListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,from_bot_id,to_bot_id,channel_id,file_name,file_path,size_bytes,sha256,note,status,created_at
FROM bot_agent_transfers WHERE workspace_id=$1 ORDER BY created_at DESC LIMIT 100`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, from, to, ch, fname, fpath, hash, note, st string
		var sz int64
		var at time.Time
		if rows.Scan(&id, &from, &to, &ch, &fname, &fpath, &sz, &hash, &note, &st, &at) == nil {
			out = append(out, map[string]any{
				"id": id, "from_bot_id": from, "to_bot_id": to, "channel_id": ch,
				"file_name": fname, "file_path": fpath, "size_bytes": sz, "sha256": hash,
				"note": note, "status": st, "created_at": at,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"transfers": out})
}

func (a *application) agentTransferCreateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		FromBotID string `json:"from_bot_id"`
		ToBotID   string `json:"to_bot_id"`
		ChannelID string `json:"channel_id"`
		FileName  string `json:"file_name"`
		Content   string `json:"content"`
		Note      string `json:"note"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.ToBotID) == "" || strings.TrimSpace(in.FileName) == "" {
		apiError(w, errInvalid)
		return
	}
	cleanName := filepath.Base(strings.TrimSpace(in.FileName))
	if cleanName == "." || cleanName == "" || cleanName == ".." {
		apiError(w, errInvalid)
		return
	}
	inboxDir := filepath.Join(a.cfg.dataDir, "workspaces", who.workspace, strings.TrimSpace(in.ToBotID), "inbox")
	if err := os.MkdirAll(inboxDir, 0755); err != nil {
		apiError(w, err)
		return
	}
	destPath := filepath.Join(inboxDir, cleanName)
	data := []byte(in.Content)
	if err := os.WriteFile(destPath, data, 0644); err != nil {
		apiError(w, err)
		return
	}
	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])
	id := newID("trf")
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_agent_transfers(workspace_id,id,from_bot_id,to_bot_id,channel_id,file_name,file_path,size_bytes,sha256,note,status)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'delivered')`,
		who.workspace, id, strings.TrimSpace(in.FromBotID), strings.TrimSpace(in.ToBotID), strings.TrimSpace(in.ChannelID),
		cleanName, "inbox/"+cleanName, int64(len(data)), hashHex, strings.TrimSpace(in.Note))
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         id,
		"file_name":  cleanName,
		"file_path":  "inbox/" + cleanName,
		"size_bytes": len(data),
		"sha256":     hashHex,
		"status":     "delivered",
	})
}

func (a *application) crossServerAgentsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	hostID := strings.TrimSpace(r.PathValue("id"))
	var baseURL string
	var sealedTok []byte
	if err := a.db.pool.QueryRow(r.Context(), `SELECT base_url,auth_token_encrypted FROM bot_host_servers WHERE workspace_id=$1 AND id=$2`, who.workspace, hostID).
		Scan(&baseURL, &sealedTok); err != nil {
		writeError(w, http.StatusNotFound, "HOST_NOT_FOUND", "Servidor remoto não encontrado.")
		return
	}
	tok, _ := a.db.open(sealedTok, who.workspace+":host:"+hostID)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimRight(baseURL, "/")+"/v1/agents", nil)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "HOST_UNREACHABLE", err.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func (a *application) crossServerAgentChatHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	hostID := strings.TrimSpace(r.PathValue("id"))
	botID := strings.TrimSpace(r.PathValue("botId"))
	var baseURL string
	var sealedTok []byte
	if err := a.db.pool.QueryRow(r.Context(), `SELECT base_url,auth_token_encrypted FROM bot_host_servers WHERE workspace_id=$1 AND id=$2`, who.workspace, hostID).
		Scan(&baseURL, &sealedTok); err != nil {
		writeError(w, http.StatusNotFound, "HOST_NOT_FOUND", "Servidor remoto não encontrado.")
		return
	}
	tok, _ := a.db.open(sealedTok, who.workspace+":host:"+hostID)
	rawBody, _ := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/agents/"+botID+"/chat", strings.NewReader(string(rawBody)))
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 25 * time.Second}).Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "HOST_UNREACHABLE", err.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}
