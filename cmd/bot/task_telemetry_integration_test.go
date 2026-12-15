package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTaskTelemetryIsWorkspaceScopedAndContentFree(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	other := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Telemetry Bot", Nickname: "telemetry"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, bot.ID, "measure safely", "", []Bot{bot}, "telemetry-task", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	taskID := ids[0]
	_, err = a.db.pool.Exec(ctx, `INSERT INTO bot_ai_runs(
workspace_id,id,task_id,bot_id,phase,model_alias,model_resolved,provider,request_id,latency_ms,input_chars,output_chars,input_tokens,output_tokens,cost_micros,cost_known,success)
VALUES($1,$2,$3,$4,'plan','smart','model-x','provider-x','req-test-123',123,10,20,3,4,5,true,true)`,
		who.workspace, newID("airun"), taskID, bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.db.pool.Exec(ctx, `INSERT INTO bot_action_receipts(
workspace_id,id,task_id,bot_id,step,action,plugin_id,tool,status,summary,request_hash,duration_ms)
VALUES($1,$2,$3,$4,0,'plugin','ops','read_data','succeeded','SECRET-CONTENT-MUST-NOT-LEAK','hash',77)`,
		who.workspace, newID("receipt"), taskID, bot.ID)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/tasks/"+taskID+"/telemetry", nil)
	req.SetPathValue("id", taskID)
	res := httptest.NewRecorder()
	a.taskTelemetryHTTP(res, req, who)
	if res.Code != 200 {
		t.Fatalf("telemetry failed: %d %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "SECRET-CONTENT-MUST-NOT-LEAK") {
		t.Fatal("telemetry endpoint leaked receipt content")
	}
	var decoded taskTelemetryResponse
	if err := json.Unmarshal(res.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.TaskID != taskID || len(decoded.AI) != 1 || len(decoded.Actions) != 1 ||
		decoded.AILatencyMS != 123 || decoded.ActionLatencyMS != 77 {
		t.Fatalf("unexpected telemetry: %#v", decoded)
	}
	if decoded.AI[0].Phase != "plan" || decoded.AI[0].RequestID != "req-test-123" || decoded.Actions[0].Tool != "read_data" {
		t.Fatalf("telemetry metadata lost: %#v", decoded)
	}

	foreignReq := httptest.NewRequest("GET", "/api/tasks/"+taskID+"/telemetry", nil)
	foreignReq.SetPathValue("id", taskID)
	foreignRes := httptest.NewRecorder()
	a.taskTelemetryHTTP(foreignRes, foreignReq, other)
	if foreignRes.Code != 404 {
		t.Fatalf("foreign workspace read returned %d: %s", foreignRes.Code, foreignRes.Body.String())
	}
}
