package main

import (
	"context"
	"encoding/base64"
	"os"
	"testing"
)

func TestExpiredLeaseSweepMakesInterruptedWorkerVisible(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	worker := failedWorkerFixture(t, a)
	originalRevision := worker.Revision

	if _, err := a.db.pool.Exec(ctx,
		"UPDATE bot_tasks SET lease_until=now()-interval '1 minute' WHERE workspace_id=$1 AND id=$2",
		worker.Workspace, worker.ID,
	); err != nil {
		t.Fatal(err)
	}

	results := make(chan error, 8)
	for i := 0; i < cap(results); i++ {
		go func() { results <- a.sweepExpiredTaskLeases(ctx) }()
	}
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	assertFailureVisibilityCounts(t, a, worker, 1)
	var status, outcome, errorCode string
	var revision int64
	var leaseCleared bool
	if err := a.db.pool.QueryRow(ctx, `
SELECT status,outcome,error_code,revision,lease_until IS NULL
FROM bot_tasks WHERE workspace_id=$1 AND id=$2
`, worker.Workspace, worker.ID).Scan(&status, &outcome, &errorCode, &revision, &leaseCleared); err != nil {
		t.Fatal(err)
	}
	if status != "interrupted" || outcome != "failed" || errorCode != "WORKER_INTERRUPTED" ||
		revision != originalRevision+1 || !leaseCleared {
		t.Fatalf("terminal state mismatch: status=%s outcome=%s code=%s revision=%d lease_cleared=%v",
			status, outcome, errorCode, revision, leaseCleared)
	}
	var terminalEvents int
	if err := a.db.pool.QueryRow(ctx, `
SELECT count(*) FROM bot_events
WHERE workspace_id=$1 AND event_type='workspace'
  AND data->>'task_id'=$2 AND data->>'status'='interrupted'
`, worker.Workspace, worker.ID).Scan(&terminalEvents); err != nil {
		t.Fatal(err)
	}
	if terminalEvents != 1 {
		t.Fatalf("terminal events=%d want 1", terminalEvents)
	}

	if err := a.sweepExpiredTaskLeases(ctx); err != nil {
		t.Fatal(err)
	}
	assertFailureVisibilityCounts(t, a, worker, 1)
	if err := a.db.pool.QueryRow(ctx, `
SELECT count(*) FROM bot_events
WHERE workspace_id=$1 AND event_type='workspace'
  AND data->>'task_id'=$2 AND data->>'status'='interrupted'
`, worker.Workspace, worker.ID).Scan(&terminalEvents); err != nil {
		t.Fatal(err)
	}
	if terminalEvents != 1 {
		t.Fatalf("replay duplicated terminal event: %d", terminalEvents)
	}

	tag, err := a.db.pool.Exec(ctx,
		"UPDATE bot_tasks SET status='succeeded' WHERE workspace_id=$1 AND id=$2 AND revision=$3 AND status='running'",
		worker.Workspace, worker.ID, originalRevision,
	)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() != 0 {
		t.Fatal("stale worker finalized after losing its lease")
	}
}

func TestExpiredLeaseSweepRecoversNoticeAfterRestartWindow(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	worker := failedWorkerFixture(t, a)
	if _, err := a.db.pool.Exec(ctx, `
UPDATE bot_tasks
SET status='interrupted',outcome='failed',result_summary=$3,
    error_code='WORKER_INTERRUPTED',completed_at=now(),lease_until=NULL,
    revision=revision+1
WHERE workspace_id=$1 AND id=$2
`, worker.Workspace, worker.ID, interruptedWorkerSummary); err != nil {
		t.Fatal(err)
	}
	assertFailureVisibilityCounts(t, a, worker, 0)
	if err := a.sweepExpiredTaskLeases(ctx); err != nil {
		t.Fatal(err)
	}
	assertFailureVisibilityCounts(t, a, worker, 1)
}

func TestExpiredLeaseSweepRecoversAcrossApplicationRestarts(t *testing.T) {
	url := os.Getenv("CIATTO_BOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated PostgreSQL required")
	}
	t.Setenv("AUTO_MIGRATE", "true")
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	open := func() *application {
		t.Helper()
		db, err := openDB(context.Background(), config{databaseURL: url, encryptionKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return &application{db: db}
	}

	ctx := context.Background()
	beforeCrash := open()
	worker := failedWorkerFixture(t, beforeCrash)
	if _, err := beforeCrash.db.pool.Exec(ctx, `
UPDATE bot_tasks
SET status='interrupted',outcome='failed',result_summary=$3,
    error_code='WORKER_INTERRUPTED',completed_at=now(),lease_until=NULL,
    revision=revision+1
WHERE workspace_id=$1 AND id=$2
`, worker.Workspace, worker.ID, interruptedWorkerSummary); err != nil {
		t.Fatal(err)
	}
	beforeCrash.db.pool.Close()

	afterRestart := open()
	if err := afterRestart.sweepExpiredTaskLeases(ctx); err != nil {
		t.Fatal(err)
	}
	assertFailureVisibilityCounts(t, afterRestart, worker, 1)
	afterRestart.db.pool.Close()

	afterSecondRestart := open()
	t.Cleanup(afterSecondRestart.db.pool.Close)
	if err := afterSecondRestart.sweepExpiredTaskLeases(ctx); err != nil {
		t.Fatal(err)
	}
	assertFailureVisibilityCounts(t, afterSecondRestart, worker, 1)

	var tasks, receipts int
	if err := afterSecondRestart.db.pool.QueryRow(ctx,
		"SELECT count(*) FROM bot_tasks WHERE workspace_id=$1", worker.Workspace,
	).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if err := afterSecondRestart.db.pool.QueryRow(ctx,
		"SELECT count(*) FROM bot_action_receipts WHERE workspace_id=$1", worker.Workspace,
	).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if tasks != 1 || receipts != 0 {
		t.Fatalf("restart recovery replayed work: tasks=%d receipts=%d", tasks, receipts)
	}
}
