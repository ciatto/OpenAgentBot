package main

import (
	"context"
	"strings"
	"testing"
)

func TestSuccessfulHandoffReplayKeepsStableFingerprint(t *testing.T) {
	a := testDB(t)
	who := testActor(t, a)
	ctx := context.Background()

	coordinator, err := a.saveBot(ctx, who, Bot{Name: "Coordinator", Nickname: "coordinator"})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := a.saveBot(ctx, who, Bot{Name: "Worker", Nickname: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := a.saveBot(ctx, who, Bot{Name: "Reviewer", Nickname: "reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, coordinator.ID, "compile the verified result", coordinator.ID, []Bot{worker}, "handoff-replay-worker", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	workerTask := task{
		ID:        ids[0],
		Workspace: who.workspace,
		Channel:   coordinator.ID,
		BotID:     worker.ID,
		SenderID:  coordinator.ID,
		Input:     "compile the verified result",
	}
	if err := a.db.pool.QueryRow(ctx,
		"SELECT root_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2",
		who.workspace, workerTask.ID,
	).Scan(&workerTask.RootID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.enqueue(ctx, who, coordinator.ID, "independent pending work", coordinator.ID, []Bot{reviewer}, "handoff-replay-sibling", workerTask.RootID, 1, false); err != nil {
		t.Fatal(err)
	}

	report := "verified worker report"
	verification := taskVerification{Outcome: "completed", Summary: "verified once"}
	if err := a.deliverSuccessfulHandoff(ctx, who, workerTask, worker, []Bot{worker, coordinator}, report, verification); err != nil {
		t.Fatalf("first handoff failed: %v", err)
	}

	requestKey := workerTask.ID + ":result:" + coordinator.ID + ":0"
	var firstID, firstInput string
	if err := a.db.pool.QueryRow(ctx,
		"SELECT id,input FROM bot_tasks WHERE workspace_id=$1 AND request_key=$2",
		who.workspace, requestKey,
	).Scan(&firstID, &firstInput); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(firstInput, "pending_chain_tasks=1") {
		t.Fatalf("unexpected initial pending count: %q", firstInput)
	}

	if err := a.deliverSuccessfulHandoff(ctx, who, workerTask, worker, []Bot{worker, coordinator}, report, verification); err != nil {
		t.Fatalf("idempotent handoff replay failed: %v", err)
	}

	var count int
	var replayID, replayInput string
	if err := a.db.pool.QueryRow(ctx, `
SELECT count(*),min(id),min(input)
FROM bot_tasks
WHERE workspace_id=$1 AND request_key=$2
`, who.workspace, requestKey).Scan(&count, &replayID, &replayInput); err != nil {
		t.Fatal(err)
	}
	if count != 1 || replayID != firstID {
		t.Fatalf("handoff replay duplicated task: count=%d first=%s replay=%s", count, firstID, replayID)
	}
	if replayInput != firstInput {
		t.Fatal("handoff replay changed the persisted callback payload")
	}
}
