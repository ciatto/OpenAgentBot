package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func delegationBudgetFixture(t *testing.T, limit int) (*application, actor, task, Bot, Bot) {
	t.Helper()
	a := testDB(t)
	who := testActor(t, a)
	ctx := context.Background()
	parent, err := a.saveBot(ctx, who, Bot{Name: "Coordinator", Nickname: "coordinator", Role: "Coordenação"})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := a.saveBot(ctx, who, Bot{Name: "Researcher", Nickname: "researcher", Role: "Pesquisa", Capabilities: []string{"Pesquisa"}})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, parent.ID, "Investigue o mercado", "", []Bot{parent}, "budget-parent-request", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	var root string
	if err = a.db.pool.QueryRow(ctx, "SELECT root_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, ids[0]).Scan(&root); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(executionBudget{MaxSteps: 8, MaxDelegations: limit, MaxToolFailures: 2})
	if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET execution_budget=$3,status='running',revision=1,lease_until=now()+interval '5 minutes' WHERE workspace_id=$1 AND id=$2", who.workspace, ids[0], raw); err != nil {
		t.Fatal(err)
	}
	taskRow := task{ID: ids[0], Workspace: who.workspace, Channel: parent.ID, BotID: parent.ID, Input: "Investigue o mercado", RootID: root, Revision: 1}
	return a, who, taskRow, parent, worker
}

func delegateBudgetAction(worker Bot, step int) action {
	return action{Action: "delegate", Target: worker.ID, Task: fmt.Sprintf("Investigue a fonte número %d", step)}
}

func countBudgetChildren(t *testing.T, a *application, who actor, parent task) int {
	t.Helper()
	var count int
	if err := a.db.pool.QueryRow(context.Background(), "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2 AND id<>$3", who.workspace, parent.RootID, parent.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestDelegationBudgetZeroPreventsChildCreation(t *testing.T) {
	a, who, parent, bot, worker := delegationBudgetFixture(t, 0)
	_, err := a.performActionV2(context.Background(), who, parent, bot, delegateBudgetAction(worker, 0), 0)
	if !errors.Is(err, errDelegationBudgetExhausted) {
		t.Errorf("zero budget error=%v, want budget exhausted", err)
	}
	if got := countBudgetChildren(t, a, who, parent); got != 0 {
		t.Fatalf("created %d children with zero budget", got)
	}
}

func TestDelegationBudgetPersistsAcrossReplayAndResume(t *testing.T) {
	a, who, parent, bot, worker := delegationBudgetFixture(t, 1)
	ctx := context.Background()
	act := delegateBudgetAction(worker, 0)
	first, err := a.performActionV2(ctx, who, parent, bot, act, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Receipt may not have been recorded when a response is lost: count admitted children.
	second, err := a.performActionV2(ctx, who, parent, bot, act, 0)
	if err != nil {
		t.Fatalf("idempotent replay at budget limit failed: %v", err)
	}
	one, _ := json.Marshal(first)
	two, _ := json.Marshal(second)
	if string(one) != string(two) {
		t.Fatalf("replay changed result: %s != %s", one, two)
	}
	if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='succeeded' WHERE workspace_id=$1 AND root_id=$2 AND id<>$3", who.workspace, parent.RootID, parent.ID); err != nil {
		t.Fatal(err)
	}
	// A new runtime object and completed children must not reset a persisted task's budget.
	resumed := &application{db: a.db}
	if _, err = resumed.performActionV2(ctx, who, parent, bot, delegateBudgetAction(worker, 1), 1); !errors.Is(err, errDelegationBudgetExhausted) {
		t.Errorf("resumed budget error=%v, want budget exhausted", err)
	}
	if got := countBudgetChildren(t, a, who, parent); got != 1 {
		t.Fatalf("child count=%d, want 1", got)
	}
}

func TestDelegationBudgetSerializesConcurrentAdmission(t *testing.T) {
	a, who, parent, bot, worker := delegationBudgetFixture(t, 1)
	const attempts = 5
	results := make(chan error, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(step int) {
			defer wg.Done()
			_, err := a.performActionV2(context.Background(), who, parent, bot, delegateBudgetAction(worker, step), step)
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, errDelegationBudgetExhausted) {
			t.Errorf("unexpected concurrent admission error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful admissions=%d, want 1", successes)
	}
	if got := countBudgetChildren(t, a, who, parent); got != 1 {
		t.Fatalf("created %d children, want 1", got)
	}
}

func TestDelegationBudgetRejectsStaleExecution(t *testing.T) {
	for _, scenario := range []string{"revision", "cancelled", "expired_lease"} {
		t.Run(scenario, func(t *testing.T) {
			a, who, parent, bot, worker := delegationBudgetFixture(t, 1)
			ctx := context.Background()
			switch scenario {
			case "revision":
				parent.Revision++
			case "cancelled":
				if _, err := a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled' WHERE workspace_id=$1 AND id=$2", who.workspace, parent.ID); err != nil {
					t.Fatal(err)
				}
			case "expired_lease":
				if _, err := a.db.pool.Exec(ctx, "UPDATE bot_tasks SET lease_until=now()-interval '1 minute' WHERE workspace_id=$1 AND id=$2", who.workspace, parent.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.performActionV2(ctx, who, parent, bot, delegateBudgetAction(worker, 0), 0); !errors.Is(err, errConflict) {
				t.Fatalf("stale admission error=%v, want conflict", err)
			}
			if got := countBudgetChildren(t, a, who, parent); got != 0 {
				t.Fatalf("stale executor created %d children", got)
			}
		})
	}
}

func TestCancelSerializesWithDelegationAdmissionAndCancelsAdmittedChild(t *testing.T) {
	a, who, parent, _, worker := delegationBudgetFixture(t, 1)
	ctx := context.Background()
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); err != nil {
		t.Fatal(err)
	}
	if err = checkDelegationBudgetTx(ctx, tx, who.workspace, parent, 1); err != nil {
		t.Fatal(err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest("POST", "/api/tasks/"+parent.ID+"/cancel", nil)
		req.SetPathValue("id", parent.ID)
		res := httptest.NewRecorder()
		a.cancelHTTP(res, req, who)
		done <- res
	}()
	// Give cancellation a chance to reach its first database lock. It must wait
	// behind the workspace admission lock instead of locking the parent first.
	time.Sleep(100 * time.Millisecond)
	select {
	case res := <-done:
		t.Fatalf("cancel bypassed admission serialization: status=%d body=%s", res.Code, res.Body.String())
	default:
	}

	ids, err := a.enqueueTxWithOptions(ctx, tx, who, parent.Channel, "delegated work", parent.BotID,
		[]Bot{worker}, parent.ID+":delegate:0", parent.RootID, parent.Depth+1,
		enqueueOptions{Delegation: &parent})
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.Code != 200 {
		t.Fatalf("cancel failed: status=%d body=%s", res.Code, res.Body.String())
	}
	for _, id := range append([]string{parent.ID}, ids...) {
		var status string
		if err = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "cancelled" {
			t.Fatalf("task %s status=%s, want cancelled", id, status)
		}
	}
}
