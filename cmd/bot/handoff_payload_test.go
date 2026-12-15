package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTeamHandoffPayloadPreservesEnvelopeAndInstructions(t *testing.T) {
	workerTask := task{ID: "task_worker_reference", RootID: "chain_root_reference", Input: strings.Repeat("ação🧪", 1000)}
	worker := Bot{Nickname: "bolt"}
	verification := taskVerification{Outcome: "partial", Summary: strings.Repeat("verificado🧪", 200)}
	prompt := formatTeamHandoffPrompt(workerTask, worker, strings.Repeat("relatório🧪", 2000), verification, strings.Repeat("receipt🧪", 800), 2)
	if len(prompt) > 24000 || !utf8.ValidString(prompt) {
		t.Fatalf("invalid transport: bytes=%d utf8=%t", len(prompt), utf8.ValidString(prompt))
	}
	for _, field := range []string{
		"[TEAM_HANDOFF]\nworker=@bolt\nworker_task_id=task_worker_reference\nroot_id=chain_root_reference\n",
		"verified_outcome=partial\n",
		"pending_chain_tasks=2\n",
		"[/TEAM_HANDOFF]\n",
		"worker_task_id referencia o estado e os receipts persistidos, não a recuperação do relatório completo.",
	} {
		if !strings.Contains(prompt, field) {
			t.Fatalf("missing complete envelope field %q", field)
		}
	}
	if got := strings.Count(prompt, "[TRUNCATED; evidence via worker_task_id/receipts]"); got != 4 {
		t.Fatalf("truncated sections=%d want 4", got)
	}
	expectedInstructions := "Este é um handoff interno entre agentes, não um novo pedido do usuário. " +
		"Absorva o resultado no contexto da conversa e NÃO repita ações/ferramentas já concluídas pelo worker. " +
		"Confie mais no outcome/resumo verificado e nos receipts sanitizados do que em promessas textuais do worker. " +
		"Se ainda houver trabalho da cadeia em andamento, atualize o usuário de forma breve somente quando isso for útil. " +
		"Se a cadeia estiver concluída, entregue uma síntese final clara dizendo qual agente concluiu o quê, o resultado e qualquer pendência real."
	if !strings.Contains(prompt, "[/TEAM_HANDOFF]\n"+expectedInstructions) {
		t.Fatal("handoff close tag or original final instructions were truncated")
	}
}

func TestTeamHandoffPayloadPreservesSmallFieldsWhileBoundingLargeFields(t *testing.T) {
	for _, small := range []string{"", "x", "🧪", "Resumo verificado curto."} {
		t.Run(small, func(t *testing.T) {
			workerTask := task{ID: "task_worker_reference", RootID: "chain_root_reference", Input: strings.Repeat("objective ", 800)}
			prompt := formatTeamHandoffPrompt(workerTask, Bot{Nickname: "bolt"}, strings.Repeat("report ", 4000),
				taskVerification{Outcome: "completed", Summary: small}, strings.Repeat("receipt ", 1500), 0)
			if len(prompt) > 24000 || !utf8.ValidString(prompt) {
				t.Fatalf("invalid transport: bytes=%d utf8=%t", len(prompt), utf8.ValidString(prompt))
			}
			if !strings.Contains(prompt, "verified_summary="+small+"\npending_chain_tasks=0\n") {
				t.Fatal("small verified summary lost when large sections were bounded")
			}
		})
	}
}

func TestTeamHandoffPayloadKeepsShortContentComplete(t *testing.T) {
	prompt := formatTeamHandoffPrompt(task{ID: "task_worker", RootID: "chain_root", Input: "  objetivo  "},
		Bot{Nickname: "bolt"}, "  relatório completo  ", taskVerification{Outcome: "completed", Summary: "  validado  "},
		"  receipt sanitizado  ", 0)
	for _, expected := range []string{
		"worker_objective=objetivo\n",
		"verified_summary=validado\n",
		"verified_actions=receipt sanitizado\n",
		"worker_report=relatório completo\n",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("short handoff lost %q", expected)
		}
	}
	if strings.Contains(prompt, "[TRUNCATED") {
		t.Fatal("short complete handoff incorrectly marked as truncated")
	}
}
