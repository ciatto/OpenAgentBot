package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func (a *application) nextClaimableWorkspace(ctx context.Context) (string, bool, error) {
	var workspace string
	query := "SELECT q.workspace_id " +
		"FROM bot_tasks q " +
		"WHERE q.status='queued' " +
		"AND (SELECT count(*) FROM bot_tasks r WHERE r.workspace_id=q.workspace_id AND r.status='running') < $1 " +
		"GROUP BY q.workspace_id " +
		"ORDER BY (SELECT count(*) FROM bot_tasks r WHERE r.workspace_id=q.workspace_id AND r.status='running'), min(q.created_at) " +
		"LIMIT 1"
	err := a.db.pool.QueryRow(ctx, query, a.workspaceConcurrency()).Scan(&workspace)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return workspace, true, nil
}

// claimWorkspaceTask serializes admission per workspace with a
// transaction-scoped advisory lock. The running-count check happens again
// after the lock is acquired, so concurrent workers cannot both consume the
// last available slot.
func (a *application) claimWorkspaceTask(ctx context.Context, workspace string) (task, bool, error) {
	var claimed task
	if workspace == "" {
		return claimed, false, nil
	}

	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return claimed, false, err
	}
	defer tx.Rollback(ctx)

	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 8349271))", workspace); err != nil {
		return claimed, false, err
	}

	var running int
	if err = tx.QueryRow(ctx,
		"SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND status='running'",
		workspace,
	).Scan(&running); err != nil {
		return claimed, false, err
	}
	if running >= a.workspaceConcurrency() {
		return claimed, false, nil
	}

	claimSQL := "UPDATE bot_tasks " +
		"SET status='running',lease_until=now()+interval '45 seconds',revision=revision+1 " +
		"WHERE id=(" +
		"SELECT q.id FROM bot_tasks q " +
		"WHERE q.workspace_id=$1 AND q.status='queued' " +
		"ORDER BY q.is_callback DESC,q.created_at FOR UPDATE SKIP LOCKED LIMIT 1" +
		") " +
		"RETURNING id,workspace_id,channel_id,bot_id,sender_id,input,status,session_id,root_id,depth,revision,error_code,is_callback,thread_id,provider_id,model_id,runner_id"
	err = tx.QueryRow(ctx, claimSQL, workspace).Scan(
		&claimed.ID, &claimed.Workspace, &claimed.Channel, &claimed.BotID,
		&claimed.SenderID, &claimed.Input, &claimed.Status, &claimed.Session,
		&claimed.RootID, &claimed.Depth, &claimed.Revision, &claimed.Error, &claimed.Callback,
		&claimed.ThreadID, &claimed.ProviderID, &claimed.ModelID, &claimed.RunnerID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return claimed, false, nil
	}
	if err != nil {
		return claimed, false, err
	}

	if err = tx.Commit(ctx); err != nil {
		return task{}, false, err
	}
	return claimed, true, nil
}

func (a *application) claimNextTask(ctx context.Context) (task, bool, error) {
	workspace, ok, err := a.nextClaimableWorkspace(ctx)
	if err != nil || !ok {
		return task{}, false, err
	}
	return a.claimWorkspaceTask(ctx, workspace)
}
