package main

import (
	"context"
	"strings"
	"testing"
)

func failedWorkerFixture(t *testing.T, a *application) task {
	t.Helper()
	ctx := context.Background()
	who := testActor(t, a)
	for _, b := range []Bot{
		{ID: "ciatto", Name: "Ciatto", Nickname: "ciatto"},
		{ID: "bolt", Name: "Bolt", Nickname: "bolt"},
	} {
		if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bots(workspace_id,id,name,nickname,instructions)
VALUES($1,$2,$3,$4,'')`, who.workspace, b.ID, b.Name, b.Nickname); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := a.enqueueWithOptions(ctx, who, "ciatto", "@bolt investigue", "ciatto",
		[]Bot{{ID: "bolt", Name: "Bolt", Status: "active"}}, "failure-visibility-root", "", 0,
		enqueueOptions{UserMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	// The worker cannot decrypt or refresh this session. The fallback must never
	// repair authority, call a model, enqueue another task, or retry a tool.
	if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET session_id=$2 WHERE id=$1", ids[0], []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	worker, claimed, err := a.claimWorkspaceTask(ctx, who.workspace)
	if err != nil || !claimed {
		t.Fatalf("claim failed: %v claimed=%v", err, claimed)
	}
	return worker
}

func assertFailureVisibilityCounts(t *testing.T, a *application, worker task, want int) {
	t.Helper()
	for _, query := range []string{
		"SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND task_id=$2 AND id LIKE 'msg_failure_%'",
		"SELECT count(*) FROM bot_events WHERE workspace_id=$1 AND event_type='message' AND data->>'task_id'=$2 AND data->>'id' LIKE 'msg_failure_%'",
		"SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND resource_id=$2 AND action='agent.failure.notified'",
	} {
		var count int
		if err := a.db.pool.QueryRow(context.Background(), query, worker.Workspace, worker.ID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("failure visibility count=%d want %d; query=%s", count, want, query)
		}
	}
}

func TestHiddenWorkerFailureRemainsVisibleWithInvalidSession(t *testing.T) {
	a := testDB(t)
	worker := failedWorkerFixture(t, a)
	if a.taskReplyVisible(context.Background(), worker) {
		t.Fatal("fixture must reproduce a hidden delegated worker")
	}
	a.executeTaskV2(context.Background(), worker)
	assertFailureVisibilityCounts(t, a, worker, 1)

	var channel, role, content, status string
	if err := a.db.pool.QueryRow(context.Background(), `
SELECT channel_id,role,content,status FROM bot_messages
WHERE workspace_id=$1 AND task_id=$2 AND id LIKE 'msg_failure_%'`,
		worker.Workspace, worker.ID).Scan(&channel, &role, &content, &status); err != nil {
		t.Fatal(err)
	}
	if channel != "ciatto" || role != "system" || status != "error" {
		t.Fatalf("notice misplaced: channel=%s role=%s status=%s", channel, role, status)
	}
	if !strings.Contains(content, "falhou") || !strings.Contains(content, "não conseguiu repassar") {
		t.Fatalf("notice is not understandable: %q", content)
	}
	for _, unsafe := range []string{"invalid ciphertext", "session-test", "TEAM_HANDOFF", "@bolt investigue"} {
		if strings.Contains(content, unsafe) {
			t.Fatalf("notice leaked untrusted/private detail %q: %s", unsafe, content)
		}
	}
	var tasks, receipts int
	a.db.pool.QueryRow(context.Background(), "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1", worker.Workspace).Scan(&tasks)
	a.db.pool.QueryRow(context.Background(), "SELECT count(*) FROM bot_action_receipts WHERE workspace_id=$1", worker.Workspace).Scan(&receipts)
	if tasks != 1 || receipts != 0 {
		t.Fatalf("fallback retried work: tasks=%d receipts=%d", tasks, receipts)
	}
}
