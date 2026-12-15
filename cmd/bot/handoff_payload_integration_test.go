package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTeamHandoffMaximumPayloadDelivery(t *testing.T) {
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
	objective := strings.Repeat("ação🧪", 1000)
	ids, err := a.enqueue(ctx, who, coordinator.ID, objective, coordinator.ID, []Bot{worker}, "maximum-payload-worker", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	workerTask := task{ID: ids[0], Workspace: who.workspace, Channel: coordinator.ID, BotID: worker.ID, SenderID: coordinator.ID, Input: objective}
	if err := a.db.pool.QueryRow(ctx, "SELECT root_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, workerTask.ID).Scan(&workerTask.RootID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_action_receipts(workspace_id,id,task_id,bot_id,step,action,tool,status,summary,request_hash)
VALUES($1,$2,$3,$4,$5,'research','inspect','succeeded',$6,$7)`,
			who.workspace, newID("receipt"), workerTask.ID, worker.ID, i,
			strings.Repeat("evidência🧪", 100), fmt.Sprintf("maximum-receipt-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	report := strings.Repeat("resultado🧪", 1500)
	verification := taskVerification{Outcome: "completed", Summary: strings.Repeat("validado🧪", 300)}
	prompt := a.teamHandoffPromptV2(ctx, workerTask, worker, report, verification)
	t.Logf("handoff bytes=%d valid_utf8=%t", len(prompt), utf8.ValidString(prompt))
	// This exercises real callback admission. The worker has room in its chain,
	// so payload size is the only failure being reproduced.
	if err := a.deliverSuccessfulHandoff(ctx, who, workerTask, worker, []Bot{worker, coordinator}, report, verification); err != nil {
		t.Fatalf("maximum-component handoff delivery rejected: %v (bytes=%d)", err, len(prompt))
	}
	if len(prompt) > 24000 || !utf8.ValidString(prompt) {
		t.Fatalf("transport bound invalid: bytes=%d utf8=%t", len(prompt), utf8.ValidString(prompt))
	}
	var callbackInput string
	if err := a.db.pool.QueryRow(ctx, "SELECT input FROM bot_tasks WHERE workspace_id=$1 AND request_key=$2",
		who.workspace, workerTask.ID+":result:"+coordinator.ID+":0").Scan(&callbackInput); err != nil {
		t.Fatal(err)
	}
	if callbackInput != prompt {
		t.Fatal("persisted callback differs from the bounded handoff")
	}
}
