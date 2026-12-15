package main

import (
	"context"
	"fmt"
)

const interruptedWorkerSummary = "Worker interrompido antes de concluir."

// sweepExpiredTaskLeases commits the terminal result before publishing its
// local-only notice. The terminal row is the durable outbox: a later sweep
// retries any notice whose audit receipt is still absent, including after a
// process restart. It never requeues execution or replays external actions.
func (a *application) sweepExpiredTaskLeases(ctx context.Context) error {
	if _, err := a.db.pool.Exec(ctx, `
WITH expired AS (
  SELECT workspace_id,id
  FROM bot_tasks
  WHERE status='running' AND lease_until<now()
  ORDER BY lease_until ASC
  LIMIT 100
  FOR UPDATE SKIP LOCKED
)
UPDATE bot_tasks AS task
SET status='interrupted',
    outcome='failed',
    result_summary=$1,
    error_code='WORKER_INTERRUPTED',
    completed_at=now(),
    lease_until=NULL,
    revision=task.revision+1
FROM expired
WHERE task.workspace_id=expired.workspace_id AND task.id=expired.id
`, interruptedWorkerSummary); err != nil {
		return err
	}
	return a.reconcileInterruptedTaskNotices(ctx, 100)
}

func (a *application) reconcileInterruptedTaskNotices(ctx context.Context, limit int) error {
	rows, err := a.db.pool.Query(ctx, `
SELECT t.id,t.workspace_id,t.channel_id,t.bot_id,t.sender_id,t.root_id,t.depth,
       t.revision,t.is_callback,t.status,t.outcome,t.error_code
FROM bot_tasks t
WHERE t.status='interrupted' AND t.outcome='failed'
  AND t.error_code='WORKER_INTERRUPTED'
  AND t.completed_at IS NOT NULL AND t.lease_until IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM bot_audit a
    WHERE a.workspace_id=t.workspace_id
      AND a.resource_id=t.id
      AND a.action='agent.failure.notified'
      AND a.revision=t.revision
  )
ORDER BY t.completed_at ASC
LIMIT $1
`, limit)
	if err != nil {
		return err
	}
	defer rows.Close()

	pending := make([]task, 0, limit)
	for rows.Next() {
		var candidate task
		if err = rows.Scan(
			&candidate.ID, &candidate.Workspace, &candidate.Channel,
			&candidate.BotID, &candidate.SenderID, &candidate.RootID,
			&candidate.Depth, &candidate.Revision, &candidate.Callback,
			&candidate.Status, &candidate.Outcome, &candidate.Error,
		); err != nil {
			return err
		}
		pending = append(pending, candidate)
	}
	if err = rows.Err(); err != nil {
		return err
	}

	var firstErr error
	for _, candidate := range pending {
		if noticeErr := a.persistFailureNotice(ctx, candidate); noticeErr != nil && firstErr == nil {
			firstErr = fmt.Errorf("persist interrupted task notice %s: %w", candidate.ID, noticeErr)
		}
	}
	return firstErr
}
