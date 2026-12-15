package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// A worker admitted at a normal work limit must retain a finite, idempotent
// return path. This fixture calls no external model, plugin, or tool.
func TestSuccessfulHandoffReturnsAtNormalWorkLimits(t *testing.T) {
	for _, limit := range []string{"depth", "chain"} {
		t.Run(limit, func(t *testing.T) {
			a, who, parentTask, coordinator, worker := delegationBudgetFixture(t, 1)
			ctx := context.Background()
			depth := 1
			if limit == "depth" {
				depth = maxTaskDepth
			}
			ids, err := a.enqueue(ctx, who, parentTask.Channel, "Fixture worker objective", coordinator.ID,
				[]Bot{worker}, "return-capacity-worker-"+limit, parentTask.RootID, depth, false)
			if err != nil {
				t.Fatalf("worker at permitted limit was not admitted: %v", err)
			}
			child := task{ID: ids[0], Workspace: who.workspace, Channel: parentTask.Channel, BotID: worker.ID,
				SenderID: coordinator.ID, RootID: parentTask.RootID, Depth: depth, Revision: 1}
			if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='running',revision=1,lease_until=now()+interval '5 minutes' WHERE workspace_id=$1 AND id=$2",
				who.workspace, child.ID); err != nil {
				t.Fatal(err)
			}
			if limit == "chain" {
				for i := 0; i < 10; i++ {
					more, enqueueErr := a.enqueue(ctx, who, parentTask.Channel, fmt.Sprintf("Completed fixture sibling %d", i), coordinator.ID,
						[]Bot{worker}, fmt.Sprintf("return-capacity-sibling-%02d", i), parentTask.RootID, 1, false)
					if enqueueErr != nil {
						t.Fatal(enqueueErr)
					}
					if _, enqueueErr = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='succeeded',outcome='completed',completed_at=now() WHERE workspace_id=$1 AND id=$2", who.workspace, more[0]); enqueueErr != nil {
						t.Fatal(enqueueErr)
					}
				}
			}

			var before int
			if err = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2",
				who.workspace, parentTask.RootID).Scan(&before); err != nil {
				t.Fatal(err)
			}
			report := "Fixture-only verified result: inspect-data complete."
			verification := taskVerification{Outcome: "completed", Summary: "Fixture evidence was inspected; no external side effect."}
			if err = a.deliverSuccessfulHandoff(ctx, who, child, worker, []Bot{worker, coordinator}, report, verification); err != nil {
				t.Fatalf("admitted worker lost verified result at %s limit: %v", limit, err)
			}

			requestKey := child.ID + ":result:" + coordinator.ID + ":0"
			var callbacks int
			if err = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND request_key=$2 AND is_callback", who.workspace, requestKey).Scan(&callbacks); err != nil {
				t.Fatal(err)
			}
			if callbacks != 1 {
				t.Fatalf("durable callback count=%d want 1", callbacks)
			}
			if err = a.deliverSuccessfulHandoff(ctx, who, child, worker, []Bot{worker, coordinator}, report, verification); err != nil {
				t.Fatalf("result replay failed: %v", err)
			}
			var after int
			if err = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2", who.workspace, parentTask.RootID).Scan(&after); err != nil {
				t.Fatal(err)
			}
			if after != before+1 {
				t.Fatalf("return was not finite/idempotent: before=%d after=%d", before, after)
			}
		})
	}
}

func TestCallbackReturnLaneIsFiniteAndActionFree(t *testing.T) {
	if !validCallbackEnqueueShape(maxTaskDepth+1, 1, 10, "worker", "chain_1") ||
		!validCallbackEnqueueShape(maxCallbackDepth, 1, 10, "worker", "chain_1") {
		t.Fatal("reserved callback depths should be admitted")
	}
	for _, invalid := range []bool{
		validCallbackEnqueueShape(maxCallbackDepth+1, 1, 10, "worker", "chain_1"),
		validCallbackEnqueueShape(1, 2, 10, "worker", "chain_1"),
		validCallbackEnqueueShape(1, 1, 10, "", "chain_1"),
		validCallbackEnqueueShape(1, 1, 10, "worker", ""),
	} {
		if invalid {
			t.Fatal("invalid callback shape was admitted")
		}
	}
	for _, actionName := range []string{"delegate", "plugin", "remember", "create_schedule"} {
		_, err := (&application{}).performActionV2(context.Background(), actor{}, task{Callback: true}, Bot{}, action{Action: actionName}, 0)
		if err == nil || !strings.Contains(err.Error(), "does not execute actions") {
			t.Fatalf("callback action %q was not fail-closed: %v", actionName, err)
		}
	}
}

func TestCallbackReturnLaneHasQueuePriority(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot := Bot{ID: "worker", Name: "Worker", Nickname: "worker", Status: "active"}
	if _, err := a.db.pool.Exec(ctx, `INSERT INTO bots(workspace_id,id,name,nickname,role,instructions,memory,status,capabilities,responsibilities)
VALUES($1,$2,$3,$4,'','','','active','[]','[]')`, who.workspace, bot.ID, bot.Name, bot.Nickname); err != nil {
		t.Fatal(err)
	}
	work, err := a.enqueue(ctx, who, bot.ID, "ordinary work", "", []Bot{bot}, "priority-work", "chain_priority", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	callbacks, err := a.enqueue(ctx, who, bot.ID, "verified return", "worker", []Bot{bot}, "priority-callback", "chain_priority", 2, true)
	if err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := a.claimWorkspaceTask(ctx, who.workspace)
	if err != nil || !ok {
		t.Fatalf("claim failed: ok=%v err=%v", ok, err)
	}
	if claimed.ID != callbacks[0] || !claimed.Callback || claimed.ID == work[0] {
		t.Fatalf("claim did not prioritize callback: %+v", claimed)
	}
}
