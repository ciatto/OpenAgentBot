package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5"
)

// These receipts are server-owned control records, never planner actions or
// permissions inferred from a worker's prose. Reuse the durable receipt store
// so existing installations require no new table or runtime DDL privileges.
func coordinationContractID(workerID string) string {
	return "coordination_contract_" + digest(workerID)
}

func registerCoordinationContractTx(ctx context.Context, tx pgx.Tx, workspace, child string, parent task) error {
	var rootID string
	err := tx.QueryRow(ctx, `SELECT id FROM bot_tasks
WHERE workspace_id=$1 AND root_id=$2 AND bot_id='ciatto' AND sender_id='' AND depth=0 AND NOT is_callback
ORDER BY created_at LIMIT 1`, workspace, parent.RootID).Scan(&rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // Legacy/nested chains retain their synthesis-only return path.
	}
	if err != nil {
		return err
	}
	evidence, _ := json.Marshal(map[string]string{"parent_task_id": parent.ID, "objective_task_id": rootID})
	_, err = tx.Exec(ctx, `INSERT INTO bot_action_receipts
(workspace_id,id,task_id,bot_id,step,action,status,summary,request_hash,evidence)
VALUES($1,$2,$3,'ciatto',-2,'coordination_contract','succeeded',$4,$5,$6)`,
		workspace, coordinationContractID(child), child, "Retorno autorizado para revisão pelo coordenador; tarefa de origem: "+rootID, digest("coordination-contract\x00"+child), evidence)
	return err
}

// A review is ordinary, budgeted work with the original owner's session.
// Reserved callbacks remain action-free and serve as the finite fallback at
// depth/queue/chain limits. The workspace lock makes this decision replay-safe.
func (a *application) deliverCoordinationReview(ctx context.Context, t task, worker Bot, recipient Bot, handoff string) (bool, error) {
	if t.Callback || recipient.ID != "ciatto" || t.SenderID != "ciatto" {
		return false, nil
	}
	// Resolve the root owner's session before taking a pooled transaction.
	// Concurrent returns must not fill the pool with workspace-lock waiters
	// while its owner needs another connection for session/membership reads.
	authRoot := task{Workspace: t.Workspace}
	err := a.db.pool.QueryRow(ctx, `SELECT o.id,o.session_id
FROM bot_action_receipts r
JOIN bot_tasks w ON w.workspace_id=r.workspace_id AND w.id=r.task_id
JOIN bot_tasks o ON o.workspace_id=r.workspace_id AND o.id=r.evidence->>'objective_task_id'
WHERE r.workspace_id=$1 AND r.id=$2 AND r.task_id=$3 AND r.action='coordination_contract' AND r.status='succeeded'
AND w.bot_id=$4 AND w.root_id=$5 AND w.depth=$6 AND w.channel_id=$7 AND NOT w.is_callback AND w.sender_id='ciatto'
AND o.bot_id='ciatto' AND o.depth=0 AND o.sender_id='' AND NOT o.is_callback AND o.root_id=w.root_id`,
		t.Workspace, coordinationContractID(t.ID), t.ID, worker.ID, t.RootID, t.Depth, t.Channel).Scan(&authRoot.ID, &authRoot.Session)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	owner, err := a.actorForTaskSession(ctx, authRoot)
	if err != nil || owner.role != "owner" {
		return true, errActionDenied
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", t.Workspace); err != nil {
		return false, err
	}
	var parent, root task
	parent.Workspace, root.Workspace = t.Workspace, t.Workspace
	var parentStatus, rootStatus string
	var rawBudget []byte
	err = tx.QueryRow(ctx, `SELECT p.id,p.session_id,p.status,o.id,o.session_id,o.status,w.execution_budget
FROM bot_action_receipts r
JOIN bot_tasks w ON w.workspace_id=r.workspace_id AND w.id=r.task_id
JOIN bot_tasks p ON p.workspace_id=r.workspace_id AND p.id=r.evidence->>'parent_task_id'
JOIN bot_tasks o ON o.workspace_id=r.workspace_id AND o.id=r.evidence->>'objective_task_id'
WHERE r.workspace_id=$1 AND r.id=$2 AND r.task_id=$3 AND r.action='coordination_contract' AND r.status='succeeded'
AND w.bot_id=$4 AND w.root_id=$5 AND w.depth=$6 AND w.channel_id=$7 AND NOT w.is_callback AND w.sender_id='ciatto'
AND p.bot_id='ciatto' AND NOT p.is_callback AND p.root_id=w.root_id AND p.channel_id=w.channel_id
AND o.bot_id='ciatto' AND o.depth=0 AND o.sender_id='' AND NOT o.is_callback AND o.root_id=w.root_id
FOR SHARE OF w,p,o`,
		t.Workspace, coordinationContractID(t.ID), t.ID, worker.ID, t.RootID, t.Depth, t.Channel).
		Scan(&parent.ID, &parent.Session, &parentStatus, &root.ID, &root.Session, &rootStatus, &rawBudget)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if root.ID != authRoot.ID || !bytes.Equal(root.Session, authRoot.Session) {
		return true, errActionDenied
	}
	// Fence local session revocation/expiry inside the admission transaction;
	// Core validation and refresh were already performed without holding it.
	if err = lockLiveSessionTx(ctx, tx, owner.session); err != nil {
		return true, err
	}
	var role string
	if err = tx.QueryRow(ctx, `SELECT role FROM bot_workspace_members WHERE workspace_id=$1 AND subject=$2 AND issuer=$3 AND status='active' FOR SHARE`,
		t.Workspace, owner.subject, a.cfg.coreIssuer).Scan(&role); err != nil || role != "owner" {
		return true, errActionDenied
	}
	if (parentStatus != "running" && parentStatus != "succeeded") || (rootStatus != "running" && rootStatus != "succeeded") {
		return true, errActionDenied
	}
	var existing string
	err = tx.QueryRow(ctx, `SELECT id FROM bot_tasks WHERE workspace_id=$1 AND request_key=$2
AND bot_id='ciatto' AND root_id=$3`, t.Workspace, t.ID+":result:"+recipient.ID+":0", t.RootID).Scan(&existing)
	if err == nil {
		return true, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return true, err
	}
	var budget executionBudget
	_ = json.Unmarshal(rawBudget, &budget)
	budget = normalizeExecutionBudget(budget)
	var chainCount, queuedCount int
	if err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE root_id=$2),count(*) FILTER(WHERE status IN ('queued','running'))
