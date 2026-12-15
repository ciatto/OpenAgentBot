package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCoordinatorInspectsTaskEvidenceWithoutPrivatePayloads(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	for i, act := range []action{
		{Action: "plugin", PluginID: builtinPluginID, Tool: "run_python"},
		{Action: "plugin", PluginID: "connected-test", Tool: "lookup"},
		{Action: "update_bot"}, {Action: "remember"}, {Action: "respond"},
	} {
		if err := f.a.recordActionReceipt(ctx, tk, "ciatto", i, act, "succeeded", `{"memory":"private-must-not-escape","credential":"hidden-fixture"}`, 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	result, err := f.a.inspectCoordinatorTask(ctx, tk, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	data := result.(map[string]any)
	if data["receipt_count"] != 5 || data["has_more"] != true || data["next_offset"] != 4 {
		t.Fatalf("inspection pagination: %#v", data)
	}
	receipts := data["receipts"].([]map[string]any)
	if receipts[0]["origin"] != "native_tool" || receipts[1]["origin"] != "connected_plugin" || receipts[2]["origin"] != "native_action" || receipts[0]["executed_at"] == nil {
		t.Fatalf("invocation provenance lost: %#v", receipts)
	}
	raw, _ := json.Marshal(data)
	for _, secret := range []string{"private-must-not-escape", "hidden-fixture", "session_id", "instructions", "owner-private"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("inspection leaked %s", secret)
		}
	}
	last, err := f.a.inspectCoordinatorTask(ctx, tk, tk.ID, 4)
	if err != nil || last.(map[string]any)["has_more"] != false {
		t.Fatalf("last page: %#v %v", last, err)
	}
	foreign, _, foreignTask := coordinatorFixture(t)
	if _, err = f.a.inspectCoordinatorTask(ctx, tk, foreignTask.ID, 0); !errors.Is(err, errInvalid) {
		t.Fatalf("foreign task exposed (%s): %v", foreign.ws, err)
	}
	for _, invalid := range []task{{ID: tk.ID, BotID: f.bot.ID, Workspace: f.ws}, {ID: tk.ID, BotID: "ciatto", Workspace: f.ws, Callback: true}} {
		if _, err = f.a.inspectCoordinatorTask(ctx, invalid, tk.ID, 0); !errors.Is(err, errActionDenied) {
			t.Fatalf("unauthorized inspection: %v", err)
		}
	}
}

func TestDelegatedCompositionWritesThenReturnsForReview(t *testing.T) {
	f, coordinator, parent := coordinatorFixture(t)
	ctx := context.Background()
	child := reviewWorker(t, f, parent, coordinator, 0)
	child.Input = "Teste de coordenação — Quill. Produza um texto curto. Use apenas escrita e análise."
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET input=$3 WHERE workspace_id=$1 AND id=$2", f.ws, child.ID, child.Input); err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/generate/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"done\",\"response\":{\"output\":\"Receba a entrega, confira a evidência e atribua o próximo passo.\"}}\n\n"))
			return
		}
		var req struct {
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Metadata["phase"] != "verify" {
			t.Errorf("composition unexpectedly requires planning/evidence: %s", req.Metadata["phase"])
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"output": `{"outcome":"completed","summary":"Texto entregue."}`}})
	}))
	defer gateway.Close()
	f.a.cfg.gatewayURL = gateway.URL
	verification, err := f.a.runTaskV2(ctx, child)
	if err != nil || verification.Outcome != "completed" {
		t.Fatalf("composition failed: %+v %v", verification, err)
	}
	review := returnedReview(t, f, child)
	if review.Callback || !strings.Contains(review.Input, "Receba a entrega") {
		t.Fatalf("draft did not return for actionable review: %+v", review)
	}
}

func TestDelegatedCompositionDoesNotWaitForExternalEvidence(t *testing.T) {
	for _, input := range []string{
		"Teste de coordenação — Quill, rodada 1. Produza um texto em português de até 80 palavras.",
		"Teste de coordenação — Bolt, rodada 1. Entregue três critérios testáveis de qualidade. Trabalhe somente com escrita e análise.",
		"Rodada 2 — Use apenas escrita e análise para refinar a entrega.",
		"Quill, rodada 1. Escreva um texto curto. Somente escrita e análise; não delegue, não execute testes nem altere recursos.",
	} {
		if !isConversationalOnlyObjective(input) {
			t.Fatalf("composition incorrectly requires external actions: %s", input)
		}
	}
	for _, input := range []string{
		"Produza um texto e publique no site", "Coordene Bolt para produzir três critérios testáveis", "Delegue três critérios testáveis a Bolt",
		"Produza um texto e consulte os preços atuais", "Use apenas escrita e análise e envie um email ao cliente",
		"Não publique o rascunho; envie a versão final", "Não execute testes, mas rode a API para verificar a resposta",
	} {
		if isConversationalOnlyObjective(input) {
			t.Fatalf("operational request downgraded to composition: %s", input)
		}
	}
}
