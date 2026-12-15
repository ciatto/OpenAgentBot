package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/browser"
	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

type workflowView struct {
	ID             string               `json:"id"`
	Name           string               `json:"name"`
	Description    string               `json:"description"`
	BotID          string               `json:"bot_id"`
	FolderID       string               `json:"folder_id,omitempty"`
	Enabled        bool                 `json:"enabled"`
	TriggerKind    string               `json:"trigger_kind"`
	TriggerConfig  json.RawMessage      `json:"trigger_config"`
	QuietRules     workflows.QuietRules `json:"quiet_rules,omitempty"`
	GitHubConfig   json.RawMessage      `json:"github_config,omitempty"`
	CurrentVersion int                  `json:"current_version"`
	Nodes          []workflows.Node     `json:"nodes"`
	Edges          []workflows.Edge     `json:"edges"`
	WebhookURL     string               `json:"webhook_url,omitempty"`
	GitHubURL      string               `json:"github_webhook_url,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

type workflowRunView struct {
	ID                string                `json:"id"`
	WorkflowID        string                `json:"workflow_id"`
	Status            string                `json:"status"`
	TriggerSource     string                `json:"trigger_source"`
	InputJSON         json.RawMessage       `json:"input_json"`
	NodeStates        []workflows.NodeState `json:"node_states"`
	OutputText        string                `json:"output_text"`
	ErrorMessage      string                `json:"error_message,omitempty"`
	PendingNodeID     string                `json:"pending_node_id,omitempty"`
	WorkflowVersion   int                   `json:"workflow_version"`
	ResumedFromRunID  string                `json:"resumed_from_run_id,omitempty"`
	SuppressedByQuiet bool                  `json:"suppressed_by_quiet,omitempty"`
	GithubWriteReview *githubWriteReview    `json:"github_write_review,omitempty"`
	StartedAt         time.Time             `json:"started_at"`
	CompletedAt       *time.Time            `json:"completed_at,omitempty"`
}

func (a *application) listWorkflows(ctx context.Context, ws, host, scheme string) ([]workflowView, error) {
	rows, err := a.db.pool.Query(ctx, `
SELECT id,name,description,bot_id,folder_id,enabled,trigger_kind,trigger_config,quiet_rules,github_config,current_version,nodes,edges,created_at,updated_at
FROM bot_workflows WHERE workspace_id=$1 ORDER BY updated_at DESC LIMIT 200`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []workflowView{}
	for rows.Next() {
		var wv workflowView
		var nodesRaw, edgesRaw, quietRaw []byte
		if rows.Scan(&wv.ID, &wv.Name, &wv.Description, &wv.BotID, &wv.FolderID, &wv.Enabled, &wv.TriggerKind, &wv.TriggerConfig, &quietRaw, &wv.GitHubConfig, &wv.CurrentVersion, &nodesRaw, &edgesRaw, &wv.CreatedAt, &wv.UpdatedAt) == nil {
			_ = json.Unmarshal(nodesRaw, &wv.Nodes)
			_ = json.Unmarshal(edgesRaw, &wv.Edges)
			_ = json.Unmarshal(quietRaw, &wv.QuietRules)
			wv.GitHubConfig = sanitizedGithubWorkflowConfig(wv.GitHubConfig)
			if wv.Nodes == nil {
				wv.Nodes = []workflows.Node{}
			}
			if wv.Edges == nil {
				wv.Edges = []workflows.Edge{}
			}
			if host != "" {
				if wv.TriggerKind == "webhook" {
					wv.WebhookURL = fmt.Sprintf("%s://%s/api/webhooks/workflows/%s", scheme, host, wv.ID)
				}
				if wv.TriggerKind == "github" {
					wv.GitHubURL = fmt.Sprintf("%s://%s/api/webhooks/github/%s", scheme, host, wv.ID)
				}
			}
			out = append(out, wv)
		}
	}
	return out, rows.Err()
}

func (a *application) workflowsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	list, err := a.listWorkflows(r.Context(), who.workspace, r.Host, scheme)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": list})
}

func (a *application) workflowSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID            string               `json:"id"`
		Name          string               `json:"name"`
		Description   string               `json:"description"`
		BotID         string               `json:"bot_id"`
		FolderID      string               `json:"folder_id"`
		Enabled       *bool                `json:"enabled"`
		TriggerKind   string               `json:"trigger_kind"`
		TriggerConfig json.RawMessage      `json:"trigger_config"`
		QuietRules    workflows.QuietRules `json:"quiet_rules"`
		GitHubConfig  json.RawMessage      `json:"github_config"`
		ChangeNote    string               `json:"change_note"`
		Nodes         []workflows.Node     `json:"nodes"`
		Edges         []workflows.Edge     `json:"edges"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" || len(in.Name) > 120 {
		apiError(w, errInvalid)
		return
	}
	if in.TriggerKind == "" {
		in.TriggerKind = "manual"
	}
	switch in.TriggerKind {
	case "manual", "cron", "webhook", "github":
	default:
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("wf")
	}
	if _, err := workflows.ValidateDAG(workflows.Definition{
		ID: id, Name: in.Name, TriggerKind: in.TriggerKind, Nodes: in.Nodes, Edges: in.Edges,
	}); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_WORKFLOW_DAG", err.Error())
		return
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if len(in.TriggerConfig) == 0 {
		in.TriggerConfig = json.RawMessage(`{}`)
	}
	if len(in.GitHubConfig) == 0 {
		in.GitHubConfig = json.RawMessage(`{}`)
	}
	githubSecretOnce := ""
	if in.TriggerKind == "github" {
		var cfgErr error
		in.GitHubConfig, githubSecretOnce, cfgErr = a.prepareGithubWorkflowConfig(r.Context(), who.workspace, id, in.GitHubConfig)
		if cfgErr != nil {
			writeError(w, http.StatusBadRequest, "INVALID_GITHUB_CONFIG", cfgErr.Error())
			return
		}
	}
	nodesJSON, _ := json.Marshal(in.Nodes)
	edgesJSON, _ := json.Marshal(in.Edges)
	quietJSON, _ := json.Marshal(in.QuietRules)

	rawWebhookSecret := ""
	secretHash := ""
	if in.TriggerKind == "webhook" {
		_ = a.db.pool.QueryRow(r.Context(), `SELECT webhook_secret_hash FROM bot_workflows WHERE workspace_id=$1 AND id=$2`, who.workspace, id).Scan(&secretHash)
		if secretHash == "" {
			tok, _ := randomID(24)
			rawWebhookSecret = "whsec_" + tok
			secretHash = hashRunnerToken(rawWebhookSecret)
		}
	}

	var curVer int
	err := a.db.pool.QueryRow(r.Context(), `
INSERT INTO bot_workflows(workspace_id,id,name,description,bot_id,folder_id,enabled,trigger_kind,trigger_config,quiet_rules,github_config,current_version,nodes,edges,webhook_secret_hash)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$12,$13,$14,$15)
ON CONFLICT(workspace_id,id) DO UPDATE SET
 name=EXCLUDED.name,
 description=EXCLUDED.description,
 bot_id=EXCLUDED.bot_id,
 folder_id=EXCLUDED.folder_id,
 enabled=EXCLUDED.enabled,
 trigger_kind=EXCLUDED.trigger_kind,
 trigger_config=EXCLUDED.trigger_config,
 quiet_rules=EXCLUDED.quiet_rules,
 github_config=EXCLUDED.github_config,
 current_version=bot_workflows.current_version+1,
 nodes=EXCLUDED.nodes,
 edges=EXCLUDED.edges,
 webhook_secret_hash=CASE WHEN EXCLUDED.webhook_secret_hash<>'' THEN EXCLUDED.webhook_secret_hash ELSE bot_workflows.webhook_secret_hash END,
 updated_at=now()
RETURNING current_version`,
		who.workspace, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.Description),
		strings.TrimSpace(in.BotID), strings.TrimSpace(in.FolderID), enabled, in.TriggerKind,
		in.TriggerConfig, string(quietJSON), in.GitHubConfig, 1, nodesJSON, edgesJSON, secretHash).Scan(&curVer)
	if err != nil {
		apiError(w, err)
		return
	}

	_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_workflow_versions(workspace_id,workflow_id,version,name,trigger_kind,trigger_config,nodes,edges,change_note)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`,
		who.workspace, id, curVer, strings.TrimSpace(in.Name), in.TriggerKind, in.TriggerConfig, nodesJSON, edgesJSON, strings.TrimSpace(in.ChangeNote))

	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"workflow_saved": id})
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	list, _ := a.listWorkflows(r.Context(), who.workspace, r.Host, scheme)
	for _, wf := range list {
		if wf.ID == id {
			out := map[string]any{"workflow": wf}
			if rawWebhookSecret != "" {
				out["webhook_secret"] = rawWebhookSecret
			}
			if githubSecretOnce != "" {
				out["github_webhook_secret"] = githubSecretOnce
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "version": curVer})
}

func (a *application) workflowVersionsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT version,name,trigger_kind,change_note,created_at
FROM bot_workflow_versions WHERE workspace_id=$1 AND workflow_id=$2 ORDER BY version DESC LIMIT 50`, who.workspace, wfID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	versions := []map[string]any{}
	for rows.Next() {
		var ver int
		var name, tk, note string
		var at time.Time
		if rows.Scan(&ver, &name, &tk, &note, &at) == nil {
			versions = append(versions, map[string]any{"version": ver, "name": name, "trigger_kind": tk, "change_note": note, "created_at": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
}

func (a *application) workflowVersionRestoreHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	var ver int
	if _, err := fmt.Sscanf(strings.TrimSpace(r.PathValue("ver")), "%d", &ver); err != nil || ver <= 0 {
		apiError(w, errInvalid)
		return
	}
	var name, tk string
	var tcfg, nodes, edges []byte
	if err := a.db.pool.QueryRow(r.Context(), `
SELECT name,trigger_kind,trigger_config,nodes,edges FROM bot_workflow_versions
WHERE workspace_id=$1 AND workflow_id=$2 AND version=$3`, who.workspace, wfID, ver).
		Scan(&name, &tk, &tcfg, &nodes, &edges); err != nil {
		writeError(w, http.StatusNotFound, "VERSION_NOT_FOUND", "Versão do workflow não encontrada.")
		return
	}
	var nextVer int
	err := a.db.pool.QueryRow(r.Context(), `
UPDATE bot_workflows SET name=$3,trigger_kind=$4,trigger_config=$5,nodes=$6,edges=$7,current_version=current_version+1,updated_at=now()
WHERE workspace_id=$1 AND id=$2 RETURNING current_version`, who.workspace, wfID, name, tk, tcfg, nodes, edges).Scan(&nextVer)
	if err != nil {
		apiError(w, err)
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_workflow_versions(workspace_id,workflow_id,version,name,trigger_kind,trigger_config,nodes,edges,change_note)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, who.workspace, wfID, nextVer, name, tk, tcfg, nodes, edges, fmt.Sprintf("Restaurado da v%d", ver))
	writeJSON(w, http.StatusOK, map[string]any{"restored_from": ver, "current_version": nextVer})
}

func (a *application) workflowFoldersListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `SELECT id,name,parent_id,position,created_at FROM bot_workflow_folders WHERE workspace_id=$1 ORDER BY position,name`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, pid string
		var pos int
		var at time.Time
		if rows.Scan(&id, &name, &pid, &pos, &at) == nil {
			out = append(out, map[string]any{"id": id, "name": name, "parent_id": pid, "position": pos, "created_at": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": out})
}

func (a *application) workflowFolderSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
		Position int    `json:"position"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("wff")
	}
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_workflow_folders(workspace_id,id,name,parent_id,position) VALUES($1,$2,$3,$4,$5)
ON CONFLICT(workspace_id,id) DO UPDATE SET name=EXCLUDED.name,parent_id=EXCLUDED.parent_id,position=EXCLUDED.position`,
		who.workspace, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.ParentID), in.Position)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "name": strings.TrimSpace(in.Name)})
}

