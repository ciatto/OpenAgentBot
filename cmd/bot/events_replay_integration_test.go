package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSnapshotCursorPrecedesConcurrentProjectionCommit(t *testing.T) {
	a := testDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Before", Nickname: "before"})
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := a.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	var blockerPID int
	if err = blocker.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&blockerPID); err != nil {
		t.Fatal(err)
	}
	if _, err = blocker.Exec(ctx, "LOCK TABLE bots IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		a.snapshot(res, httptest.NewRequest("GET", "/api/workspace", nil).WithContext(ctx), who)
		close(done)
	}()
	// Wait until snapshot has reached its projection query. The exclusive
	// table lock lets us commit a change exactly during snapshot assembly.
	for {
		var waiting bool
		if err = a.db.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))", blockerPID).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("snapshot never reached projection query")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if _, err = blocker.Exec(ctx, "UPDATE bots SET name='After',revision=revision+1 WHERE workspace_id=$1 AND id=$2", who.workspace, bot.ID); err != nil {
		t.Fatal(err)
	}
	if err = emit(ctx, blocker, who.workspace, bot.ID, "workspace", map[string]bool{"changed": true}); err != nil {
		t.Fatal(err)
	}
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("snapshot did not complete after projection commit")
	}
	var snapshot struct {
		Cursor int64 `json:"cursor"`
		Bots   []Bot `json:"bots"`
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &snapshot) != nil {
		t.Fatalf("snapshot failed: %d %s", res.Code, res.Body.String())
	}
	latest, err := a.workspaceEventCursor(ctx, who.workspace)
	if err != nil || latest <= snapshot.Cursor {
		t.Fatalf("concurrent event was skipped: snapshot=%d latest=%d err=%v", snapshot.Cursor, latest, err)
	}
	if len(snapshot.Bots) != 1 || snapshot.Bots[0].Name != "After" {
		t.Fatalf("snapshot did not observe committed projection: %+v", snapshot.Bots)
	}
}

func TestEventReplaySerializesCommitOrderPerWorkspace(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	first, err := a.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback(ctx)
	if err = emit(ctx, first, who.workspace, "ciatto", "workspace", map[string]int{"revision": 1}); err != nil {
		t.Fatal(err)
	}
	second, err := a.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Rollback(ctx)
	blockedCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err = emit(blockedCtx, second, who.workspace, "ciatto", "workspace", map[string]int{"revision": 2}); err == nil {
		t.Fatal("second producer allocated a sequence before the first committed")
	}
	if cursor, err := a.workspaceEventCursor(ctx, who.workspace); err != nil || cursor != 0 {
		t.Fatalf("uncommitted event became visible: cursor=%d err=%v", cursor, err)
	}
	if err = first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	seq, more, err := a.replayWorkspaceEvents(ctx, res, res, who.workspace, 0)
	if err != nil || more || seq == 0 || !strings.Contains(res.Body.String(), `"revision": 1`) {
		t.Fatalf("committed event not replayed: seq=%d more=%v err=%v body=%s", seq, more, err, res.Body.String())
	}
}

func TestEventReplayDrainsBacklogAndReceivesOtherWorker(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	a.eventStreams.interval = 10 * time.Millisecond
	sub, release, err := a.eventStreams.subscribe(ctx, who.workspace, a.workspaceEventCursor)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// A separate application represents another producer/worker: notifications
	// remain correct without shared process memory or a local emit shortcut.
	otherWorker := &application{db: a.db}
	tx, err := otherWorker.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for i := 0; i < 205; i++ {
		if err = emit(ctx, tx, who.workspace, "ciatto", "workspace", map[string]string{"marker": fmt.Sprintf("event-%03d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sub.wake:
	case <-time.After(time.Second):
		t.Fatal("other worker's commit was not observed")
	}
	res := httptest.NewRecorder()
	var after int64
	for {
		next, more, err := a.replayWorkspaceEvents(ctx, res, res, who.workspace, after)
		if err != nil {
			t.Fatal(err)
		}
		after = next
		if !more {
			break
		}
	}
	if count := strings.Count(res.Body.String(), "event: workspace\n"); count != 205 {
		t.Fatalf("backlog lost/duplicated events: %d", count)
	}
	before := res.Body.Len()
	if _, _, err = a.replayWorkspaceEvents(ctx, res, res, who.workspace, after); err != nil || res.Body.Len() != before {
		t.Fatal("reconnect cursor repeated already delivered events")
	}
}
