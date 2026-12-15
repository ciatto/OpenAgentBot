package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type tenancyFixture struct {
	a     *application
	core  *fakeCore
	owner actor
	ws    string
	bot   Bot
}

// tenancyApp builds an application whose only authority for humans is the
// fake Core userinfo endpoint, mirroring production.
func tenancyApp(t *testing.T) (*application, *fakeCore) {
	t.Helper()
	a := testDB(t)
	server, core := newFakeCoreServer(t)
	a.cfg = config{coreIssuer: server.URL, coreClientID: "client_bot", coreRedirectURL: "https://agentbot.example.invalid/api/auth/callback"}
	a.sessions = &managedSessionStore{base: a.db, cfg: a.cfg}
	a.ai = staticAIToken("service-token-test")
	return a, core
}

func (f tenancyFixture) login(t *testing.T, subject string, extra map[string]any) (string, string) {
	t.Helper()
	token := humanTestToken(f.a.cfg.coreIssuer, f.a.cfg.coreClientID, subject, extra)
	session := newID("session")
	raw, _ := json.Marshal(consoleSession{AccessToken: token, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), AccessTokenExpiresAt: time.Now().Add(time.Hour)})
	if err := f.a.sessions.Set(context.Background(), sessionKey(session), string(raw), time.Hour); err != nil {
		t.Fatal(err)
	}
	return session, token
}

func newTenancyFixture(t *testing.T) tenancyFixture {
	t.Helper()
	a, core := tenancyApp(t)
	ctx := context.Background()
	f := tenancyFixture{a: a, core: core, ws: newID("ws")}
	ownerSubject := newID("usr")
	if _, err := a.db.pool.Exec(ctx, "INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject) VALUES($1,'personal_x','client_bot',$2)", f.ws, ownerSubject); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,added_by) VALUES($1,$2,$3,$4,'owner','test')", f.ws, newID("mem"), a.cfg.coreIssuer, ownerSubject); err != nil {
		t.Fatal(err)
	}
	session, _ := f.login(t, ownerSubject, map[string]any{"test_email": "owner@ciatto.com.br", "test_email_verified": true})
	owner, err := a.actorForSession(ctx, session)
	if err != nil || owner.workspace != f.ws || owner.role != "owner" {
		t.Fatalf("owner could not enter own workspace: %+v %v", owner, err)
	}
	f.owner = owner
	if f.bot, err = a.saveBot(ctx, owner, Bot{Name: "Engineer", Nickname: "engineer", Memory: "owner-private"}); err != nil {
		t.Fatal(err)
	}
	return f
}

func serve(a *application, who actor, h func(http.ResponseWriter, *http.Request, actor), method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	h(w, r, who)
	return w
}

