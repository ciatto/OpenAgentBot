package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRecentCoordinatorReferencesUseDurableLineageAndCurrentChannel(t *testing.T) {
	f, coordinator, parent := coordinatorFixture(t)
	ctx := context.Background()
	worker := reviewWorker(t, f, parent, coordinator, 0)
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='failed',outcome='blocked',error_code='ACTION_OUTCOME_UNKNOWN',created_at=now()-interval '20 seconds' WHERE workspace_id=$1 AND id=$2", f.ws, worker.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='succeeded',created_at=now()-interval '30 seconds' WHERE workspace_id=$1 AND id=$2", f.ws, parent.ID); err != nil {
		t.Fatal(err)
	}
	var oldIDs []string
	for i := 0; i < 4; i++ {
		ids, err := f.a.enqueue(ctx, f.owner, "ciatto", "private-input-must-not-escape", "", []Bot{coordinator}, newID("request"), "", 0, false)
		if err != nil {
			t.Fatal(err)
		}
		oldIDs = append(oldIDs, ids[0])
		if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='failed',created_at=now()-make_interval(hours=>$3),result_summary='private-report-must-not-escape' WHERE workspace_id=$1 AND id=$2", f.ws, ids[0], i+1); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := f.a.enqueue(ctx, f.owner, "ciatto", "Investigue o bloqueio que acabou de ocorrer com Bolt", "", []Bot{coordinator}, newID("request"), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	current, ok, err := f.a.claimWorkspaceTask(ctx, f.ws)
	if err != nil || !ok || current.ID != ids[0] {
		t.Fatalf("claim current: %+v %v %v", current, ok, err)
	}
	data, err := f.a.recentCoordinatorTasks(ctx, current)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, worker.ID) || !strings.Contains(data, "ACTION_OUTCOME_UNKNOWN") || strings.Contains(data, oldIDs[2]) || strings.Contains(data, oldIDs[3]) {
		t.Fatalf("recent reference wrong: %s", data)
	}
	for _, private := range []string{"private-input-must-not-escape", "private-report-must-not-escape", "owner-private", "session_id", "arguments"} {
		if strings.Contains(data, private) {
			t.Fatalf("reference leaked %s", private)
		}
	}
	_, raw, _ := strings.Cut(data, "\n")
	raw, _, _ = strings.Cut(raw, "\n")
	var records []map[string]any
	if err = json.Unmarshal([]byte(raw), &records); err != nil {
		t.Fatal(err)
	}
	if len(records) > 12 || records[0]["task_id"] != worker.ID {
		t.Fatalf("wrong ordering/count: %#v", records)
	}
	// A newer task in another channel and a future-dated root must not
	// replace the investigation that preceded the current request.
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET channel_id=$3,created_at=now()-interval '5 seconds' WHERE workspace_id=$1 AND id=$2", f.ws, oldIDs[0], f.bot.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET created_at=now()+interval '1 hour' WHERE workspace_id=$1 AND id=$2", f.ws, oldIDs[1]); err != nil {
		t.Fatal(err)
	}
	data, err = f.a.recentCoordinatorTasks(ctx, current)
	if err != nil || strings.Contains(data, oldIDs[0]) || strings.Contains(data, oldIDs[1]) || !strings.Contains(data, worker.ID) {
		t.Fatalf("channel/time boundary failed: %s %v", data, err)
	}
	// A same-root task in another workspace is never joined into this view.
	foreign, _, other := coordinatorFixture(t)
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET root_id=$3,created_at=now()-interval '10 seconds' WHERE workspace_id=$1 AND id=$2", foreign.ws, other.ID, parent.RootID); err != nil {
		t.Fatal(err)
	}
	data, err = f.a.recentCoordinatorTasks(ctx, current)
	if err != nil || strings.Contains(data, other.ID) {
		t.Fatalf("foreign reference: %s %v", data, err)
	}
	for _, unauthorized := range []task{{ID: current.ID, Workspace: f.ws, BotID: f.bot.ID}, {ID: current.ID, Workspace: f.ws, BotID: "ciatto", Callback: true}} {
		if _, err = f.a.recentCoordinatorTasks(ctx, unauthorized); !errors.Is(err, errActionDenied) {
			t.Fatalf("unauthorized references: %v", err)
		}
	}
}
