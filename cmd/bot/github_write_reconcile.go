package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

// A unique operation marker correlates an externally visible object with the
// approved run. It is not a secret or proof of the author's identity.
func githubWriteMarker(runID, hash string) string {
	digest := sha256.Sum256([]byte(runID + ":" + hash))
	return "<!-- ciatto-operation:" + hex.EncodeToString(digest[:]) + " -->"
}
func githubWriteMarkedBody(body, runID, hash string) string {
	return body + "\n\n" + githubWriteMarker(runID, hash)
}
func githubWriteDispatchArgs(req githubWorkflowWriteRequest, runID string) json.RawMessage {
	var args struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	if json.Unmarshal(req.Arguments, &args) != nil || args.Arguments == nil {
		return nil
	}
	args.Arguments["body"] = githubWriteMarkedBody(req.Body, runID, req.RequestHash)
	raw, _ := json.Marshal(args)
	return raw
}

// Read bounded structured evidence; never infer success from tool prose.
func githubReconcileObjects(raw json.RawMessage, action string) ([]map[string]any, error) {
	ev, err := normalizePluginCallResult(raw)
	if err != nil || ev.IsError || ev.Truncated {
		return nil, errors.New("GITHUB_RECONCILE_READ_UNVERIFIED")
	}
	for _, payload := range []string{string(ev.Structured), ev.Text} {
		var obj map[string]any
		d := json.NewDecoder(bytes.NewReader([]byte(payload)))
		d.UseNumber()
		if d.Decode(&obj) != nil || obj == nil {
			continue
		}
		if data, ok := obj["data"].(map[string]any); ok {
			obj = data
		}
		if action == "create_issue" {
			return []map[string]any{obj}, nil
		}
		comments, ok := obj["comments"].([]any)
		if !ok || len(comments) > 30 {
			return nil, errors.New("GITHUB_RECONCILE_COMMENTS_UNVERIFIED")
		}
		out := []map[string]any{}
		for _, entry := range comments {
			comment, ok := entry.(map[string]any)
			if !ok {
				return nil, errors.New("GITHUB_RECONCILE_COMMENTS_UNVERIFIED")
			}
			out = append(out, comment)
		}
		return out, nil
	}
	return nil, errors.New("GITHUB_RECONCILE_READ_UNVERIFIED")
}

func githubReconcileMatch(raw json.RawMessage, req githubWorkflowWriteRequest, runID, externalID string, number int, created time.Time) (string, string, error) {
	objects, err := githubReconcileObjects(raw, req.Action)
	if err != nil {
		return "", "", err
	}
	var foundID, foundURL string
	for _, obj := range objects {
		body, ok := obj["body"].(string)
		if !ok || body != githubWriteMarkedBody(req.Body, runID, req.RequestHash) {
			continue
		}
		if req.Action == "create_issue" {
			if title, _ := obj["title"].(string); title != req.Title {
				continue
			}
			if _, pr := obj["pull_request"]; pr {
				continue
			}
		}
		timestamp, _ := obj["created_at"].(string)
		at, err := time.Parse(time.RFC3339, timestamp)
		// GitHub uses second precision; tolerate rounding, not old objects.
		if err != nil || at.Before(created.Truncate(time.Second)) || at.After(time.Now().Add(time.Minute)) {
			continue
		}
		payload, _ := json.Marshal(map[string]any{"structuredContent": obj})
		id, link, n, err := githubWriteEvidence(payload, req)
		if err != nil || n != number || externalID != "" && id != externalID {
			continue
		}
		if foundID != "" {
			return "", "", errors.New("GITHUB_RECONCILE_AMBIGUOUS")
		}
		foundID, foundURL = id, link
	}
	if foundID == "" {
		return "", "", errors.New("GITHUB_RECONCILE_NO_EXACT_MATCH")
	}
	return foundID, foundURL, nil
}

type githubReconcileInput struct {
	ApprovalRunID string `json:"approval_run_id"`
	NodeID        string `json:"node_id"`
	RequestHash   string `json:"request_hash"`
	IssueNumber   int    `json:"issue_number"`
	ExternalID    string `json:"external_id"`
	Page          int    `json:"page"`
}

