package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// persistFailureNotice is an internal, local-only fallback after a failed
// handoff. A committed terminal task supplies the identity and result. It does
// not resolve a session, acquire permissions, enqueue work, or call tools.
func (a *application) persistFailureNotice(ctx context.Context, expected task) error {
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Match the workspace serialization used by events and enqueue before
	// locking the terminal task. No caller-supplied channel authorizes a write.
	var workspace string
	if err = tx.QueryRow(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE",
		expected.Workspace).Scan(&workspace); errors.Is(err, pgx.ErrNoRows) {
		return errConflict
	} else if err != nil {
		return err
	}

	var actual task
	err = tx.QueryRow(ctx, `
SELECT t.id,t.workspace_id,t.channel_id,t.bot_id,t.sender_id,t.root_id,t.depth,
       t.revision,t.is_callback,t.status,t.outcome,t.error_code
FROM bot_tasks t
WHERE t.workspace_id=$1 AND t.id=$2
  AND t.status IN ('failed','interrupted') AND t.outcome='failed'
  AND t.completed_at IS NOT NULL AND t.lease_until IS NULL
  AND EXISTS (SELECT 1 FROM bots b WHERE b.workspace_id=t.workspace_id AND b.id=t.bot_id)
  AND (EXISTS (SELECT 1 FROM bots b WHERE b.workspace_id=t.workspace_id AND b.id=t.channel_id)
       OR EXISTS (SELECT 1 FROM bot_groups g WHERE g.workspace_id=t.workspace_id AND g.id=t.channel_id))
FOR UPDATE OF t`, expected.Workspace, expected.ID).Scan(
		&actual.ID, &actual.Workspace, &actual.Channel, &actual.BotID, &actual.SenderID,
		&actual.RootID, &actual.Depth, &actual.Revision, &actual.Callback,
		&actual.Status, &actual.Outcome, &actual.Error,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return errConflict
	}
	if err != nil {
		return err
	}
	if actual.Revision != expected.Revision || actual.Channel != expected.Channel ||
		actual.BotID != expected.BotID || actual.SenderID != expected.SenderID ||
		actual.RootID != expected.RootID || actual.Depth != expected.Depth ||
		actual.Callback != expected.Callback {
		return errConflict
	}

	// Keep the human message fixed: summaries, model reports, names, receipts,
	// session errors and provider responses may contain secrets or instructions.
	content := "Uma etapa da tarefa falhou antes de concluir e o agente não conseguiu repassar o resultado ao coordenador. O trabalho já registrado foi preservado; nenhuma ação externa será repetida automaticamente."
	if actual.Status == "interrupted" || actual.Error == "INTERRUPTED" || actual.Error == "WORKER_INTERRUPTED" {
		content = "Uma etapa da tarefa foi interrompida antes de concluir e o agente não conseguiu repassar o resultado ao coordenador. O trabalho já registrado foi preservado; nenhuma ação externa será repetida automaticamente."
	}
	resultKey := fmt.Sprintf("failure-notice\x00%s\x00%s\x00%d\x00%s\x00%s\x00%s",
		actual.Workspace, actual.ID, actual.Revision, actual.Status, actual.Outcome, actual.Error)
	m := Message{
		ID: "msg_failure_" + digest(resultKey)[:40], Channel: actual.Channel,
		SenderID: actual.BotID, Name: "Sistema", Role: "system",
		Content: content, Status: "error", TaskID: actual.ID, At: time.Now().UTC(),
	}
	err = tx.QueryRow(ctx, `
INSERT INTO bot_messages(id,workspace_id,channel_id,sender_id,sender_name,role,content,status,task_id,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
ON CONFLICT(workspace_id,id) DO NOTHING RETURNING seq`,
		m.ID, actual.Workspace, m.Channel, m.SenderID, m.Name, m.Role, m.Content, m.Status, m.TaskID, m.At,
	).Scan(&m.Seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = emit(ctx, tx, actual.Workspace, actual.Channel, "message", m); err != nil {
		return err
	}
	if actual.Status == "interrupted" && actual.Error == "WORKER_INTERRUPTED" {
		if err = emit(ctx, tx, actual.Workspace, actual.Channel, "workspace", map[string]any{
			"task_id": actual.ID, "status": actual.Status, "outcome": actual.Outcome,
			"error_code": actual.Error,
		}); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `
INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision)
VALUES($1,$2,'agent.failure.notified',$3,$4)`,
		actual.Workspace, actual.BotID, actual.ID, actual.Revision); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
