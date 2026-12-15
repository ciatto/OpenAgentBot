package main

import (
	"context"
	"errors"
	"time"
)

// Include the entire retry family, not only the immediate parent. UNION
// (rather than UNION ALL) also terminates if damaged data contains a cycle.
const githubWriteFamilySQL = `
WITH RECURSIVE ancestors(id,parent) AS (
 SELECT id,resumed_from_run_id FROM bot_workflow_runs
 WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3
 UNION
 SELECT r.id,r.resumed_from_run_id FROM bot_workflow_runs r JOIN ancestors p ON r.id=p.parent
 WHERE r.workspace_id=$1 AND r.workflow_id=$2
), family(id) AS (
 SELECT id FROM ancestors
 UNION
 SELECT r.id FROM bot_workflow_runs r JOIN family f ON r.resumed_from_run_id=f.id
 WHERE r.workspace_id=$1 AND r.workflow_id=$2
)
`

func (a *application) githubWriteRecoveryAllowed(ctx context.Context, ws, wfID, runID string) error {
	var blocked bool
	err := a.db.pool.QueryRow(ctx, githubWriteFamilySQL+`
 SELECT EXISTS(SELECT 1 FROM bot_workflow_github_writes w
 JOIN family f ON f.id=w.approval_run_id
 WHERE w.workspace_id=$1 AND w.workflow_id=$2 AND w.status IN ('approved','executing','unknown'))`, ws, wfID, runID).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return errors.New("GITHUB_WRITE_RECOVERY_BLOCKED: existe uma aprovação ou execução GitHub ainda não resolvida; consulte o recibo antes de retomar")
	}
	return nil
}

type githubWriteReceiptView struct {
	ApprovalRunID   string    `json:"approval_run_id"`
	NodeID          string    `json:"node_id"`
	WorkflowVersion int       `json:"workflow_version"`
	Action          string    `json:"action"`
	Repository      string    `json:"repository"`
	TargetNumber    int       `json:"target_number,omitempty"`
	RequestHash     string    `json:"request_hash"`
	Status          string    `json:"status"`
	ExternalID      string    `json:"external_id,omitempty"`
	ExternalURL     string    `json:"external_url,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (a *application) githubWriteReceipts(ctx context.Context, ws, wfID string) ([]githubWriteReceiptView, error) {
	rows, err := a.db.pool.Query(ctx, `
 SELECT approval_run_id,node_id,workflow_version,action,repo,target_number,request_hash,status,external_id,external_url,updated_at
 FROM bot_workflow_github_writes WHERE workspace_id=$1 AND workflow_id=$2
 ORDER BY updated_at DESC,approval_run_id,node_id LIMIT 100`, ws, wfID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []githubWriteReceiptView{}
	for rows.Next() {
		var r githubWriteReceiptView
		if err = rows.Scan(&r.ApprovalRunID, &r.NodeID, &r.WorkflowVersion, &r.Action, &r.Repository, &r.TargetNumber, &r.RequestHash, &r.Status, &r.ExternalID, &r.ExternalURL, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
