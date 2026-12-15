package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A provider failure is already durable when a process restarts or a delegated
// task resumes the root chain. At MaxToolFailures=1 the replay must synthesize
// the verified limitation without spending another planner call or creating a
// duplicate failure receipt.
func TestToolFailureBudgetReplaySkipsPlannerAtLimitOne(t *testing.T) {
	var plannerCalls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
			return
		}
		if r.URL.Path == "/v1/generate/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"delta\",\"delta\":\"A ferramenta falhou e o limite de tentativas foi atingido.\"}\n\n"))
			_, _ = w.Write([]byte("data: {\"type\":\"done\",\"response\":{\"output\":\"A ferramenta falhou e o limite de tentativas foi atingido.\"}}\n\n"))
			return
		}
		var request struct {
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		var output string
		switch request.Metadata["phase"] {
		case "plan", "plan_retry", "plan_repair":
			plannerCalls.Add(1)
			output = `{"action":"plugin","plugin_id":"different-provider","tool":"retry","arguments":{}}`
		case "answer_readiness", "answer_readiness_retry":
			output = `{"ready":true,"reason":"o limite durável exige resposta de bloqueio","missing":"","next_step":""}`
		case "verify":
			output = `{"outcome":"blocked","summary":"Limite durável de falhas de ferramenta atingido."}`
		default:
			output = `{}`
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"output": output}})
	}))
	t.Cleanup(gateway.Close)

	a, who, bot := scheduleFixture(t)
	a.cfg.gatewayURL = gateway.URL
	ctx := context.Background()
	ids, err := a.enqueue(ctx, who, bot.ID, "/goal concluir sem repetir provider", "", []Bot{bot}, "tool-failure-replay-limit-one", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	budget, _ := json.Marshal(executionBudget{MaxSteps: 6, MaxDelegations: 0, MaxToolFailures: 1})
	brief, _ := json.Marshal(executionBrief{
		Objective:          "concluir sem repetir provider",
		AcceptanceCriteria: []string{"Responder com bloqueio verificável ao esgotar o limite"},
		Plan:               []string{"Usar o receipt durável e sintetizar a limitação"},
	})
	if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET execution_budget=$3,execution_brief=$4 WHERE workspace_id=$1 AND id=$2", who.workspace, ids[0], budget, brief); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := a.claimWorkspaceTask(ctx, who.workspace)
	if err != nil || !ok {
		t.Fatalf("claim failed ok=%t err=%v", ok, err)
	}
	if _, err = a.db.pool.Exec(ctx, `
INSERT INTO bot_action_receipts(workspace_id,id,task_id,bot_id,step,action,plugin_id,tool,status,summary,request_hash)
VALUES($1,$2,$3,$4,0,'plugin','provider-a','read','failed','provider 503',$5)
`, who.workspace, newID("receipt"), claimed.ID, bot.ID, newID("hash")); err != nil {
		t.Fatal(err)
	}

	verification, err := a.runTaskV2(ctx, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if plannerCalls.Load() != 0 {
		t.Fatalf("replay made %d planner calls after MaxToolFailures=1 was already exhausted", plannerCalls.Load())
	}
	if verification.Outcome != "blocked" {
		t.Fatalf("outcome=%q want blocked", verification.Outcome)
	}
	var failures int
	if err = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 AND action='plugin' AND status IN ('failed','unknown')", who.workspace, claimed.ID).Scan(&failures); err != nil {
		t.Fatal(err)
	}
	if failures != 1 {
		t.Fatalf("failure receipts=%d want 1; replay duplicated provider failure", failures)
	}
}
