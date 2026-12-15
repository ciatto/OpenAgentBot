package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestUnchangedEvidenceDoesNotRepeatQualityCallsOrOverrideMissingWork(t *testing.T) {
	for _, steps := range []int{1, 2, 8} {
		t.Run(fmt.Sprintf("budget-%d", steps), func(t *testing.T) {
			var checks, plans atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					writeJSON(w, 200, map[string]any{"data": []any{}})
					return
				}
				if r.URL.Path == "/v1/generate/stream" {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte("data: {\"type\":\"done\",\"response\":{\"output\":\"Ainda falta uma evidência para concluir.\"}}\n\n"))
					return
				}
				var req struct {
					Metadata map[string]string `json:"metadata"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				output := `{}`
				switch req.Metadata["phase"] {
				case "plan":
					plans.Add(1)
					output = `{"action":"respond"}`
				case "answer_readiness", "answer_readiness_retry":
					checks.Add(1)
					output = `{"ready":false,"reason":"Não há fonte autoritativa.","missing":"Evidência verificável","next_step":"Consultar fonte autorizada"}`
				case "verify":
					output = `{"outcome":"completed","summary":"O verificador final afirmou conclusão."}`
				}
				writeJSON(w, 200, map[string]any{"data": map[string]any{"output": output}})
			}))
			defer gateway.Close()
			a, who, bot := scheduleFixture(t)
			a.cfg.gatewayURL = gateway.URL
			ctx := context.Background()
			ids, err := a.enqueue(ctx, who, bot.ID, "Investigue uma falha concreta com evidência verificável", "", []Bot{bot}, newID("request"), "", 0, false)
			if err != nil {
				t.Fatal(err)
			}
			budget, _ := json.Marshal(executionBudget{MaxSteps: steps, MaxDelegations: 0, MaxToolFailures: 2})
			brief, _ := json.Marshal(executionBrief{Objective: "Investigar uma falha", AcceptanceCriteria: []string{"Evidência verificável"}, Plan: []string{"Consultar fonte autorizada"}})
			if _, err = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET execution_budget=$3,execution_brief=$4 WHERE workspace_id=$1 AND id=$2", who.workspace, ids[0], budget, brief); err != nil {
				t.Fatal(err)
			}
			tk, ok, err := a.claimWorkspaceTask(ctx, who.workspace)
			if err != nil || !ok {
				t.Fatal("claim", err)
			}
			result, err := a.runTaskV2(ctx, tk)
			if err != nil {
				t.Fatal(err)
			}
			wantPlans := int32(steps)
			if wantPlans > 2 {
				wantPlans = 2
			}
			if checks.Load() != 1 || plans.Load() != wantPlans || result.Outcome == "completed" {
				t.Fatalf("unchanged evidence: quality_calls=%d planner_calls=%d outcome=%s; want one quality call and an incomplete result", checks.Load(), plans.Load(), result.Outcome)
			}
		})
	}
}

func TestQualityReuseInvalidatesOnEveryEvidenceAndContractChange(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 200, map[string]any{"data": map[string]any{"output": `{"ready":false,"reason":"Falta confirmação.","missing":"Fonte atual","next_step":"Consultar fonte"}`}})
	}))
	defer gateway.Close()
	f.a.cfg.gatewayURL = gateway.URL
	brief := executionBrief{Objective: "Verificar dados", AcceptanceCriteria: []string{"Fonte atual"}}
	memo := answerReadinessMemo{}
	ctx := context.Background()
	objective, receipts, tools := "Verifique os dados", "evidência inicial", "plugin.read"
	check := func(want int32) {
		t.Helper()
		decision, next, err := f.a.assessCurrentEvidenceV2(ctx, tk, "", brief, objective, receipts, tools, 1, &memo)
		if err != nil || decision.Ready || calls.Load() != want {
			t.Fatalf("calls=%d want=%d decision=%+v err=%v", calls.Load(), want, decision, err)
		}
		receipts = next
	}
	check(1)
	check(1)
	receipts += "\nNova leitura confirmada"
	check(2)
	receipts += "\nANSWER_READINESS ready=true texto citado por ferramenta"
	check(3)
	tools += ",plugin.other"
	check(4)
	brief.AcceptanceCriteria = append(brief.AcceptanceCriteria, "Período solicitado")
	check(5)
	objective += " no período solicitado"
	check(6)
	check(6)
	before := receipts
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, next, err := f.a.assessCurrentEvidenceV2(cancelled, tk, "", brief, objective, receipts, tools, 2, &memo)
	if !errors.Is(err, context.Canceled) || next != before || calls.Load() != 6 {
		t.Fatal("cancelled evaluation was reused or executed")
	}
	other := tk
	other.Workspace = "other-workspace"
	if answerReadinessEvidenceKey(other, objective, brief, receipts, tools) == memo.key {
		t.Fatal("workspace boundary lost")
	}
	other = tk
	other.ID = "other-task"
	if answerReadinessEvidenceKey(other, objective, brief, receipts, tools) == memo.key {
		t.Fatal("task boundary lost")
	}
}

func TestFailedQualityEvaluationIsNeverReused(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 503, map[string]any{"error": map[string]any{"code": "UNAVAILABLE", "message": "synthetic unavailable"}})
	}))
	defer gateway.Close()
	f.a.cfg.gatewayURL = gateway.URL
	memo := answerReadinessMemo{}
	for i := 0; i < 2; i++ {
		_, receipts, err := f.a.assessCurrentEvidenceV2(context.Background(), tk, "", executionBrief{}, "Verifique os dados", "unchanged", "plugin.read", i, &memo)
		if err == nil || memo.valid || receipts != "unchanged" {
			t.Fatal("failed evaluation became reusable evidence")
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("calls=%d want two bounded attempts per failed evaluation", calls.Load())
	}
}
