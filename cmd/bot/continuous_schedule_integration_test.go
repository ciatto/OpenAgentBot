package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContinuousRoleAndPrivateContext(t *testing.T) {
	a, who, b := scheduleFixture(t)
	ctx := context.Background()
	s := Schedule{BotID: b.ID, Title: "Operations", Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, UseRole: true, Notify: "errors"}
	post := func() *httptest.ResponseRecorder {
		raw, _ := json.Marshal(s)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/schedules", strings.NewReader(string(raw)))
		r.Header.Set("Idempotency-Key", "continuous-role-test")
		a.saveScheduleHTTP(w, r, who)
		return w
	}
	w := post()
	if w.Code != 400 || !strings.Contains(w.Body.String(), "MISSING_ROLE") {
		t.Fatalf("empty role accepted: %d %s", w.Code, w.Body.String())
	}
	b.Instructions = "Review the operation and report useful changes."
	var e error
	if b, e = a.saveBot(ctx, who, b); e != nil {
		t.Fatal(e)
	}
	w = post()
	if w.Code != 200 {
		t.Fatalf("save role: %d %s", w.Code, w.Body.String())
	}
	if e = json.Unmarshal(w.Body.Bytes(), &s); e != nil {
		t.Fatal(e)
	}
	if !s.UseRole || s.Objective != "" || s.IntervalMinutes != 60 {
		t.Fatalf("lost definition: %+v", s)
	}
	dispatch := func() (string, string) {
		t.Helper()
		if _, e = a.db.pool.Exec(ctx, "UPDATE bot_schedules SET next_run_at=now()-interval '1 minute' WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID); e != nil {
			t.Fatal(e)
		}
		if e = a.dispatchSchedule(ctx); e != nil {
			t.Fatal(e)
		}
		var id, root, input string
		if e = a.db.pool.QueryRow(ctx, "SELECT id,root_id,input FROM bot_tasks WHERE workspace_id=$1 ORDER BY created_at DESC LIMIT 1", who.workspace).Scan(&id, &root, &input); e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(input, "responsabilidades definidas") {
			t.Fatalf("missing responsibility: %s", input)
		}
		return id, root
	}
	id, root := dispatch()
	initial, e := a.routineContext(ctx, task{Workspace: who.workspace, BotID: b.ID, RootID: root})
	if e != nil || !strings.Contains(initial, "primeira execução desta rotina") {
		t.Fatalf("missing first-run distinction: %q %v", initial, e)
	}
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, m := range []Message{
		{ID: newID("msg"), Channel: b.ID, SenderID: b.ID, Name: b.Name, Role: "bot", Content: "Completed inspection ABC; next review XYZ.", Status: "complete", TaskID: id, At: time.Now()},
		{ID: newID("msg"), Channel: b.ID, SenderID: "different-bot", Name: "Other", Role: "bot", Content: "OTHER_BOT_PRIVATE_RESULT", Status: "complete", TaskID: id, At: time.Now()},
	} {
		if e = insertMessage(ctx, tx, who.workspace, &m); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='succeeded' WHERE id=$1", id); e != nil {
		t.Fatal(e)
	}
	if e = a.reportScheduleRuns(ctx); e != nil {
		t.Fatal(e)
	}
	var n int
	if e = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND channel_id='ciatto'", who.workspace).Scan(&n); e != nil {
		t.Fatal(e)
	}
	if n != 0 {
		t.Fatalf("quiet routine sent %d success updates", n)
	}
	id, root = dispatch()
	content, e := a.routineContext(ctx, task{Workspace: who.workspace, BotID: b.ID, RootID: root})
	if e != nil || !strings.Contains(content, "Completed inspection ABC") || strings.Contains(content, "OTHER_BOT_PRIVATE_RESULT") {
		t.Fatalf("context isolation: %q %v", content, e)
	}
	other := testActor(t, a)
	content, e = a.routineContext(ctx, task{Workspace: other.workspace, BotID: b.ID, RootID: root})
	if e != nil || content != "" {
		t.Fatalf("foreign context leaked: %q %v", content, e)
	}
	if _, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='failed' WHERE id=$1", id); e != nil {
		t.Fatal(e)
	}
	if e = a.reportScheduleRuns(ctx); e != nil {
		t.Fatal(e)
	}
	if e = a.reportScheduleRuns(ctx); e != nil {
		t.Fatal(e)
	}
	if e = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND channel_id='ciatto'", who.workspace).Scan(&n); e != nil {
		t.Fatal(e)
	}
	if n != 1 {
		t.Fatalf("expected one failure notification, got %d", n)
	}
}

func TestOverdueRoutineWaitsForItsWorkingDay(t *testing.T) {
	a, who, b := scheduleFixture(t)
	ctx := context.Background()
	s := createTestSchedule(t, a, who, b)
	s.Kind = "interval"
	s.IntervalMinutes = 60
	s.Days = []int{(int(time.Now().UTC().Weekday()) + 2) % 7}
	raw, _ := json.Marshal(s)
	if _, e := a.db.pool.Exec(ctx, "UPDATE bot_schedules SET definition=$3,next_run_at=now()-interval '1 day' WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID, raw); e != nil {
		t.Fatal(e)
	}
	if e := a.dispatchSchedule(ctx); e != nil {
		t.Fatal(e)
	}
	var n int
	var next time.Time
	if e := a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1", who.workspace).Scan(&n); e != nil {
		t.Fatal(e)
	}
	if n != 0 {
		t.Fatal("overdue routine ran on a disabled day")
	}
	if e := a.db.pool.QueryRow(ctx, "SELECT next_run_at FROM bot_schedules WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID).Scan(&next); e != nil {
		t.Fatal(e)
	}
	if !next.After(time.Now()) || int(next.UTC().Weekday()) != s.Days[0] {
		t.Fatalf("invalid reschedule %v", next)
	}
}
