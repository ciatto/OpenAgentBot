package main

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const maxWorkerReportBytes = 64000

func workerReportReceiptID(taskID string) string {
	return "worker_report_" + digest(taskID)
}

func (a *application) persistWorkerReport(ctx context.Context, t task, workerID, report string, verification taskVerification) (string, error) {
	if strings.TrimSpace(report) == "" || len(report) > maxWorkerReportBytes || !utf8.ValidString(report) {
		return "", errInvalid
	}
	if _, ok := presentationSafe(report); !ok {
		return "", errInvalid
	}

	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var taskBot string
	if err = tx.QueryRow(ctx, "SELECT bot_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2 FOR UPDATE", t.Workspace, t.ID).Scan(&taskBot); err != nil {
		return "", err
	}
	if workerID == "" || taskBot != workerID || (t.BotID != "" && t.BotID != workerID) {
		return "", errInvalid
	}

	reportHash := digest(report)
	evidence, _ := json.Marshal(map[string]any{
		"kind": "worker_report", "task_id": t.ID, "report": report,
		"outcome": verification.Outcome, "summary": verification.Summary,
	})
	id := workerReportReceiptID(t.ID)
	_, err = tx.Exec(ctx, `
INSERT INTO bot_action_receipts(workspace_id,id,task_id,bot_id,step,action,status,summary,request_hash,evidence)
VALUES($1,$2,$3,$4,-1,'agent_report','succeeded',$5,$6,$7)
ON CONFLICT (workspace_id,id) DO NOTHING`,
		t.Workspace, id, t.ID, workerID, truncateUTF8Prefix(strings.TrimSpace(verification.Summary), 1000), reportHash, evidence)
	if err != nil {
		return "", err
	}
	var storedHash, storedReport string
	if err = tx.QueryRow(ctx, `
SELECT request_hash,COALESCE(evidence->>'report','') FROM bot_action_receipts
WHERE workspace_id=$1 AND id=$2 AND task_id=$3 AND bot_id=$4 AND action='agent_report'`,
		t.Workspace, id, t.ID, workerID).Scan(&storedHash, &storedReport); err != nil {
		return "", err
	}
	if storedHash != reportHash || storedReport != report {
		return "", errConflict
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	return storedReport, nil
}

func (a *application) loadWorkerReport(ctx context.Context, t task) (string, error) {
	var report string
	err := a.db.pool.QueryRow(ctx, `
SELECT COALESCE(evidence->>'report','') FROM bot_action_receipts
WHERE workspace_id=$1 AND id=$2 AND task_id=$3 AND action='agent_report'`,
		t.Workspace, workerReportReceiptID(t.ID), t.ID).Scan(&report)
	return report, err
}
