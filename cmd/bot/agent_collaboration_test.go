package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExplicitAgentMentionRoutesToRequestedAgent(t *testing.T) {
	members := []Bot{
		{ID: "ciatto", Nickname: "ciatto", Status: "active"},
		{ID: "bolt", Nickname: "bolt", Status: "active"},
	}
	recipients, err := recipients("@bolt investigue a falha", members)
	if err != nil || len(recipients) != 1 || recipients[0].ID != "bolt" {
		t.Fatalf("explicit @mention must select target without intermediary: recipients=%+v err=%v", recipients, err)
	}
}

func TestImplicitFollowUpCarriesPriorObjective(t *testing.T) {
	messages := []Message{
		{Name: "Você", Role: "user", Content: "Compare Redis e NATS para os eventos do produto", TaskID: "t1"},
		{Name: "Ciatto", Role: "bot", Content: "Redis é mais simples; NATS escala melhor em alguns cenários.", TaskID: "t1"},
		{Name: "Você", Role: "user", Content: "com base nisso, qual você escolheria?", TaskID: "t2"},
	}
	if !isImplicitContextFollowUpObjective("com base nisso, qual você escolheria?") {
		t.Fatal("implicit contextual follow-up not detected")
	}
	effective := effectiveObjective(messages, "t2", "com base nisso, qual você escolheria?")
	if !strings.Contains(effective, "Compare Redis e NATS") || !strings.Contains(effective, "Follow-up contextual") {
		t.Fatalf("prior objective not carried forward: %q", effective)
	}
	history := relevantHistory(messages, "t2", "com base nisso, qual você escolheria?")
	if !strings.Contains(history, "Redis") || !strings.Contains(history, "NATS") {
		t.Fatalf("conversation lineage was lost: %q", history)
	}
}

func TestResearchModeRequiresDepth(t *testing.T) {
	if !isResearchObjective("Pesquise profundamente concorrentes e compare fontes atuais") {
		t.Fatal("research objective not detected")
	}
	brief := fallbackExecutionBrief("Pesquise profundamente concorrentes e compare fontes atuais")
	if len(brief.Plan) < 5 || len(brief.EvidenceRequired) < 2 {
		t.Fatalf("research fallback brief is too shallow: %+v", brief)
	}
	guidance := strings.ToLower(researchQualityGuidance("investigue o mercado mais recente"))
	for _, expected := range []string{"pesquisa profunda", "fonte primária", "fonte independente", "contradições"} {
		if !strings.Contains(guidance, expected) {
			t.Fatalf("research guidance missing %q: %s", expected, guidance)
		}
	}
}

