package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCancelledGenerationStillRecordsUnknownCostAttempt(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req any
		_ = json.NewDecoder(r.Body).Decode(&req)
		<-r.Context().Done()
	}))
	defer server.Close()
	f.a.cfg.gatewayURL = server.URL
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := f.a.generateForTaskV2(ctx, tk, "test", tk.ID+":timeout", "context_update", 20)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline: %v", err)
	}
	var count int
	if err := f.a.db.pool.QueryRow(context.Background(), "SELECT count(*) FROM bot_ai_runs WHERE workspace_id=$1 AND task_id=$2 AND phase='context_update' AND NOT success AND NOT cost_known", f.ws, tk.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("attempt lost: %d %v", count, err)
	}
}
func TestGatewayReplayDoesNotDoubleCountRecordedCost(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeJSON(w, 200, map[string]any{"data": map[string]any{"id": "airq_same_billed_operation", "output": "OK", "model": "openai/gpt-6-luna", "input_tokens": 100, "output_tokens": 2, "cost_known": true, "cost_micros": 137}})
	}))
	defer server.Close()
	f.a.cfg.gatewayURL = server.URL
	for i := 0; i < 2; i++ {
		if _, err := f.a.generateForTaskV2(context.Background(), tk, "same input", tk.ID+":same-key", "verify", 20); err != nil {
			t.Fatal(err)
		}
	}
	var count, cost int64
	if err := f.a.db.pool.QueryRow(context.Background(), "SELECT count(*),sum(cost_micros) FROM bot_ai_runs WHERE workspace_id=$1 AND task_id=$2", f.ws, tk.ID).Scan(&count, &cost); err != nil || count != 1 || cost != 137 || requests.Load() != 2 {
		t.Fatalf("replay billing count=%d cost=%d requests=%d err=%v", count, cost, requests.Load(), err)
	}
	if aiRunObservationID(tk, "") == aiRunObservationID(tk, "") {
		t.Fatal("unknown attempts collapsed")
	}
	other := tk
	other.Workspace = "other"
	if aiRunObservationID(tk, "airq_same_billed_operation") == aiRunObservationID(other, "airq_same_billed_operation") {
		t.Fatal("workspace boundary lost")
	}
	if aiRunObservationID(tk, "airq_first") == aiRunObservationID(tk, "airq_second") {
		t.Fatal("separate cached-prefix inferences collapsed")
	}
}

func TestStreamReplayKeepsOneInferenceCostObservation(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"done\",\"response\":{\"id\":\"airq_stream_same_operation\",\"output\":\"OK\",\"cost_known\":true,\"cost_micros\":137,\"input_tokens\":100,\"output_tokens\":2}}\n\n"))
	}))
	defer server.Close()
	f.a.cfg.gatewayURL = server.URL
	for i := 0; i < 2; i++ {
		m := Message{ID: newID("msg"), Channel: tk.Channel, TaskID: tk.ID, SenderID: "ciatto", Name: "Ciatto", Role: "bot", Status: "streaming", At: time.Now().UTC()}
		if err := f.a.persistMessage(context.Background(), tk, &m); err != nil {
			t.Fatal(err)
		}
		if err := f.a.streamReplyV2(context.Background(), f.owner, tk, &m, "test", 20); err != nil {
			t.Fatal(err)
		}
	}
	var count, cost int64
	if err := f.a.db.pool.QueryRow(context.Background(), "SELECT count(*),sum(cost_micros) FROM bot_ai_runs WHERE workspace_id=$1 AND task_id=$2", f.ws, tk.ID).Scan(&count, &cost); err != nil || count != 1 || cost != 137 {
		t.Fatalf("stream replay count=%d cost=%d err=%v", count, cost, err)
	}
}