func (a *application) workflowFolderDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_workflows SET folder_id='' WHERE workspace_id=$1 AND folder_id=$2`, who.workspace, id)
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_workflow_folders WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) workflowDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_workflows WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) workflowRunsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,workflow_id,status,trigger_source,input_json,node_states,output_text,error_message,pending_node_id,workflow_version,resumed_from_run_id,started_at,completed_at
FROM bot_workflow_runs
WHERE workspace_id=$1 AND workflow_id=$2
ORDER BY started_at DESC LIMIT 30`, who.workspace, wfID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []workflowRunView{}
	for rows.Next() {
		var rv workflowRunView
		var statesRaw []byte
		if rows.Scan(&rv.ID, &rv.WorkflowID, &rv.Status, &rv.TriggerSource, &rv.InputJSON, &statesRaw, &rv.OutputText, &rv.ErrorMessage, &rv.PendingNodeID, &rv.WorkflowVersion, &rv.ResumedFromRunID, &rv.StartedAt, &rv.CompletedAt) == nil {
			_ = json.Unmarshal(statesRaw, &rv.NodeStates)
			if who.role == "owner" && rv.Status == "awaiting_approval" {
				review, reviewErr := a.workflowGithubWriteReview(r.Context(), who.workspace, wfID, rv.ID, rv.PendingNodeID)
				if reviewErr == nil {
					rv.GithubWriteReview = review
				}
			}
			out = append(out, rv)
		}
	}
	rows.Close()
	if who.role == "owner" {
		receipts, err := a.githubWriteReceipts(r.Context(), who.workspace, wfID)
		if err != nil {
			apiError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"runs": out, "github_write_receipts": receipts})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func (a *application) workflowRunDetailHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	runID := strings.TrimSpace(r.PathValue("runId"))
	var rv workflowRunView
	var statesRaw []byte
	err := a.db.pool.QueryRow(r.Context(), `
SELECT id,workflow_id,status,trigger_source,input_json,node_states,output_text,error_message,pending_node_id,workflow_version,resumed_from_run_id,started_at,completed_at
FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3`, who.workspace, wfID, runID).
		Scan(&rv.ID, &rv.WorkflowID, &rv.Status, &rv.TriggerSource, &rv.InputJSON, &statesRaw, &rv.OutputText, &rv.ErrorMessage, &rv.PendingNodeID, &rv.WorkflowVersion, &rv.ResumedFromRunID, &rv.StartedAt, &rv.CompletedAt)
	if err != nil {
		writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "Execução não encontrada.")
		return
	}
	_ = json.Unmarshal(statesRaw, &rv.NodeStates)
	if who.role == "owner" && rv.Status == "awaiting_approval" {
		if review, err := a.workflowGithubWriteReview(r.Context(), who.workspace, wfID, rv.ID, rv.PendingNodeID); err == nil {
			rv.GithubWriteReview = review
		}
	}
	writeJSON(w, http.StatusOK, rv)
}

