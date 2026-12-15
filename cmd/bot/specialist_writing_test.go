package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNaturalDelegatedDraftUsesSemanticBriefWithoutPlannerPolling(t *testing.T) {
	f, coordinator, parent := coordinatorFixture(t)
	ctx := context.Background()
	child := reviewWorker(t, f, parent, coordinator, 0)
	child.Input = "Redação de laboratório, primeira rodada: escreva um rascunho original em português explicando como o G7 pode produzir e publicar conteúdo útil para seus leitores. Apenas escrita e análise: não faça pesquisa externa, publicação, alterações de recursos ou delegação."
	if isConversationalOnlyObjective(child.Input) {
		t.Fatal("fixture must exercise the semantic path, not a literal writing prefix")
	}
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET input=$3 WHERE workspace_id=$1 AND id=$2", f.ws, child.ID, child.Input); err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input    string            `json:"input"`
			Metadata map[string]string `json:"metadata"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		phase := req.Metadata["phase"]
		calls[phase]++
		switch phase {
		case "brief":
			writeJSON(w, 200, map[string]any{"data": map[string]any{"output": `{"delivery_mode":"text_only","objective":"Redigir rascunho, sem publicar","requirements":["Originalidade"],"acceptance_criteria":["Texto útil ao leitor"],"plan":["Redigir o texto"],"evidence_required":["O texto entregue"]}`}})
		case "final":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"done\",\"response\":{\"output\":\"O G7 pode ouvir seus leitores, apurar dúvidas relevantes e apresentar orientações claras, com fontes identificadas e revisão cuidadosa.\"}}\n\n"))
		case "verify":
			if !strings.Contains(req.Input, "EXECUÇÃO SOMENTE TEXTUAL COMPROVADA PELO SERVIDOR") {
				t.Error("text itself was not recognized as evidence")
			}
			writeJSON(w, 200, map[string]any{"data": map[string]any{"output": `{"outcome":"completed","summary":"Rascunho entregue, sem execução externa."}`}})
		default:
			t.Errorf("unnecessary phase %s", phase)
			writeJSON(w, 500, map[string]any{})
		}
	}))
	defer gateway.Close()
	f.a.cfg.gatewayURL = gateway.URL
	verification, err := f.a.runTaskV2(ctx, child)
	if err != nil || verification.Outcome != "completed" {
		t.Fatalf("%+v %v", verification, err)
	}
	if len(calls) != 3 || calls["brief"] != 1 || calls["final"] != 1 || calls["verify"] != 1 {
		t.Fatalf("unbounded composition calls: %+v", calls)
	}
	review := returnedReview(t, f, child)
	if review.Callback || !strings.Contains(review.Input, "O G7 pode ouvir") {
		t.Fatalf("result missing from normal coordinator review: %+v", review)
	}
}
func TestTextOnlyBriefCannotSkipCoordinatorOrCallbackWork(t *testing.T) {
	brief := executionBrief{DeliveryMode: "text_only"}
	for _, test := range []struct {
		task        task
		bot, review string
		want        bool
	}{{task{}, "writer", "", true}, {task{}, "ciatto", "", false}, {task{Callback: true}, "writer", "", false}, {task{}, "writer", "original owner objective", false}} {
		if got := specialistTextOnlyBrief(test.task, test.bot, brief, test.review); got != test.want {
			t.Fatalf("%+v got %v", test, got)
		}
	}
	if specialistTextOnlyBrief(task{}, "writer", executionBrief{DeliveryMode: "actions"}, "") {
		t.Fatal("actions collapsed into writing")
	}
	b := fallbackExecutionBrief("test")
	b.DeliveryMode = "invented"
	if validExecutionBrief(b) {
		t.Fatal("unknown mode accepted")
	}
}
