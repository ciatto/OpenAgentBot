package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func testDB(t *testing.T) *application {
	t.Helper()
	url := os.Getenv("CIATTO_BOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated PostgreSQL required")
	}
	t.Setenv("AUTO_MIGRATE", "true")
	db, e := openDB(context.Background(), config{databaseURL: url, encryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(db.pool.Close)
	return &application{db: db}
}
func testActor(t *testing.T, a *application) actor {
	t.Helper()
	who := actor{workspace: newID("testws"), subject: newID("subject"), session: "session-test", role: "owner"}
	_, e := a.db.pool.Exec(context.Background(), "INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject) VALUES($1,'test-org','test-app',$2)", who.workspace, who.subject)
	if e != nil {
		t.Fatal(e)
	}
	return who
}
func TestWorkspaceIsolationRevisionAndGroupMembership(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	one, two := testActor(t, a), testActor(t, a)
	b, e := a.saveBot(ctx, one, Bot{Name: "Engineer", Nickname: "engineer", Memory: "private-context"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.saveBot(ctx, two, b); !errors.Is(e, errConflict) {
		t.Fatalf("foreign edit accepted: %v", e)
	}
	if _, _, e = a.channel(ctx, two.workspace, b.ID); e == nil {
		t.Fatal("foreign channel readable")
	}
	if _, e = a.saveGroup(ctx, two, Group{Name: "Team", Members: []string{b.ID}}); e == nil {
		t.Fatal("foreign group member accepted")
	}
	b.Name = "Engineer 2"
	saved, e := a.saveBot(ctx, one, b)
	if e != nil || saved.Revision != 2 {
		t.Fatalf("revision: %+v %v", saved, e)
	}
	if _, e = a.saveBot(ctx, one, b); !errors.Is(e, errConflict) {
		t.Fatalf("stale edit accepted: %v", e)
	}
	var revisions int
	if e = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_revisions WHERE workspace_id=$1 AND resource_id=$2", one.workspace, b.ID).Scan(&revisions); e != nil || revisions != 2 {
		t.Fatalf("history lost: %d %v", revisions, e)
	}
}
func TestDurableTaskIdempotencyCancellationAndFencing(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, e := a.saveBot(ctx, who, Bot{Name: "Engineer", Nickname: "engineer"})
	if e != nil {
		t.Fatal(e)
	}
	first, e := a.enqueue(ctx, who, b.ID, "solve", "", []Bot{b}, "stable-request-key", "", 0, false)
	if e != nil {
		t.Fatal(e)
	}
	second, e := a.enqueue(ctx, who, b.ID, "solve", "", []Bot{b}, "stable-request-key", "", 0, false)
	if e != nil || first[0] != second[0] {
		t.Fatal("retry duplicated work")
	}
	if _, e = a.enqueue(ctx, who, b.ID, "different", "", []Bot{b}, "stable-request-key", "", 0, false); !errors.Is(e, errConflict) {
		t.Fatal("key reused with different request")
	}
	var messages int
	a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1", who.workspace).Scan(&messages)
	if messages != 1 {
		t.Fatalf("duplicate transcript: %d", messages)
	}
	var sealed []byte
	a.db.pool.QueryRow(ctx, "SELECT session_id FROM bot_tasks WHERE id=$1", first[0]).Scan(&sealed)
	if strings.Contains(string(sealed), who.session) {
		t.Fatal("session persisted in plaintext")
	}
	if _, e = a.db.open(sealed, "other-workspace:"+first[0]); e == nil {
		t.Fatal("ciphertext portable across workspace")
	}
	_, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='running',revision=1,lease_until=now()+interval '45 seconds' WHERE id=$1", first[0])
	if e != nil {
		t.Fatal(e)
	}
	task := task{ID: first[0], Workspace: who.workspace, Channel: b.ID, Revision: 1}
	m := Message{ID: newID("msg"), Channel: b.ID, SenderID: b.ID, Name: b.Name, Role: "bot", Status: "streaming", Content: "partial", TaskID: task.ID, At: time.Now()}
	if e = a.persistMessage(ctx, task, &m); e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", "/api/tasks/"+task.ID+"/cancel", nil)
	req.SetPathValue("id", task.ID)
	res := httptest.NewRecorder()
	a.cancelHTTP(res, req, who)
	if res.Code != 200 {
		t.Fatalf("cancel failed: %s", res.Body.String())
	}
	m.Content = "late output"
	if e = a.persistMessage(ctx, task, &m); !errors.Is(e, errConflict) {
		t.Fatalf("cancelled task kept writing: %v", e)
	}
	fence, ok, e := a.db.AcquireFence(ctx, "test:"+who.workspace, time.Minute)
	if e != nil || !ok {
		t.Fatal("fence acquisition failed")
	}
	if _, ok, e = a.db.AcquireFence(ctx, "test:"+who.workspace, time.Minute); e != nil || ok {
		t.Fatal("two refresh owners")
	}
	if ok, e = a.db.CommitFence(ctx, "test:"+who.workspace, "wrong-owner", "result-key", "value", time.Minute); e != nil || ok {
		t.Fatal("stale refresh wrote session")
	}
	if ok, e = a.db.CommitFence(ctx, "test:"+who.workspace, fence, "result:"+who.workspace, "value", time.Minute); e != nil || !ok {
		t.Fatal("valid refresh failed")
	}
}
func TestPluginPermissionsDoNotCrossWorkspace(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	one, two := testActor(t, a), testActor(t, a)
	_, e := a.db.pool.Exec(ctx, "INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants) VALUES($1,'plugin','Test','https://example.com/mcp','none','', '[{\"name\":\"read\",\"inputSchema\":{}}]', '{\"engineer\":[\"read\"]}')", one.workspace)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		ws, bot string
		count   int
	}{{one.workspace, "engineer", 1}, {one.workspace, "other", 0}, {two.workspace, "engineer", 0}} {
		out, e := a.grantedTools(ctx, tc.ws, tc.bot)
		if e != nil || len(out) != tc.count {
			t.Fatalf("grant isolation: %v %v", out, e)
		}
	}
	req := httptest.NewRequest("POST", "/api/plugins/plugin/revoke", nil)
	req.SetPathValue("id", "plugin")
	a.revokePluginHTTP(httptest.NewRecorder(), req, one)
	out, e := a.grantedTools(ctx, one.workspace, "engineer")
	if e != nil || len(out) != 0 {
		t.Fatal("revoked tool still offered")
	}
	if _, e = a.callPlugin(ctx, one.workspace, "engineer", "plugin", "read", nil); e == nil {
		t.Fatal("revoked connection invoked")
	}
}
func TestPluginSSRFAndMentions(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "2001:db8::1"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Errorf("unsafe address allowed: %s", ip)
		}
	}
	for _, endpoint := range []string{"http://example.com/mcp", "https://127.0.0.1/mcp", "https://user:secret@example.com/mcp", "https://example.com:8443/mcp"} {
		if _, e := validateEndpoint(endpoint); e == nil {
			t.Errorf("unsafe endpoint allowed: %s", endpoint)
		}
	}
	members := []Bot{{ID: "a", Nickname: "engineer", Status: "active"}, {ID: "b", Nickname: "writer", Status: "paused"}}
	if _, e := recipients("@outsider solve", members); e == nil {
		t.Fatal("unknown mention accepted")
	}
	if _, e := recipients("@writer solve", members); e == nil {
		t.Fatal("paused bot accepted")
	}
	out, e := recipients("@engineer solve then @engineer notify", members)
	if e != nil || len(out) != 1 {
		t.Fatal("mention duplicates work")
	}
}