func (a *application) workflowRunHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Input map[string]any `json:"input"`
	}
	if r.Body != nil {
		_ = readBody(w, r, &in)
	}
	run, err := a.executeWorkflowByID(r.Context(), who.workspace, wfID, "manual", in.Input)
	if err != nil {
		writeError(w, http.StatusBadRequest, "WORKFLOW_RUN_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *application) resumeWorkflowRunInternal(ctx context.Context, ws, wfID, runID, source, approvedNodeID string) (workflowRunView, error) {
	if approvedNodeID == "" {
		if err := a.githubWriteRecoveryAllowed(ctx, ws, wfID, runID); err != nil {
			return workflowRunView{}, err
		}
	}
	var statesRaw, inputRaw []byte
	if err := a.db.pool.QueryRow(ctx, `
SELECT node_states,input_json FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3`, ws, wfID, runID).
		Scan(&statesRaw, &inputRaw); err != nil {
		return workflowRunView{}, errInvalid
	}
	var priorStates []workflows.NodeState
	var input map[string]any
	_ = json.Unmarshal(statesRaw, &priorStates)
	_ = json.Unmarshal(inputRaw, &input)
	return a.executeWorkflowCore(ctx, ws, wfID, source, input, workflows.ExecuteOptions{
		PriorStates:    priorStates,
		ApprovedNodeID: approvedNodeID,
	}, runID)
}

func (a *application) workflowRunResumeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	runID := strings.TrimSpace(r.PathValue("runId"))
	run, err := a.resumeWorkflowRunInternal(r.Context(), who.workspace, wfID, runID, "resume", "")
	if err != nil {
		writeError(w, http.StatusBadRequest, "RESUME_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *application) workflowRunRecoverHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	runID := strings.TrimSpace(r.PathValue("runId"))
	if err := a.githubWriteRecoveryAllowed(r.Context(), who.workspace, wfID, runID); err != nil {
		writeError(w, http.StatusConflict, "GITHUB_WRITE_RECOVERY_BLOCKED", err.Error())
		return
	}
	var statesRaw, inputRaw []byte
	var status string
	if err := a.db.pool.QueryRow(r.Context(), `
SELECT status,node_states,input_json FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3`,
		who.workspace, wfID, runID).Scan(&status, &statesRaw, &inputRaw); err != nil {
		writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "Execução de workflow não encontrada.")
		return
	}
	var priorStates []workflows.NodeState
	_ = json.Unmarshal(statesRaw, &priorStates)
	var cleanStates []workflows.NodeState
	for _, st := range priorStates {
		if st.Status == "succeeded" || st.Status == "skipped" {
			cleanStates = append(cleanStates, st)
		}
	}
	var input map[string]any
	_ = json.Unmarshal(inputRaw, &input)
	run, err := a.executeWorkflowCore(r.Context(), who.workspace, wfID, "recovered_after_failure", input, workflows.ExecuteOptions{
		PriorStates: cleanStates,
	}, runID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "RECOVER_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *application) workflowRunApproveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	runID := strings.TrimSpace(r.PathValue("runId"))
	var in struct {
		Approved    bool   `json:"approved"`
		RequestHash string `json:"request_hash"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	var pendingNode string
	_ = a.db.pool.QueryRow(r.Context(), `SELECT pending_node_id FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3`,
		who.workspace, wfID, runID).Scan(&pendingNode)
	if in.Approved {
		if err := a.approveWorkflowGithubWrite(r.Context(), who, wfID, runID, pendingNode, in.RequestHash); err != nil {
			writeError(w, http.StatusForbidden, "WORKFLOW_GITHUB_WRITE_NOT_APPROVED", err.Error())
			return
		}
	}
	if !in.Approved {
		_, _ = a.db.pool.Exec(r.Context(), `
UPDATE bot_workflow_runs SET status='failed',error_message='Aprovação humana negada',completed_at=now() WHERE workspace_id=$1 AND id=$2`,
			who.workspace, runID)
		writeJSON(w, http.StatusOK, map[string]any{"id": runID, "status": "failed"})
		return
	}
	run, err := a.resumeWorkflowRunInternal(r.Context(), who.workspace, wfID, runID, "approval_resumed", pendingNode)
	if err != nil {
		writeError(w, http.StatusBadRequest, "APPROVAL_RESUME_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *application) workflowWebhookHTTP(w http.ResponseWriter, r *http.Request) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	var ws, secretHash string
	var enabled bool
	if err := a.db.pool.QueryRow(r.Context(), `SELECT workspace_id,enabled,webhook_secret_hash FROM bot_workflows WHERE id=$1`, wfID).Scan(&ws, &enabled, &secretHash); err != nil || !enabled {
		writeError(w, http.StatusNotFound, "WORKFLOW_NOT_FOUND", "Workflow não encontrado ou inativo.")
		return
	}
	provided := strings.TrimSpace(r.Header.Get("X-Ciatto-Webhook-Secret"))
	if secretHash != "" && hashRunnerToken(provided) != secretHash {
		writeError(w, http.StatusUnauthorized, "INVALID_WEBHOOK_SECRET", "Segredo do webhook inválido.")
		return
	}
	var payload map[string]any
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 512<<10))
		_ = json.Unmarshal(raw, &payload)
	}
	run, err := a.executeWorkflowByID(r.Context(), ws, wfID, "webhook", payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, "WORKFLOW_RUN_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *application) githubWorkflowWebhookHTTP(w http.ResponseWriter, r *http.Request) {
	wfID := strings.TrimSpace(r.PathValue("id"))
	var ws string
	var enabled bool
	var ghRaw []byte
	if err := a.db.pool.QueryRow(r.Context(), `SELECT workspace_id,enabled,github_config FROM bot_workflows WHERE id=$1`, wfID).Scan(&ws, &enabled, &ghRaw); err != nil || !enabled {
		writeError(w, http.StatusNotFound, "WORKFLOW_NOT_FOUND", "Workflow GitHub não encontrado ou inativo.")
		return
	}
	rawBody, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	secret, ghCfg, secretErr := a.githubWorkflowSecret(ws, wfID, ghRaw)
	if secretErr != nil {
		writeError(w, http.StatusUnauthorized, "GITHUB_WEBHOOK_UNCONFIGURED", "Configure novamente o segredo GitHub deste workflow.")
		return
	}
	sig := strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		writeError(w, http.StatusUnauthorized, "INVALID_GITHUB_SIGNATURE", "Assinatura X-Hub-Signature-256 inválida.")
		return
	}
	ev := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	if !githubEventPattern.MatchString(ev) {
		writeError(w, http.StatusBadRequest, "INVALID_GITHUB_EVENT", "Evento GitHub ausente ou inválido.")
		return
	}
	if len(ghCfg.Events) > 0 {
		matched := false
		for _, allowed := range ghCfg.Events {
			if strings.EqualFold(allowed, ev) {
				matched = true
				break
			}
		}
		if !matched {
			writeJSON(w, http.StatusOK, map[string]any{"ignored": true, "event": ev})
			return
		}
	}
	var payload map[string]any
	if err := json.Unmarshal(rawBody, &payload); err != nil || payload == nil {
		writeError(w, http.StatusBadRequest, "INVALID_GITHUB_PAYLOAD", "Payload GitHub inválido.")
		return
	}
	if !githubRepositoryAllowed(ghCfg.Repositories, payload) {
		writeJSON(w, http.StatusOK, map[string]any{"ignored": true, "reason": "repository_not_configured"})
		return
	}
	deliveryID := strings.TrimSpace(r.Header.Get("X-GitHub-Delivery"))
	if !validGithubDeliveryID(deliveryID) {
		writeError(w, http.StatusBadRequest, "GITHUB_DELIVERY_ID_REQUIRED", "X-GitHub-Delivery ausente ou inválido.")
		return
	}
	claim, duplicate, claimErr := a.claimGithubWebhookDelivery(r.Context(), ws, wfID, deliveryID, ev, rawBody)
	if claimErr != nil {
		if claimErr.Error() == "GITHUB_DELIVERY_CONFLICT" {
			writeError(w, http.StatusConflict, "GITHUB_DELIVERY_CONFLICT", "Delivery ID reutilizado para outro evento.")
		} else {
			writeError(w, http.StatusServiceUnavailable, "GITHUB_DELIVERY_UNAVAILABLE", "Não foi possível registrar a entrega GitHub.")
		}
		return
	}
	if duplicate {
		writeJSON(w, http.StatusOK, map[string]any{
			"duplicate": true, "status": claim.Status, "run_id": claim.RunID,
			"delivery_id": claim.DeliveryID, "workflow_run_status": claimRunStatus(r.Context(), a, ws, wfID, claim.RunID),
		})
		return
	}
	if ev != "" {
		payload["_github_event"] = ev
	}
	payload["_github_delivery"] = deliveryID
	run, err := a.executeWorkflowByID(r.Context(), ws, wfID, "github:"+ev, payload)
	if err == nil {
		if recordErr := a.finalizeGithubWebhookDelivery(r.Context(), ws, wfID, deliveryID, run.ID, run.Status); recordErr != nil {
			writeError(w, http.StatusServiceUnavailable, "GITHUB_DELIVERY_FINALIZE_FAILED", "Execução registrada; confirmação de delivery pendente. Não repita automaticamente.")
			return
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "WORKFLOW_RUN_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *application) executeWorkflowByID(ctx context.Context, ws, wfID, source string, input map[string]any) (workflowRunView, error) {
	return a.executeWorkflowCore(ctx, ws, wfID, source, input, workflows.ExecuteOptions{}, "")
}

func (a *application) executeWorkflowCore(ctx context.Context, ws, wfID, source string, input map[string]any, execOpts workflows.ExecuteOptions, resumedFrom string) (workflowRunView, error) {
	var name, defaultBotID, triggerKind string
	var curVer int
	var nodesRaw, edgesRaw, quietRaw []byte
	if err := a.db.pool.QueryRow(ctx, `
SELECT name,bot_id,trigger_kind,current_version,nodes,edges,quiet_rules FROM bot_workflows WHERE workspace_id=$1 AND id=$2`,
		ws, wfID).Scan(&name, &defaultBotID, &triggerKind, &curVer, &nodesRaw, &edgesRaw, &quietRaw); err != nil {
		return workflowRunView{}, errInvalid
	}
	var nodes []workflows.Node
	var edges []workflows.Edge
	var quietRules workflows.QuietRules
	_ = json.Unmarshal(nodesRaw, &nodes)
	_ = json.Unmarshal(edgesRaw, &edges)
	_ = json.Unmarshal(quietRaw, &quietRules)
	if input == nil {
		input = map[string]any{}
	}
	inputBytes, _ := json.Marshal(input)
	runID := newID("wfrun")
	_, _ = a.db.pool.Exec(ctx, `
INSERT INTO bot_workflow_runs(workspace_id,id,workflow_id,status,trigger_source,input_json,workflow_version,resumed_from_run_id)
VALUES($1,$2,$3,'running',$4,$5,$6,$7)`, ws, runID, wfID, source, inputBytes, curVer, resumedFrom)

	var stepMu sync.Mutex
	var liveStates []workflows.NodeState
	structuredOutputs := map[string]any{}
	execOpts.OnStep = func(st workflows.NodeState, outputs map[string]string, structured map[string]any) {
		stepMu.Lock()
		liveStates = append(liveStates, st)
		for k, v := range structured {
			structuredOutputs[k] = v
		}
		statesSnapshot, _ := json.Marshal(liveStates)
		cpJSON, _ := json.Marshal(map[string]any{"outputs": outputs, "structured": structured})
		stepMu.Unlock()
		_, _ = a.db.pool.Exec(ctx, `
UPDATE bot_workflow_runs SET node_states=$3,checkpoint_json=$4 WHERE workspace_id=$1 AND id=$2`,
			ws, runID, statesSnapshot, cpJSON)
	}

	res := workflows.ExecuteWithCheckpoint(ctx, workflows.Definition{
		ID: wfID, Name: name, TriggerKind: triggerKind, Nodes: nodes, Edges: edges, QuietRules: quietRules,
	}, input, execOpts, func(nCtx context.Context, node workflows.Node, inMap map[string]any, outputs map[string]string) (string, error) {
		switch node.Kind {
		case "trigger":
			return string(inputBytes), nil
		case "condition":
			expr := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "expression"), inMap, outputs, structuredOutputs)
			if expr == "" {
				return "true", nil
			}
			return expr, nil
		case "delay":
			ms := 200
			if v, ok := node.Config["ms"].(float64); ok && v > 0 && v <= 15000 {
				ms = int(v)
			}
			select {
			case <-nCtx.Done():
				return "", nCtx.Err()
			case <-time.After(time.Duration(ms) * time.Millisecond):
				return "waited", nil
			}
		case "http":
			rawURL := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "url"), inMap, outputs, structuredOutputs)
			cleanURL, err := browser.ValidateBrowserURL(rawURL)
			if err != nil || cleanURL == "" {
				return "", fmt.Errorf("URL HTTP inválida: %s", rawURL)
			}
			method := strings.ToUpper(stringCfg(node.Config, "method"))
			if method == "" {
				method = http.MethodGet
			}
			bodyStr := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "body"), inMap, outputs, structuredOutputs)
			req, _ := http.NewRequestWithContext(nCtx, method, cleanURL, strings.NewReader(bodyStr))
			if method != http.MethodGet {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
			if err != nil {
				return "", err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
			if resp.StatusCode >= 400 {
				return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
			}
			return string(b), nil
		case "browser":
			if a.browser == nil {
				return "", fmt.Errorf("browser manager indisponível")
			}
			botID := stringCfg(node.Config, "bot_id")
			if botID == "" {
				botID = defaultBotID
			}
			rawURL := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "url"), inMap, outputs, structuredOutputs)
			key := a.botBrowserKey(ws, botID)
			if rawURL != "" {
				if err := a.browser.Navigate(nCtx, key, rawURL); err != nil {
					return "", err
				}
			}
			snap, err := a.browser.SnapshotDOM(nCtx, key)
			if err != nil {
				return "", err
			}
			b, _ := json.Marshal(snap)
			return string(b), nil
		case "github":
			// Preserve verified webhook origin when a human-approved workflow
			// resumes. Do not trust fields in a manually submitted run as a signature.
			readSource := source
			if !strings.HasPrefix(readSource, "github:") && resumedFrom != "" {
				var original string
				if e := a.db.pool.QueryRow(nCtx, "SELECT trigger_source FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3", ws, wfID, resumedFrom).Scan(&original); e == nil && strings.HasPrefix(original, "github:") {
					readSource = original
				}
			}
			action := stringCfg(node.Config, "action")
			if action == "comment_pr" || action == "create_issue" {
				// Only this explicit, provider-verified route may mutate GitHub.
				// The original run approval must be pinned to this node/hash.
				return a.workflowGithubWrite(nCtx, ws, wfID, defaultBotID, resumedFrom, readSource, node, inMap)
			}
			return a.workflowGithubRead(nCtx, ws, wfID, defaultBotID, readSource, node, inMap)
		case "model":
			prompt := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "prompt"), inMap, outputs, structuredOutputs)
			botID := stringCfg(node.Config, "bot_id")
			if botID == "" {
				botID = defaultBotID
			}
			// Model node deliberately disables external MCP tools for pure LLM structured/classification steps.
			return a.runWorkflowAgentStep(nCtx, ws, botID, "[MODEL_ONLY_NO_TOOLS] "+prompt)
		case "loop":
			prompt := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "prompt"), inMap, outputs, structuredOutputs)
			botID := stringCfg(node.Config, "bot_id")
			if botID == "" {
				botID = defaultBotID
			}
			return a.runWorkflowAgentStep(nCtx, ws, botID, prompt)
		case "agent":
			prompt := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "prompt"), inMap, outputs, structuredOutputs)
			botID := stringCfg(node.Config, "bot_id")
			if botID == "" {
				botID = defaultBotID
			}
			return a.runWorkflowAgentStep(nCtx, ws, botID, prompt)
		case "notify":
			suppressed, _, _ := workflows.EvaluateQuietRules(outputs[node.ID], quietRules)
			if suppressed {
				return "quiet_suppressed", nil
			}
			botID := stringCfg(node.Config, "bot_id")
			if botID == "" {
				botID = defaultBotID
			}
			if botID == "" {
				botID = "ciatto"
			}
			text := workflows.InterpolateTemplateWithData(stringCfg(node.Config, "message"), inMap, outputs, structuredOutputs)
			if text == "" {
				text = "Workflow concluído."
			}
			m := Message{
				ID: newID("msg"), Channel: botID, ThreadID: "main", SenderID: botID, Name: "Workflow · " + name, Role: "bot",
				Content: text, Status: "complete", At: time.Now().UTC(),
			}
			_ = a.persistStandaloneMessage(nCtx, ws, &m)
			return text, nil
		default:
			return "", nil
		}
	})

	statesRaw, _ := json.Marshal(res.NodeStates)
	cpRaw, _ := json.Marshal(res.Checkpoint)
	now := time.Now().UTC()
	var completedAt *time.Time
	if res.Status != "awaiting_approval" {
		completedAt = &now
	}
	_, _ = a.db.pool.Exec(ctx, `
UPDATE bot_workflow_runs SET status=$3,node_states=$4,output_text=$5,error_message=$6,pending_node_id=$7,checkpoint_json=$8,completed_at=$9
WHERE workspace_id=$1 AND id=$2`, ws, runID, res.Status, statesRaw, res.OutputText, res.Error, res.PendingNodeID, cpRaw, completedAt)

	a.emitWorkspaceWake(ctx, ws, "", map[string]any{"workflow_run": runID, "workflow_id": wfID, "status": res.Status, "pending_node_id": res.PendingNodeID})

	return workflowRunView{
		ID:                runID,
		WorkflowID:        wfID,
		Status:            res.Status,
		TriggerSource:     source,
		InputJSON:         inputBytes,
		NodeStates:        res.NodeStates,
		OutputText:        res.OutputText,
		ErrorMessage:      res.Error,
		PendingNodeID:     res.PendingNodeID,
		WorkflowVersion:   curVer,
		ResumedFromRunID:  resumedFrom,
		SuppressedByQuiet: res.SuppressedByQuiet,
		StartedAt:         now,
		CompletedAt:       completedAt,
	}, nil
}

func (a *application) runWorkflowAgentStep(ctx context.Context, ws, botID, prompt string) (string, error) {
	if strings.TrimSpace(prompt) == "" {
		return "empty prompt skipped", nil
	}
	bots, _ := a.bots(ctx, ws)
	var bot Bot
	for _, b := range bots {
		if b.ID == botID {
			bot = b
			break
		}
	}
	if a.providers != nil && bot.ProviderID != "" && bot.ProviderID != providers.ProviderCiattoAI {
		acct, _ := a.findAccountConfig(ctx, ws, bot.ProviderID, bot.ProviderAccountID)
		res, err := a.providers.RunTurnWithFailover(ctx, providers.TurnExecutionInput{
			Primary: providers.ProviderTarget{
				ProviderID: bot.ProviderID,
				AccountID:  bot.ProviderAccountID,
				ModelID:    bot.ModelID,
				Effort:     bot.ReasoningEffort,
			},
			Accounts: []providers.AccountConfig{acct},
			Backups:  bot.BackupModels,
			Request: providers.TurnRequest{
				SessionKey:   "wf_" + newID("wfs"),
				WorkspaceID:  ws,
				BotID:        bot.ID,
				WorkDir:      os.TempDir(),
				Prompt:       prompt,
				AutonomyMode: providers.AutonomyAutonomous,
			},
		}, nil)
		if err != nil {
			return "", err
		}
		return res.Result.Text, nil
	}
	return "[Workflow Step]: " + truncateUTF8Prefix(prompt, 1000), nil
}

func stringCfg(cfg map[string]any, key string) string {
	if cfg == nil {
		return ""
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func (a *application) calendarICSHTTP(w http.ResponseWriter, r *http.Request) {
	var ws string
	if who, err := a.authenticate(r); err == nil {
		ws = who.workspace
	} else if tok := strings.TrimSpace(r.URL.Query().Get("token")); tok != "" {
		if tActor, _, tErr := a.authenticateLocalAPIToken(r.Context(), tok); tErr == nil {
			ws = tActor.workspace
		}
	}
	if ws == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Autenticação necessária para o feed iCalendar.")
		return
	}

	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Ciatto Bot//Automation Calendar//PT\r\nCALSCALE:GREGORIAN\r\nMETHOD:PUBLISH\r\nX-WR-CALNAME:Ciatto Bot Rotinas & Workflows\r\n")

	schedRows, err := a.db.pool.Query(r.Context(), `
SELECT id,bot_id,definition,next_run_at FROM bot_schedules WHERE workspace_id=$1 AND status='active'`, ws)
	if err == nil {
		for schedRows.Next() {
			var id, botID string
			var defRaw []byte
			var nextRun *time.Time
			if schedRows.Scan(&id, &botID, &defRaw, &nextRun) == nil {
				var def struct {
					Title  string `json:"title"`
					Prompt string `json:"prompt"`
					Cron   string `json:"cron"`
				}
				_ = json.Unmarshal(defRaw, &def)
				dt := time.Now().UTC()
				if nextRun != nil {
					dt = nextRun.UTC()
				}
				summary := strings.TrimSpace(def.Title)
				if summary == "" {
					summary = "Rotina " + botID
				}
				fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:%s@ciatto.bot\r\nDTSTAMP:%s\r\nDTSTART:%s\r\nDTEND:%s\r\nSUMMARY:%s\r\nDESCRIPTION:%s\r\nEND:VEVENT\r\n",
					id, time.Now().UTC().Format("20060102T150405Z"), dt.Format("20060102T150405Z"), dt.Add(15*time.Minute).Format("20060102T150405Z"),
					escapeICS(summary), escapeICS(strings.TrimSpace(def.Prompt+" "+def.Cron)))
			}
		}
		schedRows.Close()
	}

	wfRows, err := a.db.pool.Query(r.Context(), `
SELECT id,name,description,updated_at FROM bot_workflows WHERE workspace_id=$1 AND enabled=true AND trigger_kind='cron'`, ws)
	if err == nil {
		for wfRows.Next() {
			var id, name, desc string
			var updated time.Time
			if wfRows.Scan(&id, &name, &desc, &updated) == nil {
				dt := updated.UTC()
				fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:%s@ciatto.bot\r\nDTSTAMP:%s\r\nDTSTART:%s\r\nDTEND:%s\r\nSUMMARY:%s\r\nDESCRIPTION:%s\r\nEND:VEVENT\r\n",
					id, time.Now().UTC().Format("20060102T150405Z"), dt.Format("20060102T150405Z"), dt.Add(15*time.Minute).Format("20060102T150405Z"),
					escapeICS("Workflow: "+name), escapeICS(desc))
			}
		}
		wfRows.Close()
	}

	b.WriteString("END:VCALENDAR\r\n")
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="ciatto-bot.ics"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
}

func escapeICS(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\r\n", `\n`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, ",", `\,`)
	s = strings.ReplaceAll(s, ";", `\;`)
	return s
}