FROM bot_tasks WHERE workspace_id=$1 AND NOT is_callback`, t.Workspace, t.RootID).Scan(&chainCount, &queuedCount); err != nil {
		return true, err
	}
	callback := t.Depth >= maxTaskDepth || chainCount >= 12 || queuedCount >= 12
	sender := ""
	if callback {
		sender = worker.ID
	}
	ids, err := a.enqueueTxWithOptions(ctx, tx, owner, t.Channel, handoff, sender, []Bot{recipient}, t.ID+":result:"+recipient.ID,
		t.RootID, t.Depth+1, enqueueOptions{Callback: callback, Internal: true, Budget: &budget})
	if err != nil {
		return true, err
	}
	// Enqueue can return an existing callback after capacity changes. Inspect the
	// persisted decision, rather than changing its mode or emitting a second task.
	var actualCallback bool
	if err = tx.QueryRow(ctx, "SELECT is_callback FROM bot_tasks WHERE workspace_id=$1 AND id=$2", t.Workspace, ids[0]).Scan(&actualCallback); err != nil {
		return true, err
	}
	if !actualCallback {
		evidence, _ := json.Marshal(map[string]string{"parent_task_id": parent.ID, "objective_task_id": root.ID, "worker_task_id": t.ID})
		_, err = tx.Exec(ctx, `INSERT INTO bot_action_receipts
(workspace_id,id,task_id,bot_id,step,action,status,summary,request_hash,evidence)
VALUES($1,$2,$3,'ciatto',-2,'coordination_resume','succeeded',$4,$5,$6)
ON CONFLICT(workspace_id,id) DO NOTHING`, t.Workspace, "coordination_resume_"+digest(t.ID), ids[0],
			fmt.Sprintf("Revisão da entrega de @%s; worker_task_id=%s; objetivo original=%s. Avalie e delegue somente o próximo passo necessário.", worker.Nickname, t.ID, root.ID), digest("coordination-resume\x00"+t.ID), evidence)
		if err != nil {
			return true, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id)
SELECT $1,$2,'agent.coordination.resumed',$3 WHERE NOT EXISTS
(SELECT 1 FROM bot_audit WHERE workspace_id=$1 AND resource_id=$3 AND action='agent.coordination.resumed')`, t.Workspace, owner.subject, ids[0]); err != nil {
			return true, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return true, err
	}
	log.Printf("ciatto-bot coordination-return worker_task_id=%s review_task_id=%s callback_only=%t", t.ID, ids[0], actualCallback)
	return true, nil
}

func (a *application) coordinationReviewObjective(ctx context.Context, t task) (string, error) {
	if t.BotID != "ciatto" || t.Callback {
		return "", nil
	}
	var objective, rootID string
	err := a.db.pool.QueryRow(ctx, `SELECT o.input,o.id FROM bot_action_receipts r
JOIN bot_tasks o ON o.workspace_id=r.workspace_id AND o.id=r.evidence->>'objective_task_id'
WHERE r.workspace_id=$1 AND r.task_id=$2 AND r.action='coordination_resume' AND r.status='succeeded'
AND o.bot_id='ciatto' AND o.depth=0 AND o.sender_id='' AND NOT o.is_callback AND o.root_id=$3`, t.Workspace, t.ID, t.RootID).Scan(&objective, &rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	receipts, err := a.receiptContext(ctx, task{ID: rootID, Workspace: t.Workspace})
	if err != nil {
		return "", err
	}
	rows, err := a.db.pool.Query(ctx, `SELECT id,bot_id,status,outcome,result_summary,input,depth
FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2 AND NOT is_callback ORDER BY depth,created_at LIMIT 12`, t.Workspace, t.RootID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var chain strings.Builder
	for rows.Next() {
		var id, bot, status, outcome, summary, input string
		var depth int
		if err = rows.Scan(&id, &bot, &status, &outcome, &summary, &input, &depth); err != nil {
			return "", err
		}
		if depth == 0 || bot == "ciatto" {
			input = "Revisão/coordenação do objetivo original"
		}
		entry, _ := json.Marshal(map[string]any{"task_id": id, "bot_id": bot, "status": status, "outcome": outcome, "summary": truncateUTF8Prefix(summary, 500), "objective": truncateUTF8Prefix(input, 1000)})
		chain.Write(entry)
		chain.WriteByte('\n')
	}
	return objective + "\nEVIDÊNCIAS DAS ETAPAS JÁ EXECUTADAS NA TAREFA ORIGINAL (não repetir):\n" + receipts +
		"\nESTADO PERSISTIDO DA CADEIA (workspace_database; enfileirado não é concluído):\n" + chain.String(), rows.Err()
}
