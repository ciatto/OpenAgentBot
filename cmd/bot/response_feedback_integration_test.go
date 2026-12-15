package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResponseFeedbackIsWorkspaceScopedAndIdempotent(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	other := testActor(t, a)

	bot, err := a.saveBot(ctx, who, Bot{Name: "Feedback Bot", Nickname: "feedback"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, bot.ID, "answer well", "", []Bot{bot}, "feedback-task", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	taskID := ids[0]
	messageID := newID("msg")
	_, err = a.db.pool.Exec(ctx, `
INSERT INTO bot_messages(id,workspace_id,channel_id,sender_id,sender_name,role,content,status,task_id)
VALUES($1,$2,$3,$4,$5,'bot','response body','complete',$6)
`, messageID, who.workspace, bot.ID, bot.ID, bot.Name, taskID)
	if err != nil {
		t.Fatal(err)
	}

	post := func(actor actor, rating int, reason, note string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(responseFeedbackInput{
			MessageID: messageID,
			Rating:    rating,
			Reason:    reason,
			Note:      note,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/feedback", bytes.NewReader(body))
		req.SetPathValue("id", taskID)
		res := httptest.NewRecorder()
		a.responseFeedbackHTTP(res, req, actor)
		return res
	}

	first := post(who, 1, "helpful", "")
	if first.Code != http.StatusOK {
		t.Fatalf("positive feedback failed: %d %s", first.Code, first.Body.String())
	}
	var positive responseFeedbackSummary
	if err := json.Unmarshal(first.Body.Bytes(), &positive); err != nil {
		t.Fatal(err)
	}
	if positive.Positive != 1 || positive.Negative != 0 || positive.Current == nil || positive.Current.Rating != 1 {
		t.Fatalf("unexpected positive summary: %#v", positive)
	}

	second := post(who, -1, "shallow", "faltou profundidade")
	if second.Code != http.StatusOK {
		t.Fatalf("feedback update failed: %d %s", second.Code, second.Body.String())
	}
	var negative responseFeedbackSummary
	if err := json.Unmarshal(second.Body.Bytes(), &negative); err != nil {
		t.Fatal(err)
	}
	if negative.Positive != 0 || negative.Negative != 1 || negative.Current == nil ||
		negative.Current.Rating != -1 || negative.Current.Reason != "shallow" {
		t.Fatalf("feedback was not updated idempotently: %#v", negative)
	}

	var count int
	if err := a.db.pool.QueryRow(ctx,
		"SELECT count(*) FROM bot_response_feedback WHERE workspace_id=$1 AND task_id=$2",
		who.workspace, taskID,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("feedback update created %d rows, want 1", count)
	}

	foreign := post(other, -1, "incorrect", "")
	if foreign.Code != http.StatusNotFound {
		t.Fatalf("foreign workspace feedback returned %d: %s", foreign.Code, foreign.Body.String())
	}

	telemetryReq := httptest.NewRequest(http.MethodGet, "/api/tasks/"+taskID+"/telemetry", nil)
	telemetryReq.SetPathValue("id", taskID)
	telemetryRes := httptest.NewRecorder()
	a.taskTelemetryHTTP(telemetryRes, telemetryReq, who)
	if telemetryRes.Code != http.StatusOK {
		t.Fatalf("telemetry failed: %d %s", telemetryRes.Code, telemetryRes.Body.String())
	}
	var telemetry taskTelemetryResponse
	if err := json.Unmarshal(telemetryRes.Body.Bytes(), &telemetry); err != nil {
		t.Fatal(err)
	}
	if telemetry.Feedback.Current == nil || telemetry.Feedback.Current.Rating != -1 ||
		telemetry.Feedback.Negative != 1 {
		t.Fatalf("telemetry did not include feedback: %#v", telemetry.Feedback)
	}
}

func TestResponseFeedbackRejectsMismatchedMessageAndReason(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Feedback Guard", Nickname: "feedback_guard"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := a.enqueue(ctx, who, bot.ID, "answer", "", []Bot{bot}, "feedback-guard-task", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	taskID := ids[0]

	cases := []responseFeedbackInput{
		{MessageID: "msg_not_owned", Rating: -1, Reason: "incorrect"},
		{Rating: -1, Reason: "helpful"},
		{Rating: 1, Reason: "incorrect"},
		{Rating: 0, Reason: "other"},
	}
	for _, in := range cases {
		raw, _ := json.Marshal(in)
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/feedback", bytes.NewReader(raw))
		req.SetPathValue("id", taskID)
		res := httptest.NewRecorder()
		a.responseFeedbackHTTP(res, req, who)
		if res.Code == http.StatusOK {
			t.Fatalf("invalid feedback accepted: %#v", in)
		}
	}
}
