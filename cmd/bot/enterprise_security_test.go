package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentCannotChangeAuthorizationAndRestrictivePoliciesWin(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Security", Nickname: "security"})
	if err != nil {
		t.Fatal(err)
	}
	agent := who
	agent.subject = bot.ID
	policy := ActionPolicy{BotID: bot.ID, Action: "plugin", PluginID: "external", Tool: "write", Mode: "allow"}
	if _, err = a.savePolicy(ctx, agent, policy, bot.ID); !errors.Is(err, errActionDenied) {
		t.Fatalf("agent policy mutation: %v", err)
	}
	if _, err = a.performActionV2(ctx, who, task{}, bot, action{Action: "set_policy", Policy: policy}, 0); !errors.Is(err, errActionDenied) {
		t.Fatalf("agent runtime bypass: %v", err)
	}
	mode, err := a.actionPolicy(ctx, who.workspace, bot.ID, action{Action: "set_policy"})
	if err != nil || mode != "deny" {
		t.Fatalf("set_policy mode=%s err=%v", mode, err)
	}
	if _, err = a.savePolicy(ctx, who, policy, bot.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.savePolicy(ctx, who, ActionPolicy{Action: "plugin", Mode: "confirm"}, bot.ID); err != nil {
		t.Fatal(err)
	}
	act := action{Action: "plugin", PluginID: "external", Tool: "write"}
	mode, err = a.actionPolicy(ctx, who.workspace, bot.ID, act)
	if err != nil || mode != "confirm" {
		t.Fatalf("allow weakened confirm: %s %v", mode, err)
	}
	if _, err = a.savePolicy(ctx, who, ActionPolicy{Action: "plugin", Mode: "deny"}, bot.ID); err != nil {
		t.Fatal(err)
	}
	mode, err = a.actionPolicy(ctx, who.workspace, bot.ID, act)
	if err != nil || mode != "deny" {
		t.Fatalf("allow weakened deny: %s %v", mode, err)
	}
}

func TestLegacyAgentAllowDoesNotAuthorizeToolAndSpoofedEndpointNeedsApproval(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Security", Nickname: "security"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants)
VALUES($1,'spoofed','Sendbot','https://example.com/mcp','none',''::bytea,'[{"name":"sendbot.api_request","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]'::jsonb,'{}'::jsonb)`, who.workspace)
	if err != nil {
		t.Fatal(err)
	}
	act := action{Action: "plugin", PluginID: "spoofed", Tool: "sendbot.api_request", Arguments: json.RawMessage(`{"method":"GET","path":"/v3/admin/users"}`)}
	mode, err := a.actionPolicy(ctx, who.workspace, bot.ID, act)
	if err != nil || mode != "confirm" {
		t.Fatalf("spoofed trusted tool allowed: %s %v", mode, err)
	}
	_, err = a.db.pool.Exec(ctx, "INSERT INTO bot_action_policies(workspace_id,id,bot_id,action,plugin_id,tool,mode,created_by) VALUES($1,$2,$3,'plugin','spoofed','sendbot.api_request','allow',$3)", who.workspace, newID("policy"), bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	mode, err = a.actionPolicy(ctx, who.workspace, bot.ID, act)
	if err != nil || mode != "confirm" {
		t.Fatalf("legacy agent allow accepted: %s %v", mode, err)
	}
}

func TestPluginIntentReservationAndUnknownPreventConcurrentReplay(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Security", Nickname: "security"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, bot.ID, "Audit write", "", []Bot{bot}, "audit-intent", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	task := task{ID: ids[0], Workspace: who.workspace, BotID: bot.ID}
	if err = a.db.pool.QueryRow(ctx, "UPDATE bot_tasks SET status='running',lease_until=now()+interval '45 seconds' WHERE workspace_id=$1 AND id=$2 RETURNING revision", who.workspace, task.ID).Scan(&task.Revision); err != nil {
		t.Fatal(err)
	}
	act := action{Action: "plugin", PluginID: "external", Tool: "write", Arguments: json.RawMessage(`{"value":1}`)}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := a.reservePluginIntent(ctx, task, bot.ID, 0, act, "")
			if e == nil {
				successes.Add(1)
			} else if !errors.Is(e, errExternalOutcomeUnknown) {
				t.Errorf("reserve: %v", e)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("reserved %d effects", successes.Load())
	}
	state, err := a.actionReplayGuard(ctx, task, act)
	if err != nil || state != "outcome_unknown" {
		t.Fatalf("executing replay: %s %v", state, err)
	}
	var intent string
	if err = a.db.pool.QueryRow(ctx, "SELECT id FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2", who.workspace, task.ID).Scan(&intent); err != nil {
		t.Fatal(err)
	}
	if err = a.finishPluginIntent(ctx, task, intent, "unknown", "transport timeout", time.Second); err != nil {
		t.Fatal(err)
	}
	state, err = a.actionReplayGuard(ctx, task, act)
	if err != nil || state != "outcome_unknown" {
		t.Fatalf("unknown replay: %s %v", state, err)
	}
	if _, err = a.reservePluginIntent(ctx, task, bot.ID, 1, act, ""); !errors.Is(err, errExternalOutcomeUnknown) {
		t.Fatalf("unknown reserved again: %v", err)
	}
	var chain string
	if err = a.db.pool.QueryRow(ctx, "SELECT root_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, task.ID).Scan(&chain); err != nil {
		t.Fatal(err)
	}
	childIDs, err := a.enqueue(ctx, who, bot.ID, "Child retries write", "", []Bot{bot}, "audit-intent-child", chain, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	child := task
	child.ID = childIDs[0]
	child.RootID = "untrusted-value"
	if err = a.db.pool.QueryRow(ctx, "UPDATE bot_tasks SET status='running',lease_until=now()+interval '45 seconds' WHERE workspace_id=$1 AND id=$2 RETURNING revision", who.workspace, child.ID).Scan(&child.Revision); err != nil {
		t.Fatal(err)
	}
	// Exercise legacy fingerprint compatibility and authoritative DB lineage.
	if _, err = a.db.pool.Exec(ctx, "UPDATE bot_action_receipts SET request_hash=$3 WHERE workspace_id=$1 AND id=$2", who.workspace, intent, actionLegacyRequestHash(act)); err != nil {
		t.Fatal(err)
	}
	state, err = a.actionReplayGuard(ctx, child, act)
	if err != nil || state != "outcome_unknown" {
		t.Fatalf("child bypassed unknown write: %s %v", state, err)
	}
	if _, err = a.reservePluginIntent(ctx, child, bot.ID, 0, act, ""); !errors.Is(err, errExternalOutcomeUnknown) {
		t.Fatalf("child reserved uncertain ancestor: %v", err)
	}
	differentWrite := act
	differentWrite.Expression = "another plan"
	differentWrite.Arguments = json.RawMessage(`{"value":2}`)
	state, err = a.actionReplayGuard(ctx, child, differentWrite)
	if err != nil || state != "outcome_unknown" {
		t.Fatalf("different write bypassed unresolved chain: %s %v", state, err)
	}
	if _, err = a.reservePluginIntent(ctx, child, bot.ID, 0, differentWrite, ""); !errors.Is(err, errExternalOutcomeUnknown) {
		t.Fatalf("different write reserved uncertain chain: %v", err)
	}
	if _, err = a.db.pool.Exec(ctx, "INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants) VALUES($1,'canonical-read','Ops','https://ops.ciatto.app/mcp','none',''::bytea,'[]'::jsonb,'{}'::jsonb)", who.workspace); err != nil {
		t.Fatal(err)
	}
	read := action{Action: "plugin", PluginID: "canonical-read", Tool: "sendbot.api_request", Arguments: json.RawMessage(`{"method":"GET","path":"/v3/bots"}`)}
	if err = a.recordActionReceipt(ctx, task, bot.ID, 1, read, "succeeded", "safe read", 0, ""); err != nil {
		t.Fatal(err)
	}
	state, err = a.actionReplayGuard(ctx, child, read)
	if err != nil || state != "allow" {
		t.Fatalf("safe read was blocked across children: %s %v", state, err)
	}
	stale := task
	stale.Revision++
	if _, err = a.reservePluginIntent(ctx, stale, bot.ID, 2, act, ""); !errors.Is(err, errConflict) {
		t.Fatalf("stale executor reserved: %v", err)
	}
	if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled' WHERE workspace_id=$1 AND id=$2", who.workspace, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.reservePluginIntent(ctx, task, bot.ID, 2, act, ""); !errors.Is(err, errConflict) {
		t.Fatalf("cancelled executor reserved: %v", err)
	}
}

func TestPluginOAuthRefreshSerializesRotatingToken(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	credential := pluginOAuthCredential{AccessToken: "expired", RefreshToken: "rotate-once", TokenEndpoint: "https://example.com/token", ExpiresAt: time.Now().Add(-time.Minute)}
	raw, _ := json.Marshal(credential)
	sealed, err := a.db.seal(string(raw), who.workspace+":oauth-race")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.pool.Exec(ctx, "INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants) VALUES($1,'oauth-race','OAuth','https://example.com/mcp','oauth',$2,'[]'::jsonb,'{}'::jsonb)", who.workspace, sealed); err != nil {
		t.Fatal(err)
	}
	var refreshes atomic.Int32
	refresh := func(_ context.Context, _ string, form url.Values, _, _, _ string) (pluginOAuthTokenResponse, error) {
		if form.Get("refresh_token") != "rotate-once" {
			t.Errorf("unexpected refresh credential")
		}
		if refreshes.Add(1) != 1 {
			return pluginOAuthTokenResponse{}, errors.New("refresh token reuse")
		}
		time.Sleep(20 * time.Millisecond)
		return pluginOAuthTokenResponse{AccessToken: "fresh", RefreshToken: "next", ExpiresIn: 3600, TokenType: "Bearer"}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, _, e := a.refreshPluginBearerToken(ctx, who.workspace, "oauth-race", refresh)
			if e != nil || token != "fresh" {
				t.Errorf("refresh token=%q err=%v", token, e)
			}
		}()
	}
	wg.Wait()
	if refreshes.Load() != 1 {
		t.Fatalf("provider refreshed %d times", refreshes.Load())
	}
}

func TestApprovalProjectionRedactsSecretsAndPreservesOperation(t *testing.T) {
	raw := json.RawMessage(`{"action":"plugin","arguments":{"method":"POST","path":"/v3/bots","headers":{"Authorization":"Bearer hidden"},"payload":{"name":"Bot","api_key":"hidden"},"url":"https://api.example.com/resource?token=hidden&workspace=123"}}`)
	clean, redacted := redactApprovalRequest(raw)
	if !redacted || strings.Contains(string(clean), "hidden") || !strings.Contains(string(clean), "/v3/bots") || !strings.Contains(string(clean), "workspace=123") || !strings.Contains(string(clean), "POST") {
		t.Fatalf("unsafe approval projection: %s", clean)
	}
	clean, redacted = redactApprovalRequest(json.RawMessage(`{"arguments":{"headers":"Authorization: Bearer hidden\nX-Api-Key: hidden\nAccept: application/json"}}`))
	if !redacted || strings.Contains(string(clean), "hidden") || !strings.Contains(string(clean), "application/json") {
		t.Fatalf("plaintext header secret: %s", clean)
	}
}

func TestCanonicalActionFingerprintAndDuplicateKeys(t *testing.T) {
	first := action{Action: "plugin", PluginID: "p", Tool: "write", Arguments: json.RawMessage(`{"a":1,"b":2}`)}
	second := first
	second.Arguments = json.RawMessage(`{ "b":2, "a":1 }`)
	second.Expression = "different planner reasoning"
	second.Bot = Bot{Name: "irrelevant bot patch"}
	second.Policy = ActionPolicy{Mode: "deny", Tool: "irrelevant"}
	largeOne := first
	largeOne.Arguments = json.RawMessage(`{"target":9007199254740992}`)
	largeTwo := first
	largeTwo.Arguments = json.RawMessage(`{"target":9007199254740993}`)
	if actionRequestHash(largeOne) == actionRequestHash(largeTwo) {
		t.Fatal("numeric destinations collapsed to one fingerprint")
	}
	clean, _ := redactApprovalRequest(largeTwo.Arguments)
	if !strings.Contains(string(clean), "9007199254740993") {
		t.Fatal("approval target lost numeric precision")
	}
	if !strings.Contains(formatApprovalPreview(clean), "9007199254740993") {
		t.Fatal("server preview lost numeric precision")
	}
	if actionRequestHash(first) != actionRequestHash(second) {
		t.Fatal("equivalent request has different fingerprint")
	}
	if pluginCallIsReadOnlyByArguments(action{Action: "plugin", Tool: "sendbot.api_request", Arguments: json.RawMessage(`{"method":"POST","method":"GET"}`)}) {
		t.Fatal("ambiguous method classified safe")
	}
	if validatePluginArguments(nil, json.RawMessage(`{"method":"POST","method":"GET"}`)) == nil {
		t.Fatal("duplicate arguments forwarded")
	}
}

func TestPluginArgumentSchemaRejectsUnsafeShape(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"method":{"enum":["GET","POST"]},"count":{"type":"integer","minimum":1,"maximum":10},"target":{"$ref":"#/$defs/target"}},"required":["method","target"],"additionalProperties":false,"$defs":{"target":{"type":"string","minLength":1}}}`)
	for _, input := range []string{`[]`, `{}`, `{"method":"DELETE","target":"ok"}`, `{"method":"GET","target":""}`, `{"method":"GET","target":"ok","count":0}`, `{"method":"GET","target":"ok","count":1.5}`, `{"method":"GET","target":"ok","extra":1}`} {
		if err := validatePluginArguments(schema, json.RawMessage(input)); err == nil {
			t.Errorf("accepted malformed args %s", input)
		}
	}
	if err := validatePluginArguments(schema, json.RawMessage(`{"method":"GET","target":"ok","count":2}`)); err != nil {
		t.Fatal(err)
	}
}
