package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func scheduleFixture(t *testing.T) (*application, actor, Bot) {
	a := testDB(t)
	ctx := context.Background()
	core, _ := newFakeCoreServer(t)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{"data": []any{}}) }))
	t.Cleanup(gateway.Close)
	a.cfg = config{coreIssuer: core.URL, coreClientID: "bot-test", gatewayURL: gateway.URL}
	a.ai = staticAIToken("service-token-test")
	subject := newID("subject")
	token := humanTestToken(a.cfg.coreIssuer, a.cfg.coreClientID, subject, nil)
	ws := newID("ws")
	_, e := a.db.pool.Exec(ctx, "INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject) VALUES($1,'test-org',$2,$3)", ws, a.cfg.coreClientID, subject)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,added_by) VALUES($1,$2,$3,$4,'owner','test')", ws, newID("mem"), a.cfg.coreIssuer, subject); e != nil {
		t.Fatal(e)
	}
	who := actor{workspace: ws, subject: subject, session: newID("session"), token: token, role: "owner"}
	a.sessions = &managedSessionStore{base: a.db, cfg: a.cfg}
	session := consoleSession{AccessToken: token, ExpiresAt: time.Now().Add(time.Hour), AccessTokenExpiresAt: time.Now().Add(time.Hour)}
	raw, _ := json.Marshal(session)
	if e = a.sessions.Set(ctx, sessionKey(who.session), string(raw), time.Hour); e != nil {
		t.Fatal(e)
	}
	b, e := a.saveBot(ctx, who, Bot{Name: "Engineer", Nickname: "engineer"})
	if e != nil {
		t.Fatal(e)
	}
	return a, who, b
}
func createTestSchedule(t *testing.T, a *application, who actor, b Bot) Schedule {
	t.Helper()
	s := Schedule{BotID: b.ID, Title: "Daily check", Objective: "Summarize the task", Kind: "daily", Timezone: "UTC", LocalTime: "09:00"}
	raw, _ := json.Marshal(map[string]any{"id": s.ID, "bot_id": s.BotID, "title": s.Title, "objective": s.Objective, "kind": s.Kind, "timezone": s.Timezone, "local_time": s.LocalTime, "weekday": s.Weekday, "once_at": s.OnceAt, "revision": s.Revision})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/schedules", strings.NewReader(string(raw)))
	req.Header.Set("Idempotency-Key", newID("request"))
	a.saveScheduleHTTP(w, req, who)
	if w.Code != 200 {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	retry := httptest.NewRequest("POST", "/api/schedules", strings.NewReader(string(raw)))
	retry.Header = req.Header.Clone()
	again := httptest.NewRecorder()
	a.saveScheduleHTTP(again, retry, who)
	var original, retried Schedule
	_ = json.Unmarshal(w.Body.Bytes(), &original)
	_ = json.Unmarshal(again.Body.Bytes(), &retried)
	if again.Code != 200 || retried.ID != original.ID || retried.Revision != original.Revision {
		t.Fatalf("schedule creation retry failed: %d %s", again.Code, again.Body.String())
	}
	if e := json.Unmarshal(w.Body.Bytes(), &s); e != nil {
		t.Fatal(e)
	}
	return s
}
func TestSchedulesAtomicDispatchIsolationAndChainReporting(t *testing.T) {
	a, who, b := scheduleFixture(t)
	ctx := context.Background()
	s := createTestSchedule(t, a, who, b)
	other := testActor(t, a)
	raw, _ := json.Marshal(s)
	w := httptest.NewRecorder()
	a.saveScheduleHTTP(w, httptest.NewRequest("POST", "/api/schedules", strings.NewReader(string(raw))), other)
	if w.Code == 200 {
		t.Fatal("foreign schedule modified")
	}
	// Uncommitted admissions must never leave work behind.
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	_, e = a.enqueueTx(ctx, tx, who, b.ID, "uncommitted", "", []Bot{b}, "rollback-key", "", 0, false)
	if e != nil {
		t.Fatal(e)
	}
	_ = tx.Rollback(ctx)
	var n int
	_ = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1", who.workspace).Scan(&n)
	if n != 0 {
		t.Fatal("atomic admission leaked")
	}
	_, e = a.db.pool.Exec(ctx, "UPDATE bot_schedules SET next_run_at=now()-interval '2 days' WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := a.dispatchSchedule(ctx); e != nil && !errors.Is(e, pgx.ErrNoRows) {
				t.Errorf("dispatch %v", e)
			}
		}()
	}
	wg.Wait()
	var root, taskID string
	_ = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_schedule_runs WHERE workspace_id=$1", who.workspace).Scan(&n)
	if n != 1 {
		t.Fatalf("duplicate run %d", n)
	}
	if e = a.db.pool.QueryRow(ctx, "SELECT id,root_id FROM bot_tasks WHERE workspace_id=$1", who.workspace).Scan(&taskID, &root); e != nil {
		t.Fatal(e)
	}
	child, e := a.enqueue(ctx, who, b.ID, "follow-up", b.ID, []Bot{b}, "child-key", root, 1, true)
	if e != nil {
		t.Fatal(e)
	}
	_, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='succeeded' WHERE id=$1", taskID)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.reportScheduleRuns(ctx); e != nil {
		t.Fatal(e)
	}
	if e = a.reportScheduleRuns(ctx); e != nil {
		t.Fatal(e)
	}
	var status string
	_ = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_schedule_runs WHERE workspace_id=$1", who.workspace).Scan(&status)
	if status != "running" {
		t.Fatal("chain declared complete early")
	}
	_ = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_schedule_reports WHERE workspace_id=$1", who.workspace).Scan(&n)
	if n != 1 {
		t.Fatal("duplicate report")
	}
	_, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='failed' WHERE id=$1", child[0])
	if e != nil {
		t.Fatal(e)
	}
	if e = a.reportScheduleRuns(ctx); e != nil {
		t.Fatal(e)
	}
	_ = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_schedule_runs WHERE workspace_id=$1", who.workspace).Scan(&status)
	if status != "failed" {
		t.Fatal("failure hidden")
	}
	_ = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND channel_id='ciatto'", who.workspace).Scan(&n)
	if n != 3 {
		t.Fatalf("expected start and two reports got %d", n)
	}
}
func TestSchedulesRevokedAuthorizationDoesNotDispatch(t *testing.T) {
	a, who, b := scheduleFixture(t)
	ctx := context.Background()
	s := createTestSchedule(t, a, who, b)
	if e := a.sessions.RevokeSession(ctx, who.session); e != nil {
		t.Fatal(e)
	}
	_, e := a.db.pool.Exec(ctx, "UPDATE bot_schedules SET next_run_at=now()-interval '1 minute' WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.dispatchSchedule(ctx); e != nil {
		t.Fatal(e)
	}
	var status string
	_ = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_schedules WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID).Scan(&status)
	if status != "auth_required" {
		t.Fatal("revoked schedule not blocked")
	}
	var n int
	_ = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1", who.workspace).Scan(&n)
	if n != 0 {
		t.Fatal("revoked authorization dispatched")
	}
}
