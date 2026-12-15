package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExecutionFoundationPersistsFunctionalIdentityMemoryAndPolicies(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)

	b, e := a.saveBot(ctx, who, Bot{
		Name: "Engineer", Nickname: "engineer", Role: "Engenharia e desenvolvimento",
		Capabilities:     []string{"Go", "Depuração"},
		Responsibilities: []string{"Implementar", "Validar"},
		Instructions:     "Entregue mudanças verificáveis.",
	})
	if e != nil {
		t.Fatal(e)
	}

	b.Name = "Nilo"
	b.Nickname = "nilo"
	b, e = a.saveBot(ctx, who, b)
	if e != nil {
		t.Fatal(e)
	}
	bots, e := a.bots(ctx, who.workspace)
	if e != nil || len(bots) != 1 {
		t.Fatalf("load bots: %v %+v", e, bots)
	}
	got := bots[0]
	if got.ID != b.ID || got.Name != "Nilo" || got.Nickname != "nilo" || got.Role != "Engenharia e desenvolvimento" {
		t.Fatalf("identity separation failed: %+v", got)
	}
	if len(got.Capabilities) != 2 || len(got.Responsibilities) != 2 {
		t.Fatalf("functional metadata lost: %+v", got)
	}

	item, e := a.saveMemoryItem(ctx, who, MemoryItem{
		BotID: b.ID, Kind: "decision", Title: "Branch principal",
		Content: "Preservar a branch principal e validar antes de publicar.",
	}, task{})
	if e != nil || item.ID == "" {
		t.Fatalf("save memory item: %+v %v", item, e)
	}
	skill, e := a.saveSkill(ctx, who, Skill{
		BotID: b.ID, Name: "Validar release", Description: "Checklist reutilizável",
		Procedure: "Executar testes, build e smoke antes da publicação.",
	}, task{})
	if e != nil || skill.ID == "" {
		t.Fatalf("save skill: %+v %v", skill, e)
	}
	work, e := a.workContext(ctx, who.workspace, b.ID)
	if e != nil || !containsAll(work, "Branch principal", "Validar release") {
		t.Fatalf("structured work context missing: %q %v", work, e)
	}

	policy, e := a.savePolicy(ctx, who, ActionPolicy{
		BotID: b.ID, Action: "plugin", Tool: "deploy", Mode: "confirm",
	}, b.ID)
	if e != nil || policy.ID == "" {
		t.Fatalf("save policy: %+v %v", policy, e)
	}
	mode, e := a.actionPolicy(ctx, who.workspace, b.ID, action{Action: "plugin", Tool: "deploy"})
	if e != nil || mode != "confirm" {
		t.Fatalf("specific policy not applied: %q %v", mode, e)
	}
}

