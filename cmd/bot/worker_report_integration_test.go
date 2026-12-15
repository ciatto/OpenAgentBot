package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestWorkerReportPersistsCompleteAndReplayIsImmutable(t *testing.T) {
	a, who, parent, coordinator, worker := delegationBudgetFixture(t, 1)
	ctx := context.Background()
	report := strings.Repeat("evidência completa 🧪 ", 1800)
	verification := taskVerification{Outcome: "completed", Summary: "relatório verificado"}

	stored, err := a.persistWorkerReport(ctx, parent, coordinator.ID, report, verification)
	if err != nil || stored != report {
		t.Fatalf("persist complete report: bytes=%d err=%v", len(stored), err)
	}
	replayed, err := a.persistWorkerReport(ctx, parent, coordinator.ID, report, verification)
	if err != nil || replayed != report {
		t.Fatalf("idempotent replay failed: %v", err)
	}
	if _, err = a.persistWorkerReport(ctx, parent, coordinator.ID, report+"alterado", verification); !errors.Is(err, errConflict) {
		t.Fatalf("changed replay error=%v, want conflict", err)
	}
	var receipts int
	if err = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 AND action='agent_report'", who.workspace, parent.ID).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if receipts != 1 {
		t.Fatalf("report receipts=%d, want 1", receipts)
	}

	prompt := a.teamHandoffPromptV2(ctx, parent, coordinator, "stale caller report", verification)
	if strings.Contains(prompt, "stale caller report") || !strings.Contains(prompt, "evidência completa") {
		t.Fatal("handoff did not prefer persisted authoritative report")
	}
	if len(prompt) > maxTaskInputBytes {
		t.Fatalf("bounded callback payload=%d", len(prompt))
	}
	loaded, err := a.loadWorkerReport(ctx, parent)
	if err != nil || loaded != report {
		t.Fatalf("full report recovery failed: bytes=%d err=%v", len(loaded), err)
	}

	other := testActor(t, a)
	if _, err = a.loadWorkerReport(ctx, task{ID: parent.ID, Workspace: other.workspace}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cross-workspace report read error=%v, want no rows", err)
	}
	_ = worker
}

func TestDeliverSuccessfulHandoffPersistsReportBeforeCallback(t *testing.T) {
	a, who, _, coordinator, worker := delegationBudgetFixture(t, 1)
	ctx := context.Background()
	ids, err := a.enqueue(ctx, who, coordinator.ID, "produza o relatório", coordinator.ID, []Bot{worker}, "worker-report-delivery", "", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	workerTask := task{ID: ids[0], Workspace: who.workspace, Channel: coordinator.ID, BotID: worker.ID, SenderID: coordinator.ID, Input: "produza o relatório", Depth: 1}
	if err = a.db.pool.QueryRow(ctx, "SELECT root_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, workerTask.ID).Scan(&workerTask.RootID); err != nil {
		t.Fatal(err)
	}
	report := "resultado final completo e verificável"
	verification := taskVerification{Outcome: "completed", Summary: "resultado verificado"}
	if err = a.deliverSuccessfulHandoff(ctx, who, workerTask, worker, []Bot{worker, coordinator}, report, verification); err != nil {
		t.Fatal(err)
	}
	loaded, err := a.loadWorkerReport(ctx, workerTask)
	if err != nil || loaded != report {
		t.Fatalf("report was not durable before callback: %q %v", loaded, err)
	}
}