func TestFreshCiattoAccountGetsNoWorkspace(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	before := 0
	_ = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_workspaces").Scan(&before)

	// Exactly the INC-CIATTO-AI-2026-10-26 scenario: anyone can create a
	// Ciatto Account with a verified email and sign in to the Bot client.
	session, _ := f.login(t, newID("usr"), map[string]any{"test_email": "stranger@example.com", "test_email_verified": true})
	if _, err := f.a.actorForSession(ctx, session); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("fresh account err=%v, want workspace access denial", err)
	}
	// Even naming the owner's workspace explicitly is refused.
	if _, err := f.a.actorForWorkspaceSession(ctx, session, f.ws); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("explicit foreign workspace err=%v", err)
	}
	after := 0
	_ = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_workspaces").Scan(&after)
	if after != before {
		t.Fatal("sign-in auto-provisioned a workspace")
	}

	// The HTTP boundary reports a distinct 403 so the UI can explain it.
	req := httptest.NewRequest(http.MethodGet, "/api/workspace", nil)
	req.AddCookie(&http.Cookie{Name: consoleSessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.a.protect(f.a.snapshot)(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "WORKSPACE_ACCESS_REQUIRED") || strings.Contains(w.Body.String(), "owner-private") {
		t.Fatalf("stranger snapshot status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestInviteRequiresVerifiedEmailAndRevocationIsImmediate(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()

	w := serve(f.a, f.owner, f.a.createInviteHTTP, http.MethodPost, "/api/workspace/invites", `{"email":" Colleague@Example.com "}`)
	if w.Code != http.StatusOK {
		t.Fatalf("invite status=%d body=%s", w.Code, w.Body.String())
	}
	var invite workspaceInviteView
	_ = json.Unmarshal(w.Body.Bytes(), &invite)
	if invite.Email != "colleague@example.com" {
		t.Fatalf("invite email not normalized: %+v", invite)
	}
	if again := serve(f.a, f.owner, f.a.createInviteHTTP, http.MethodPost, "/api/workspace/invites", `{"email":"colleague@example.com"}`); again.Code != http.StatusOK {
		t.Fatalf("invite retry status=%d", again.Code)
	}
	var pending int
	_ = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_workspace_invites WHERE workspace_id=$1 AND status='pending'", f.ws).Scan(&pending)
	if pending != 1 {
		t.Fatalf("duplicate pending invites: %d", pending)
	}

	colleague := newID("usr")
	// Same email but not verified by Core: no access.
	unverified, _ := f.login(t, colleague, map[string]any{"test_email": "colleague@example.com", "test_email_verified": false})
	if _, err := f.a.actorForSession(ctx, unverified); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("unverified email accepted invite: %v", err)
	}
	// A different verified email: no access.
	other, _ := f.login(t, newID("usr"), map[string]any{"test_email": "someone@example.com", "test_email_verified": true})
	if _, err := f.a.actorForSession(ctx, other); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("unrelated email accepted invite: %v", err)
	}

	session, _ := f.login(t, colleague, map[string]any{"test_email": "colleague@example.com", "test_email_verified": true, "name": "Colleague"})
	member, err := f.a.actorForSession(ctx, session)
	if err != nil || member.workspace != f.ws || member.role != "member" {
		t.Fatalf("verified invitee: %+v %v", member, err)
	}
	var accepted string
	_ = f.a.db.pool.QueryRow(ctx, "SELECT status FROM bot_workspace_invites WHERE workspace_id=$1 AND id=$2", f.ws, invite.ID).Scan(&accepted)
	if accepted != "accepted" {
		t.Fatalf("invite status=%s", accepted)
	}
	// The invite is single-use: another account with the same email later
	// cannot reuse it.
	twin, _ := f.login(t, newID("usr"), map[string]any{"test_email": "colleague@example.com", "test_email_verified": true})
	if _, err = f.a.actorForSession(ctx, twin); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("accepted invite reused: %v", err)
	}

	// Members collaborate but cannot touch owner-only surfaces.
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, actor){
		"invite":  f.a.owner(f.a.createInviteHTTP),
		"plugin":  f.a.owner(f.a.savePluginHTTP),
		"oauth":   f.a.owner(f.a.pluginOAuthStartHTTP),
		"approve": f.a.owner(f.a.approvalActionHTTP),
	} {
		if w := serve(f.a, member, h, http.MethodPost, "/", `{}`); w.Code != http.StatusForbidden {
			t.Fatalf("member reached owner-only %s: %d", name, w.Code)
		}
	}
	roster := serve(f.a, member, f.a.membersHTTP, http.MethodGet, "/api/workspace/members", "")
	if roster.Code != http.StatusOK || strings.Contains(roster.Body.String(), "colleague@example.com\",\"role\":\"member\",\"status\":\"pending") {
		t.Fatalf("member roster status=%d", roster.Code)
	}

	// Queue background work as the member, then revoke: the worker must not
	// run it under the revoked identity.
	ids, err := f.a.enqueue(ctx, member, f.bot.ID, "resuma", "", []Bot{f.bot}, "member-task", "", 0, false)
	if err != nil || len(ids) != 1 {
		t.Fatalf("member enqueue: %v %v", ids, err)
	}
	var memberID string
	_ = f.a.db.pool.QueryRow(ctx, "SELECT id FROM bot_workspace_members WHERE workspace_id=$1 AND subject=$2", f.ws, colleague).Scan(&memberID)
	if w := serve(f.a, member, f.a.owner(f.a.revokeMemberHTTP), http.MethodPost, "/", ""); w.Code != http.StatusForbidden {
		t.Fatal("member revoked someone")
	}
	req := httptest.NewRequest(http.MethodPost, "/api/workspace/members/"+memberID+"/revoke", nil)
	req.SetPathValue("id", memberID)
	rw := httptest.NewRecorder()
	f.a.revokeMemberHTTP(rw, req, f.owner)
	if rw.Code != http.StatusOK {
		t.Fatalf("revoke status=%d %s", rw.Code, rw.Body.String())
	}
	if _, err = f.a.actorForSession(ctx, session); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("revoked member still entered: %v", err)
	}
	if f.a.stillMember(ctx, member) || !f.a.stillMember(ctx, f.owner) {
		t.Fatal("stream heartbeat membership recheck is wrong")
	}
	claimed, ok, err := f.a.claimWorkspaceTask(ctx, f.ws)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if _, err = f.a.actorForTaskSession(ctx, claimed); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("background task ran for revoked member: %v", err)
	}
	if _, err = f.a.runTaskV2(ctx, claimed); err == nil {
		t.Fatal("runtime executed a task queued by a revoked member")
	}

	// The owner can never be revoked, through the API or the database.
	var ownerMember string
	_ = f.a.db.pool.QueryRow(ctx, "SELECT id FROM bot_workspace_members WHERE workspace_id=$1 AND role='owner'", f.ws).Scan(&ownerMember)
	req = httptest.NewRequest(http.MethodPost, "/", nil)
	req.SetPathValue("id", ownerMember)
	rw = httptest.NewRecorder()
	f.a.revokeMemberHTTP(rw, req, f.owner)
	if rw.Code != http.StatusNotFound {
		t.Fatalf("owner revocation status=%d", rw.Code)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_workspace_members SET status='revoked',revoked_at=now() WHERE workspace_id=$1 AND id=$2", f.ws, ownerMember); err == nil {
		t.Fatal("database allowed revoking the owner")
	}
}

