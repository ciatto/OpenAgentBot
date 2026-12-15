package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTaskTelemetryStartupUsesOperationStartNotReceiptEnd(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Telemetry Start", Nickname: "telemetry_start"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, bot.ID, "measure startup", "", []Bot{bot}, "telemetry-start-time", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	taskID := ids[0]

	created := time.Date(2026, 10, 5, 3, 0, 0, 0, time.UTC)
	if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET created_at=$3 WHERE workspace_id=$1 AND id=$2", who.workspace, taskID, created); err != nil {
		t.Fatal(err)
	}
	aiRecordedAt := created.Add(2 * time.Second)
	if _, err = a.db.pool.Exec(ctx, `INSERT INTO bot_ai_runs(
workspace_id,id,task_id,bot_id,phase,model_alias,model_resolved,provider,latency_ms,input_chars,output_chars,input_tokens,output_tokens,cost_micros,cost_known,success,created_at)
VALUES($1,$2,$3,$4,'plan','smart','model-x','provider-x',1500,10,20,3,4,5,true,true,$5)`,
		who.workspace, newID("airun"), taskID, bot.ID, aiRecordedAt); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/tasks/"+taskID+"/telemetry", nil)
	req.SetPathValue("id", taskID)
	res := httptest.NewRecorder()
	a.taskTelemetryHTTP(res, req, who)
	if res.Code != 200 {
		t.Fatalf("telemetry failed: %d %s", res.Code, res.Body.String())
	}
	var decoded taskTelemetryResponse
	if err := json.Unmarshal(res.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.StartupMS != 500 {
		t.Fatalf("startup_ms=%d want=500; created_at is recorded after the 1500ms AI call and must be shifted back to its observed start", decoded.StartupMS)
	}
	if decoded.FirstActivityAt == nil || !decoded.FirstActivityAt.Equal(created.Add(500*time.Millisecond)) {
		t.Fatalf("first_activity_at=%v want=%v", decoded.FirstActivityAt, created.Add(500*time.Millisecond))
	}
}
