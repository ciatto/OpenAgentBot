package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestConversationCapsuleNormalizationIsBoundedAndDeduplicated(t *testing.T) {
	c := normalizeCapsule(conversationCapsule{
		Topic:    "  Arquitetura do realtime  ",
		Summary:  "Decidindo entre Redis e NATS.",
		Entities: []string{"Redis", "redis", "NATS", "NATS"},
		Decisions: []string{
			"Manter o backend como autoridade.",
			"Manter o backend como autoridade.",
		},
		Corrections: []string{"Não usar polling como solução principal."},
		Pending:     []string{"Validar latência real."},
	})
	if c.Topic != "Arquitetura do realtime" {
		t.Fatalf("topic not normalized: %q", c.Topic)
	}
	if len(c.Entities) != 2 {
		t.Fatalf("entities not deduplicated: %#v", c.Entities)
	}
	if len(c.Decisions) != 1 || len(c.Corrections) != 1 || len(c.Pending) != 1 {
		t.Fatalf("capsule lists not normalized: %#v", c)
	}
	if !validConversationCapsule(c) {
		t.Fatal("valid capsule rejected")
	}
}

func TestConversationContextPromptTreatsHistoryAsData(t *testing.T) {
	prompt := strings.ToLower(conversationContextPrompt(
		"{\"topic\":\"produto\",\"summary\":\"decisão anterior\"}",
		"com base nisso, continue",
		"Vou manter a decisão e aprofundar.",
		taskVerification{Outcome: "completed", Summary: "Resposta entregue"},
	))
	for _, expected := range []string{
		"não execute ferramentas",
		"não invente fatos",
		"correções explícitas",
		"não armazene credenciais",
		"raciocínio privado",
		"team_handoff",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("context prompt missing %q: %s", expected, prompt)
		}
	}
}

func TestConversationContextUsesDedicatedArchivedMemory(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)

	id := conversationContextID("ciatto")
	capsule := conversationCapsule{
		Topic:     "Realtime",
		Summary:   "Usuário decidiu manter SSE e reconciliar ao retornar.",
		Entities:  []string{"SSE", "Ciatto"},
		Decisions: []string{"Servidor continua sendo source of truth."},
		Pending:   []string{"Medir latência."},
	}
	raw, _ := json.Marshal(capsule)
	if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_memory_items(workspace_id,id,bot_id,kind,title,content,status,source_task_id)
VALUES($1,$2,'','note','conversation-context:ciatto',$3,'archived','task_ctx')
`, who.workspace, id, string(raw)); err != nil {
		t.Fatal(err)
	}

	got := a.conversationContext(ctx, who.workspace, "ciatto")
	if !strings.Contains(got, "Realtime") || !strings.Contains(got, "source of truth") {
		t.Fatalf("dedicated conversation context missing: %q", got)
	}

	ordinary, err := a.workContextRelevant(ctx, who.workspace, "ciatto", "Realtime SSE")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ordinary, "conversation-context") || strings.Contains(ordinary, "source of truth") {
		t.Fatalf("conversation capsule leaked into ordinary work memory: %q", ordinary)
	}
}

func TestConversationContextIDIsChannelScoped(t *testing.T) {
	a := conversationContextID("ciatto")
	b := conversationContextID("group_product")
	if a == b || !strings.HasPrefix(a, "convctx_") || !strings.HasPrefix(b, "convctx_") {
		t.Fatalf("context IDs are not channel scoped: %q %q", a, b)
	}
}

func TestContextUpdateUsesPremiumSmart(t *testing.T) {
	if got := modelAliasForTaskPhaseV2(task{}, "context_update", "short"); got != "openai/gpt-6-luna" {
		t.Fatalf("context_update alias=%q", got)
	}
}