func TestUserMentionInCiattoChatRunsDirectly(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)

	for _, b := range []Bot{
		{ID: "ciatto", Name: "Ciatto", Nickname: "ciatto", Status: "active"},
		{ID: "bolt", Name: "Bolt", Nickname: "bolt", Status: "active"},
	} {
		caps, _ := json.Marshal([]string{})
		if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bots(workspace_id,id,name,nickname,role,instructions,memory,status,capabilities,responsibilities)
VALUES($1,$2,$3,$4,'','','','active',$5,$5)
`, who.workspace, b.ID, b.Name, b.Nickname, caps); err != nil {
			t.Fatal(err)
		}
	}

	payload, _ := json.Marshal(map[string]string{
		"channel_id": "ciatto",
		"content":    "@bolt investigue o problema e me traga a causa",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mobile/v1/messages", bytes.NewReader(payload))
	idempotencyKey := "collaboration-fixture"
	req.Header.Set("Idempotency-Key", idempotencyKey)
	rec := httptest.NewRecorder()
	a.sendHTTP(rec, req, who)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send status=%d body=%s", rec.Code, rec.Body.String())
	}

	var response map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["coordinated"] != false || response["coordinator_id"] != nil {
		t.Fatalf("user mentioned agent must run directly, without implicit coordinator: %#v", response)
	}

	var taskID, senderID string
	if err := a.db.pool.QueryRow(ctx, `
SELECT id,sender_id FROM bot_tasks
WHERE workspace_id=$1 AND bot_id='bolt'
ORDER BY created_at DESC LIMIT 1
`, who.workspace).Scan(&taskID, &senderID); err != nil {
		t.Fatal(err)
	}
	if senderID != "" {
		t.Fatalf("named agent task must not be owned by fixed coordinator: sender=%q", senderID)
	}

	var role, senderName, content string
	if err := a.db.pool.QueryRow(ctx, `
SELECT role,sender_name,content FROM bot_messages
WHERE workspace_id=$1 AND task_id=$2
ORDER BY seq ASC LIMIT 1
`, who.workspace, taskID).Scan(&role, &senderName, &content); err != nil {
		t.Fatal(err)
	}
	if role != "user" || senderName != "Você" || !strings.Contains(content, "@bolt") {
		t.Fatalf("user origin was lost: role=%s sender=%s content=%q", role, senderName, content)
	}

	var acknowledgements int
	if err := a.db.pool.QueryRow(ctx, `
SELECT count(*) FROM bot_messages
WHERE workspace_id=$1 AND channel_id='ciatto' AND sender_id='ciatto' AND content LIKE 'Deleguei esta etapa para @bolt%'
`, who.workspace).Scan(&acknowledgements); err != nil {
		t.Fatal(err)
	}
	if acknowledgements != 0 {
		t.Fatalf("no coordinator acknowledgement should be generated: count=%d", acknowledgements)
	}

	// Network retries with the same idempotency key must not duplicate
	// the direct worker task or inject an intermediary coordinator.
	retryReq := httptest.NewRequest(http.MethodPost, "/api/mobile/v1/messages", bytes.NewReader(payload))
	retryReq.Header.Set("Idempotency-Key", idempotencyKey)
	retryRec := httptest.NewRecorder()
	a.sendHTTP(retryRec, retryReq, who)
	if retryRec.Code != http.StatusAccepted {
		t.Fatalf("retry send status=%d body=%s", retryRec.Code, retryRec.Body.String())
	}
	if err := a.db.pool.QueryRow(ctx, `
SELECT count(*) FROM bot_messages
WHERE workspace_id=$1 AND channel_id='ciatto' AND sender_id='ciatto' AND content LIKE 'Deleguei esta etapa para @bolt%'
`, who.workspace).Scan(&acknowledgements); err != nil {
		t.Fatal(err)
	}
	if acknowledgements != 0 {
		t.Fatalf("retry unexpectedly created coordinator message: %d", acknowledgements)
	}
	var delegationAudits int
	if err := a.db.pool.QueryRow(ctx, `
SELECT count(*) FROM bot_audit
WHERE workspace_id=$1 AND actor_id='ciatto' AND action='agent.user_delegated' AND resource_id=$2
`, who.workspace, taskID).Scan(&delegationAudits); err != nil {
		t.Fatal(err)
	}
	if delegationAudits != 0 {
		t.Fatalf("unexpected fixed-coordinator delegation audit: %d", delegationAudits)
	}

	var taskCount int
	if err := a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND id=$2 AND bot_id='bolt'", who.workspace, taskID).Scan(&taskCount); err != nil || taskCount != 1 {
		t.Fatalf("direct worker task must be idempotent: count=%d err=%v", taskCount, err)
	}
}

func TestNestedHandoffsStayInternalUntilCoordinator(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)

	for _, b := range []Bot{
		{ID: "ciatto", Name: "Ciatto", Nickname: "ciatto", Status: "active"},
		{ID: "bolt", Name: "Bolt", Nickname: "bolt", Status: "active"},
		{ID: "quill", Name: "Quill", Nickname: "quill", Status: "active"},
	} {
		caps, _ := json.Marshal([]string{})
		if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bots(workspace_id,id,name,nickname,role,instructions,memory,status,capabilities,responsibilities)
VALUES($1,$2,$3,$4,'','','','active',$5,$5)
`, who.workspace, b.ID, b.Name, b.Nickname, caps); err != nil {
			t.Fatal(err)
		}
	}

	boltIDs, err := a.enqueueWithOptions(ctx, who, "ciatto", "@bolt faça a análise", "ciatto",
		[]Bot{{ID: "bolt", Name: "Bolt", Nickname: "bolt", Status: "active"}},
		"nested-bolt-root", "", 0, enqueueOptions{UserMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	var boltTask task
	if err := a.db.pool.QueryRow(ctx, `
SELECT id,workspace_id,channel_id,bot_id,sender_id,input,status,session_id,root_id,depth,revision,error_code,is_callback
FROM bot_tasks WHERE workspace_id=$1 AND id=$2
`, who.workspace, boltIDs[0]).Scan(
		&boltTask.ID, &boltTask.Workspace, &boltTask.Channel, &boltTask.BotID, &boltTask.SenderID,
		&boltTask.Input, &boltTask.Status, &boltTask.Session, &boltTask.RootID, &boltTask.Depth,
		&boltTask.Revision, &boltTask.Error, &boltTask.Callback,
	); err != nil {
		t.Fatal(err)
	}
	if got := a.rootCoordinatorID(ctx, boltTask); got != "ciatto" {
		t.Fatalf("root coordinator=%q", got)
	}
	if a.taskReplyVisible(ctx, boltTask) {
		t.Fatal("worker reply should stay internal")
	}
	if got := a.callbackRecipientID(ctx, boltTask); got != "ciatto" {
		t.Fatalf("worker callback target=%q", got)
	}

	quillIDs, err := a.enqueue(ctx, who, "ciatto", "pesquise a documentação", "bolt",
		[]Bot{{ID: "quill", Name: "Quill", Nickname: "quill", Status: "active"}},
		"nested-quill", boltTask.RootID, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = quillIDs

	callbackIDs, err := a.enqueue(ctx, who, "ciatto", "resultado interno do Quill", "quill",
		[]Bot{{ID: "bolt", Name: "Bolt", Nickname: "bolt", Status: "active"}},
		"nested-quill-result", boltTask.RootID, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	var callback task
	if err := a.db.pool.QueryRow(ctx, `
SELECT id,workspace_id,channel_id,bot_id,sender_id,input,status,session_id,root_id,depth,revision,error_code,is_callback
FROM bot_tasks WHERE workspace_id=$1 AND id=$2
`, who.workspace, callbackIDs[0]).Scan(
		&callback.ID, &callback.Workspace, &callback.Channel, &callback.BotID, &callback.SenderID,
		&callback.Input, &callback.Status, &callback.Session, &callback.RootID, &callback.Depth,
		&callback.Revision, &callback.Error, &callback.Callback,
	); err != nil {
		t.Fatal(err)
	}
	if a.taskReplyVisible(ctx, callback) {
		t.Fatal("intermediate callback should remain hidden from the user")
	}
	if got := a.callbackRecipientID(ctx, callback); got != "ciatto" {
		t.Fatalf("nested callback should bubble to coordinator, got %q", got)
	}
	var callbackAudit int
	if err := a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND action='agent.handoff.queued' AND resource_id=$2`, who.workspace, callback.ID).Scan(&callbackAudit); err != nil {
		t.Fatal(err)
	}
	if callbackAudit != 1 {
		t.Fatalf("handoff audit count=%d want 1", callbackAudit)
	}

	coordIDs, err := a.enqueue(ctx, who, "ciatto", "resultado integrado do Bolt", "bolt",
		[]Bot{{ID: "ciatto", Name: "Ciatto", Nickname: "ciatto", Status: "active"}},
		"nested-final-result", boltTask.RootID, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	var coordinatorCallback task
	if err := a.db.pool.QueryRow(ctx, `
SELECT id,workspace_id,channel_id,bot_id,sender_id,input,status,session_id,root_id,depth,revision,error_code,is_callback
FROM bot_tasks WHERE workspace_id=$1 AND id=$2
`, who.workspace, coordIDs[0]).Scan(
		&coordinatorCallback.ID, &coordinatorCallback.Workspace, &coordinatorCallback.Channel, &coordinatorCallback.BotID,
		&coordinatorCallback.SenderID, &coordinatorCallback.Input, &coordinatorCallback.Status, &coordinatorCallback.Session,
		&coordinatorCallback.RootID, &coordinatorCallback.Depth, &coordinatorCallback.Revision, &coordinatorCallback.Error,
		&coordinatorCallback.Callback,
	); err != nil {
		t.Fatal(err)
	}
	if !a.taskReplyVisible(ctx, coordinatorCallback) {
		t.Fatal("coordinator synthesis must be user-visible")
	}
	if got := a.callbackRecipientID(ctx, coordinatorCallback); got != "" {
		t.Fatalf("coordinator callback loop detected: %q", got)
	}
}

func TestCollaborationDepthAllowsNestedReturnPath(t *testing.T) {
	if !validTaskEnqueueShape(6, 1, 10) {
		t.Fatal("depth 6 should support bounded nested work plus callback return path")
	}
	if validTaskEnqueueShape(7, 1, 10) {
		t.Fatal("depth greater than 6 should remain blocked")
	}
	if validTaskEnqueueShape(1, 0, 10) || validTaskEnqueueShape(1, 5, 10) {
		t.Fatal("target-count bounds regressed")
	}
	if normalizeExecutionBudget(executionBudget{MaxSteps: 8, MaxDelegations: 3, MaxToolFailures: 2}).MaxDelegations != 3 {
		t.Fatal("delegation budget unexpectedly changed")
	}
}

func TestTeamHandoffCarriesVerifiedOutcomeAndSanitizedActions(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	caps, _ := json.Marshal([]string{})
	for _, b := range []Bot{
		{ID: "ciatto", Name: "Ciatto", Nickname: "ciatto", Status: "active"},
		{ID: "bolt", Name: "Bolt", Nickname: "bolt", Status: "active"},
	} {
		if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bots(workspace_id,id,name,nickname,role,instructions,memory,status,capabilities,responsibilities)
VALUES($1,$2,$3,$4,'','','','active',$5,$5)
`, who.workspace, b.ID, b.Name, b.Nickname, caps); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := a.enqueueWithOptions(ctx, who, "ciatto", "@bolt verifique o serviço", "ciatto",
		[]Bot{{ID: "bolt", Name: "Bolt", Nickname: "bolt", Status: "active"}},
		"handoff-evidence-root", "", 0, enqueueOptions{UserMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	var taskRow task
	if err := a.db.pool.QueryRow(ctx, `
SELECT id,workspace_id,channel_id,bot_id,sender_id,input,status,session_id,root_id,depth,revision,error_code,is_callback
FROM bot_tasks WHERE workspace_id=$1 AND id=$2
`, who.workspace, ids[0]).Scan(
		&taskRow.ID, &taskRow.Workspace, &taskRow.Channel, &taskRow.BotID, &taskRow.SenderID,
		&taskRow.Input, &taskRow.Status, &taskRow.Session, &taskRow.RootID, &taskRow.Depth,
		&taskRow.Revision, &taskRow.Error, &taskRow.Callback,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_action_receipts(workspace_id,id,task_id,bot_id,step,action,plugin_id,tool,status,summary,request_hash)
VALUES($1,$2,$3,'bolt',0,'plugin','ops','health','succeeded','service healthy','test-request-hash')
`, who.workspace, newID("receipt"), taskRow.ID); err != nil {
		t.Fatal(err)
	}
	prompt := a.teamHandoffPromptV2(ctx, taskRow, Bot{ID: "bolt", Nickname: "bolt", Name: "Bolt"},
		"Confirmei que o serviço está saudável.", taskVerification{Outcome: "completed", Summary: "Health confirmado com sucesso."})
	for _, expected := range []string{
		"verified_outcome=completed",
		"Health confirmado com sucesso.",
		"plugin:health => succeeded",
		"service healthy",
		"worker=@bolt",
		"NÃO repita ações",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("handoff missing %q: %s", expected, prompt)
		}
	}
}