func (a *application) reconcileGithubWriteWithClient(ctx context.Context, who actor, wfID string, in githubReconcileInput, client *http.Client) (githubWriteReceiptView, error) {
	var result githubWriteReceiptView
	if who.role != "owner" {
		return result, errors.New("GITHUB_RECONCILE_OWNER_REQUIRED")
	}
	if in.ApprovalRunID == "" || in.NodeID == "" || len(in.RequestHash) != 64 || in.IssueNumber <= 0 || in.IssueNumber > 1000000000 || !githubWriteExternalID.MatchString(in.ExternalID) || in.Page < 0 || in.Page > 1000 {
		return result, errors.New("GITHUB_RECONCILE_INVALID_CANDIDATE")
	}
	var approvedVersion, currentVersion int
	var hash, action, repo, status, source, botID string
	var target int
	var created, updated time.Time
	var nodesRaw, cfgRaw, inputRaw json.RawMessage
	err := a.db.pool.QueryRow(ctx, `
SELECT w.workflow_version,w.request_hash,w.action,w.repo,w.target_number,w.status,w.created_at,w.updated_at,
 r.trigger_source,r.input_json,f.current_version,f.nodes,f.github_config,f.bot_id
 FROM bot_workflow_github_writes w
 JOIN bot_workflow_runs r ON r.workspace_id=w.workspace_id AND r.workflow_id=w.workflow_id AND r.id=w.approval_run_id
 JOIN bot_workflows f ON f.workspace_id=w.workspace_id AND f.id=w.workflow_id
 WHERE w.workspace_id=$1 AND w.workflow_id=$2 AND w.approval_run_id=$3 AND w.node_id=$4`, who.workspace, wfID, in.ApprovalRunID, in.NodeID).
		Scan(&approvedVersion, &hash, &action, &repo, &target, &status, &created, &updated, &source, &inputRaw, &currentVersion, &nodesRaw, &cfgRaw, &botID)
	if err != nil {
		return result, errors.New("GITHUB_RECONCILE_RECEIPT_NOT_FOUND")
	}
	if hash != in.RequestHash || approvedVersion != currentVersion || status != "unknown" && status != "executing" {
		return result, errors.New("GITHUB_RECONCILE_RECEIPT_NOT_ELIGIBLE")
	}
	if status == "executing" && time.Since(updated) < 5*time.Minute {
		return result, errors.New("GITHUB_RECONCILE_EXECUTION_ACTIVE")
	}
	var nodes []workflows.Node
	var cfg githubWorkflowConfig
	var input map[string]any
	if json.Unmarshal(nodesRaw, &nodes) != nil || json.Unmarshal(cfgRaw, &cfg) != nil || json.Unmarshal(inputRaw, &input) != nil {
		return result, errors.New("GITHUB_RECONCILE_CONFIG_INVALID")
	}
	var node workflows.Node
	for _, n := range nodes {
		if n.ID == in.NodeID {
			node = n
			break
		}
	}
	req, err := githubWorkflowWritePlan(node, input, source, cfg, wfID, approvedVersion)
	if err != nil || req.RequestHash != hash || req.Action != action || req.Repo != repo || req.Number != target || botID == "" {
		return result, errors.New("GITHUB_RECONCILE_APPROVAL_CHANGED")
	}
	var endpoint string
	if err = a.db.pool.QueryRow(ctx, "SELECT endpoint FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", who.workspace, req.PluginID).Scan(&endpoint); err != nil || !canonicalCiattoOpsEndpoint(endpoint) {
		return result, errors.New("GITHUB_RECONCILE_CANONICAL_OPS_REQUIRED")
	}
	owner, name, _ := strings.Cut(repo, "/")
	arguments := map[string]any{"owner": owner, "repo": name, "issue_number": in.IssueNumber}
	tool := "github.get_issue"
	if action == "comment_pr" {
		if in.IssueNumber != target {
			return result, errors.New("GITHUB_RECONCILE_TARGET_MISMATCH")
		}
		tool = "github.list_issue_comments"
		page := in.Page
		if page == 0 {
			page = 1
		}
		arguments["page"] = page
		arguments["per_page"] = 10
	}
	params, _ := json.Marshal(map[string]any{"tool": tool, "arguments": arguments})
	// Only a read grant is used here. No external mutation or retry.
	response, err := a.callPluginWithClient(ctx, who.workspace, botID, req.PluginID, "ops.invoke_read", params, nil, client)
	if err != nil {
		return result, errors.New("GITHUB_RECONCILE_READ_FAILED")
	}
	id, link, err := githubReconcileMatch(response, req, in.ApprovalRunID, in.ExternalID, in.IssueNumber, created)
	if err != nil {
		return result, err
	}
	// The effect is verified to exist with exact correlated content. We do
	// not assert who created it; an owner selected the candidate explicitly.
	err = a.db.pool.QueryRow(ctx, `
UPDATE bot_workflow_github_writes SET status='succeeded',external_id=$6,external_url=$7,updated_at=now()
WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id=$4
AND request_hash=$5 AND (status='unknown' OR (status='executing' AND updated_at < now()-interval '5 minutes'))
AND EXISTS (SELECT 1 FROM bot_workflows f WHERE f.workspace_id=$1 AND f.id=$2 AND f.current_version=bot_workflow_github_writes.workflow_version)
RETURNING approval_run_id,node_id,workflow_version,action,repo,target_number,request_hash,status,external_id,external_url,updated_at`,
		who.workspace, wfID, in.ApprovalRunID, in.NodeID, hash, id, link).
		Scan(&result.ApprovalRunID, &result.NodeID, &result.WorkflowVersion, &result.Action, &result.Repository, &result.TargetNumber, &result.RequestHash, &result.Status, &result.ExternalID, &result.ExternalURL, &result.UpdatedAt)
	if err != nil {
		return githubWriteReceiptView{}, errors.New("GITHUB_RECONCILE_RECEIPT_CONFLICT")
	}
	return result, nil
}

func (a *application) githubWriteReconcileHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in githubReconcileInput
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	receipt, err := a.reconcileGithubWriteWithClient(r.Context(), who, r.PathValue("id"), in, safeHTTP())
	if err != nil {
		writeError(w, http.StatusConflict, "GITHUB_RECONCILE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}