func TestSendbotAPIRequestApprovalUsesHTTPMethod(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, e := a.saveBot(ctx, who, Bot{Name: "Nilo", Nickname: "nilo", Role: "Operacao"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants)
VALUES($1,'plugin_sendbot','Ciatto Ops','https://ops.ciatto.app/mcp','none',''::bytea,
'[{"name":"sendbot.api_request","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}}]'::jsonb,
jsonb_build_object($2::text, jsonb_build_array('sendbot.api_request')))`, who.workspace, b.ID); e != nil {
		t.Fatal(e)
	}

	cases := []struct{ name, args, want string }{
		{name: "get", args: `{"method":"GET","path":"/v3/bots"}`, want: "allow"},
		{name: "head", args: `{"method":" head ","path":"/v3/bots"}`, want: "allow"},
		{name: "post", args: `{"method":"POST","path":"/v3/bots"}`, want: "confirm"},
		{name: "put", args: `{"method":"PUT","path":"/v3/bots/x"}`, want: "confirm"},
		{name: "patch", args: `{"method":"PATCH","path":"/v3/bots/x"}`, want: "confirm"},
		{name: "delete", args: `{"method":"DELETE","path":"/v3/bots/x"}`, want: "confirm"},
		{name: "missing method", args: `{"path":"/v3/bots"}`, want: "confirm"},
		{name: "invalid json", args: `{`, want: "confirm"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, err := a.actionPolicy(ctx, who.workspace, b.ID, action{Action: "plugin", PluginID: "plugin_sendbot", Tool: "sendbot.api_request", Arguments: json.RawMessage(tc.args)})
			if err != nil || mode != tc.want {
				t.Fatalf("mode=%q err=%v, want %q", mode, err, tc.want)
			}
		})
	}

	if _, e = a.savePolicy(ctx, who, ActionPolicy{BotID: b.ID, Action: "plugin", PluginID: "plugin_sendbot", Tool: "sendbot.api_request", Mode: "confirm"}, b.ID); e != nil {
		t.Fatal(e)
	}
	mode, e := a.actionPolicy(ctx, who.workspace, b.ID, action{Action: "plugin", PluginID: "plugin_sendbot", Tool: "sendbot.api_request", Arguments: json.RawMessage(`{"method":"GET","path":"/v3/bots"}`)})
	if e != nil || mode != "confirm" {
		t.Fatalf("explicit policy was bypassed: mode=%q err=%v", mode, e)
	}
}

func TestReconcileAutoAllowedReadApproval(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, e := a.saveBot(ctx, who, Bot{Name: "Nilo", Nickname: "nilo", Role: "Operacao"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants)
VALUES($1,'plugin_sendbot_reconcile','Ciatto Ops','https://ops.ciatto.app/mcp','none',''::bytea,
'[{"name":"sendbot.api_request","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}}]'::jsonb,
jsonb_build_object($2::text, jsonb_build_array('sendbot.api_request')))`, who.workspace, b.ID); e != nil {
		t.Fatal(e)
	}
	ids, e := a.enqueue(ctx, who, b.ID, "Leia os bots", "", []Bot{b}, "approval-reconcile-test", "", 0, false)
	if e != nil {
		t.Fatal(e)
	}
	taskID := ids[0]
	act := action{
		Action: "plugin", PluginID: "plugin_sendbot_reconcile", Tool: "sendbot.api_request",
		Arguments: json.RawMessage(`{"method":"GET","path":"/v3/bots"}`),
	}
	raw, _ := json.Marshal(act)
	approvalID := "approval_read_reconcile"
	if _, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='awaiting_approval' WHERE workspace_id=$1 AND id=$2", who.workspace, taskID); e != nil {
		t.Fatal(e)
	}
	if _, e = a.db.pool.Exec(ctx, `INSERT INTO bot_approvals(workspace_id,id,task_id,bot_id,action,plugin_id,tool,fingerprint,request,status)
VALUES($1,$2,$3,$4,'plugin',$5,$6,$7,$8,'pending')`,
		who.workspace, approvalID, taskID, b.ID, act.PluginID, act.Tool, actionRequestHash(act), raw); e != nil {
		t.Fatal(e)
	}

	if e = a.reconcileAutoAllowedApprovals(ctx, who.workspace); e != nil {
		t.Fatal(e)
	}
	var taskStatus, approvalStatus string
	if e = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, taskID).Scan(&taskStatus); e != nil {
		t.Fatal(e)
	}
	if e = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_approvals WHERE workspace_id=$1 AND id=$2", who.workspace, approvalID).Scan(&approvalStatus); e != nil {
		t.Fatal(e)
	}
	if taskStatus != "queued" || approvalStatus != "consumed" {
		t.Fatalf("read-only approval was not reconciled: task=%s approval=%s", taskStatus, approvalStatus)
	}

	// Explicit confirmation policies must keep an otherwise read-only request paused.
	if _, e = a.savePolicy(ctx, who, ActionPolicy{
		BotID: b.ID, Action: "plugin", PluginID: act.PluginID, Tool: act.Tool, Mode: "confirm",
	}, b.ID); e != nil {
		t.Fatal(e)
	}
	ids, e = a.enqueue(ctx, who, b.ID, "Leia novamente", "", []Bot{b}, "approval-reconcile-confirm", "", 0, false)
	if e != nil {
		t.Fatal(e)
	}
	taskID = ids[0]
	approvalID = "approval_read_explicit_confirm"
	if _, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='awaiting_approval' WHERE workspace_id=$1 AND id=$2", who.workspace, taskID); e != nil {
		t.Fatal(e)
	}
	if _, e = a.db.pool.Exec(ctx, `INSERT INTO bot_approvals(workspace_id,id,task_id,bot_id,action,plugin_id,tool,fingerprint,request,status)
VALUES($1,$2,$3,$4,'plugin',$5,$6,$7,$8,'pending')`,
		who.workspace, approvalID, taskID, b.ID, act.PluginID, act.Tool, actionRequestHash(act), raw); e != nil {
		t.Fatal(e)
	}
	if e = a.reconcileAutoAllowedApprovals(ctx, who.workspace); e != nil {
		t.Fatal(e)
	}
	if e = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, taskID).Scan(&taskStatus); e != nil {
		t.Fatal(e)
	}
	if e = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_approvals WHERE workspace_id=$1 AND id=$2", who.workspace, approvalID).Scan(&approvalStatus); e != nil {
		t.Fatal(e)
	}
	if taskStatus != "awaiting_approval" || approvalStatus != "pending" {
		t.Fatalf("explicit confirmation policy was bypassed: task=%s approval=%s", taskStatus, approvalStatus)
	}
}