func TestMembershipNeverCrossesWorkspaces(t *testing.T) {
	one := newTenancyFixture(t)
	ctx := context.Background()
	two := tenancyFixture{a: one.a, core: one.core, ws: newID("ws")}
	otherOwner := newID("usr")
	if _, err := one.a.db.pool.Exec(ctx, "INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject) VALUES($1,'personal_y','client_bot',$2)", two.ws, otherOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := one.a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,added_by) VALUES($1,$2,$3,$4,'owner','test')", two.ws, newID("mem"), one.a.cfg.coreIssuer, otherOwner); err != nil {
		t.Fatal(err)
	}
	session, _ := two.login(t, otherOwner, nil)
	other, err := one.a.actorForSession(ctx, session)
	if err != nil || other.workspace != two.ws {
		t.Fatalf("second owner: %+v %v", other, err)
	}
	if _, err = one.a.actorForWorkspaceSession(ctx, session, one.ws); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("owner of one workspace pinned into another: %v", err)
	}
	if _, _, err = one.a.channel(ctx, other.workspace, one.bot.ID); err == nil {
		t.Fatal("foreign bot channel readable")
	}
	// Same subject from a different issuer is a different identity.
	foreign := humanTestToken("https://evil.example", "client_bot", one.owner.subject, nil)
	if _, err = one.a.validateActorToken(ctx, foreign); err == nil {
		t.Fatal("token from a different issuer accepted")
	}
	// Suspending a workspace closes it for its own owner too.
	if _, err = one.a.db.pool.Exec(ctx, "UPDATE bot_workspaces SET status='suspended' WHERE id=$1", one.ws); err != nil {
		t.Fatal(err)
	}
	if _, err = one.a.actorForSession(ctx, one.owner.session); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("suspended workspace still open: %v", err)
	}
}

func TestCoreOutageIsNotTreatedAsRevocation(t *testing.T) {
	f := newTenancyFixture(t)
	f.core.mu.Lock()
	f.core.down = true
	f.core.mu.Unlock()
	_, err := f.a.actorForSession(context.Background(), f.owner.session)
	if !errors.Is(err, errCoreUnavailable) {
		t.Fatalf("outage err=%v", err)
	}
	w := httptest.NewRecorder()
	writeActorError(w, err)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("outage status=%d", w.Code)
	}
}

func TestAIGatewayReceivesServiceTokenNeverHumanToken(t *testing.T) {
	f := newTenancyFixture(t)
	var seen atomic.Value
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("Authorization"))
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"output": "ok"}})
	}))
	t.Cleanup(gateway.Close)
	f.a.cfg.gatewayURL = gateway.URL
	if _, err := f.a.generateDetailedV2(context.Background(), "hi", newID("key"), "plan", "premium/fast", "cb", 50); err != nil {
		t.Fatal(err)
	}
	if got, _ := seen.Load().(string); got != "Bearer service-token-test" || strings.Contains(got, f.owner.token) {
		t.Fatalf("gateway Authorization=%q", got)
	}
	f.a.ai = nil
	if _, err := f.a.generateDetailedV2(context.Background(), "hi", newID("key"), "plan", "premium/fast", "cb", 50); !errors.Is(err, errAICredentialsUnavailable) {
		t.Fatalf("missing service credential err=%v", err)
	}
}
