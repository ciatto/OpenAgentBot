package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestGoalBudgetPersistsAndInheritsAcrossChain(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)

	coordinator, err := a.saveBot(ctx, who, Bot{Name: "Coordinator", Nickname: "coordinator"})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := a.saveBot(ctx, who, Bot{Name: "Worker", Nickname: "worker"})
	if err != nil {
		t.Fatal(err)
	}

	ids, err := a.enqueue(ctx, who, coordinator.ID, "/goal concluir e validar toda a operação", "", []Bot{coordinator}, "goal-root-budget", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	var raw []byte
	var rootID string
	if err = a.db.pool.QueryRow(ctx, "SELECT execution_budget,root_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, ids[0]).Scan(&raw, &rootID); err != nil {
		t.Fatal(err)
	}
	var rootBudget executionBudget
	if err = json.Unmarshal(raw, &rootBudget); err != nil {
		t.Fatal(err)
	}
	if rootBudget != goalExecutionBudget() {
		t.Fatalf("root GOAL budget=%#v", rootBudget)
	}

	childIDs, err := a.enqueueWithOptions(
		ctx, who, coordinator.ID, "investigue a etapa especializada", coordinator.ID, []Bot{worker},
		"goal-child-budget", rootID, 1, enqueueOptions{Budget: &rootBudget},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.db.pool.QueryRow(ctx, "SELECT execution_budget FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, childIDs[0]).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var childBudget executionBudget
	if err = json.Unmarshal(raw, &childBudget); err != nil {
		t.Fatal(err)
	}
	if childBudget != rootBudget {
		t.Fatalf("child budget=%#v root=%#v", childBudget, rootBudget)
	}
}

func TestToolFailureCountIsDurable(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Operator", Nickname: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, bot.ID, "/goal testar recuperação", "", []Bot{bot}, "goal-tool-failure", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	var rootID string
	if err = a.db.pool.QueryRow(ctx, "SELECT root_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, ids[0]).Scan(&rootID); err != nil {
		t.Fatal(err)
	}
	childIDs, err := a.enqueue(ctx, who, bot.ID, "tente uma fonte alternativa", bot.ID, []Bot{bot}, "goal-tool-failure-child", rootID, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	unrelatedIDs, err := a.enqueue(ctx, who, bot.ID, "outra cadeia", "", []Bot{bot}, "goal-tool-failure-unrelated", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}

	insertReceipt := func(taskID, plugin, tool, status string, step int) {
		t.Helper()
		_, insertErr := a.db.pool.Exec(ctx, `
INSERT INTO bot_action_receipts(workspace_id,id,task_id,bot_id,step,action,plugin_id,tool,status,summary,request_hash)
VALUES($1,$2,$3,$4,$5,'plugin',$6,$7,$8,'falha controlada',$9)
`, who.workspace, newID("receipt"), taskID, bot.ID, step, plugin, tool, status, newID("hash"))
		if insertErr != nil {
			t.Fatal(insertErr)
		}
	}
	insertReceipt(ids[0], "ops", "read_logs", "failed", 0)
	insertReceipt(childIDs[0], "sendbot", "get_status", "unknown", 0)
	insertReceipt(childIDs[0], "ops", "healthy_read", "succeeded", 1)
	insertReceipt(unrelatedIDs[0], "ops", "unrelated", "failed", 0)

	for _, taskID := range []string{ids[0], childIDs[0]} {
		failures, countErr := a.toolFailureCount(ctx, task{ID: taskID, Workspace: who.workspace})
		if countErr != nil {
			t.Fatal(countErr)
		}
		if failures != 2 {
			t.Fatalf("chain tool failure count for %s=%d want=2", taskID, failures)
		}
	}
	unrelatedFailures, err := a.toolFailureCount(ctx, task{ID: unrelatedIDs[0], Workspace: who.workspace})
	if err != nil {
		t.Fatal(err)
	}
	if unrelatedFailures != 1 {
		t.Fatalf("unrelated chain failure count=%d want=1", unrelatedFailures)
	}
}