func TestApprovalPausesAndResumesTheSameTask(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, e := a.saveBot(ctx, who, Bot{Name: "Nilo", Nickname: "nilo", Role: "Engenharia"})
	if e != nil {
		t.Fatal(e)
	}
	ids, e := a.enqueue(ctx, who, b.ID, "Faça o deploy", "", []Bot{b}, "approval-test", "", 0, false)
	if e != nil {
		t.Fatal(e)
	}
	taskID := ids[0]
	if _, e = a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants)
VALUES($1,'plugin_test','Test','https://example.com','none',''::bytea,'[{"name":"deploy","inputSchema":{},"annotations":{"readOnlyHint":false}}]'::jsonb,'{}'::jsonb)`, who.workspace); e != nil {
		t.Fatal(e)
	}
	tk := task{ID: taskID, Workspace: who.workspace, Channel: b.ID, BotID: b.ID}
	act := action{Action: "plugin", PluginID: "plugin_test", Tool: "deploy"}

	approvalID, e := a.ensureApproval(ctx, who, tk, b, act)
	if !errors.Is(e, errApprovalPending) || approvalID == "" {
		t.Fatalf("side effect did not request approval: %q %v", approvalID, e)
	}
	if _, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='awaiting_approval' WHERE workspace_id=$1 AND id=$2", who.workspace, taskID); e != nil {
		t.Fatal(e)
	}

	req := httptest.NewRequest("POST", "/api/approvals/"+approvalID+"/approve", nil)
	req.SetPathValue("id", approvalID)
	req.SetPathValue("action", "approve")
	res := httptest.NewRecorder()
	a.approvalActionHTTP(res, req, who)
	if res.Code != 200 {
		t.Fatalf("approve failed: %d %s", res.Code, res.Body.String())
	}

	var taskStatus, approvalStatus string
	if e = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_tasks WHERE workspace_id=$1 AND id=$2", who.workspace, taskID).Scan(&taskStatus); e != nil {
		t.Fatal(e)
	}
	if e = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_approvals WHERE workspace_id=$1 AND id=$2", who.workspace, approvalID).Scan(&approvalStatus); e != nil {
		t.Fatal(e)
	}
	if taskStatus != "queued" || approvalStatus != "approved" {
		t.Fatalf("approval did not resume same task: task=%s approval=%s", taskStatus, approvalStatus)
	}

	sameID, e := a.ensureApproval(ctx, who, tk, b, act)
	if e != nil || sameID != approvalID {
		t.Fatalf("approved action was not reusable exactly once: %q %v", sameID, e)
	}
	a.consumeApproval(ctx, who.workspace, approvalID)
	if e = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_approvals WHERE workspace_id=$1 AND id=$2", who.workspace, approvalID).Scan(&approvalStatus); e != nil {
		t.Fatal(e)
	}
	if approvalStatus != "consumed" {
		t.Fatalf("approval was not consumed: %s", approvalStatus)
	}
}

func TestConversationScheduleCreateUpdateAndControl(t *testing.T) {
	a, who, b := scheduleFixture(t)
	ctx := context.Background()
	b.Instructions = "Cuide da operação e valide o estado atual."
	var e error
	if b, e = a.saveBot(ctx, who, b); e != nil {
		t.Fatal(e)
	}

	s, e := a.saveScheduleInternal(ctx, who, Schedule{
		BotID: b.ID, Title: "Operação", Kind: "interval", Timezone: "UTC",
		IntervalMinutes: 60, Days: []int{0, 1, 2, 3, 4, 5, 6}, UseRole: true, Notify: "always",
	}, "conversation-schedule-test")
	if e != nil || s.ID == "" || s.Status != "active" {
		t.Fatalf("create schedule: %+v %v", s, e)
	}

	s.IntervalMinutes = 120
	s, e = a.saveScheduleInternal(ctx, who, s, "ignored-on-update")
	if e != nil || s.IntervalMinutes != 120 || s.Revision < 2 {
		t.Fatalf("update schedule: %+v %v", s, e)
	}
	s, e = a.scheduleControlInternal(ctx, who, s.ID, "pause")
	if e != nil || s.Status != "paused" {
		t.Fatalf("pause schedule: %+v %v", s, e)
	}
	s, e = a.scheduleControlInternal(ctx, who, s.ID, "resume")
	if e != nil || s.Status != "active" || s.NextRun == nil {
		t.Fatalf("resume schedule: %+v %v", s, e)
	}
}

func containsAll(value string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(value, part) {
			return false
		}
	}
	return true
}

func TestCallbackEnqueueDoesNotPolluteConversation(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, e := a.saveBot(ctx, who, Bot{Name: "Ciatto", Nickname: "ciatto"})
	if e != nil {
		t.Fatal(e)
	}
	ids, e := a.enqueue(ctx, who, b.ID, "Resultado interno do worker", "worker_bot", []Bot{b}, "callback-hidden-test", "chain_callback", 1, true)
	if e != nil {
		// sender must exist as a bot; create it and retry.
		worker, saveErr := a.saveBot(ctx, who, Bot{Name: "Worker", Nickname: "worker"})
		if saveErr != nil {
			t.Fatal(saveErr)
		}
		ids, e = a.enqueue(ctx, who, b.ID, "Resultado interno do worker", worker.ID, []Bot{b}, "callback-hidden-test-2", "chain_callback", 1, true)
	}
	if e != nil {
		t.Fatal(e)
	}
	var count int
	if e = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND task_id=$2", who.workspace, ids[0]).Scan(&count); e != nil {
		t.Fatal(e)
	}
	if count != 0 {
		t.Fatalf("callback transport leaked into conversation: %d messages", count)
	}
}

func TestNewBotDoesNotInheritConnectedPluginTools(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	toolsJSON := `[{"name":"read","inputSchema":{}},{"name":"write","inputSchema":{}}]`
	if _, e := a.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants,enabled)
VALUES($1,'plugin_inherit','Workspace MCP','https://example.com','none',''::bytea,$2::jsonb,'{}'::jsonb,true)`, who.workspace, toolsJSON); e != nil {
		t.Fatal(e)
	}
	b, e := a.saveBot(ctx, who, Bot{Name: "Novo", Nickname: "novo", Role: "Teste"})
	if e != nil {
		t.Fatal(e)
	}
	var raw []byte
	if e = a.db.pool.QueryRow(ctx, "SELECT grants FROM bot_plugins WHERE workspace_id=$1 AND id='plugin_inherit'", who.workspace).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	var grants map[string][]string
	if json.Unmarshal(raw, &grants) != nil {
		t.Fatalf("invalid grants json: %s", raw)
	}
	if len(grants[b.ID]) != 0 {
		t.Fatalf("new bot unexpectedly inherited plugin tools: %+v", grants)
	}
}
