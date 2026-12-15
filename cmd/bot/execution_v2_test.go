package main

import (
	"strings"
	"testing"
)

func TestCostTelemetryPreservesKnownZero(t *testing.T) {
	cost, known := costTelemetry(map[string]any{"cost_micros": float64(0), "cost_known": true})
	if cost != 0 || !known {
		t.Fatalf("known zero cost was lost: cost=%d known=%v", cost, known)
	}
	cost, known = costTelemetry(map[string]any{"cost_micros": float64(42)})
	if cost != 42 || !known {
		t.Fatalf("legacy positive cost compatibility failed: cost=%d known=%v", cost, known)
	}
	cost, known = costTelemetry(map[string]any{"cost_micros": float64(0)})
	if cost != 0 || known {
		t.Fatalf("legacy unknown zero cost was misclassified: cost=%d known=%v", cost, known)
	}
}

func TestModelRoutingContainsCostAcrossGoalsAndContext(t *testing.T) {
	for _, key := range []string{"CIATTO_BOT_MODEL_ECONOMY", "CIATTO_BOT_MODEL_WORKHORSE", "CIATTO_BOT_MODEL_ESCALATION"} {
		t.Setenv(key, "")
	}
	for _, job := range []task{{}, {Goal: true}, {Depth: 3, Goal: true}} {
		for _, input := range []string{"short", strings.Repeat("x", 30000)} {
			for _, phase := range []string{"plan", "brief", "final", "plan_retry", "presentation_repair", "answer_readiness", "answer_readiness_retry"} {
				if got := modelAliasForTaskPhaseV2(job, phase, input); got != "openai/gpt-6.1-terra" {
					t.Fatalf("%s: %s", phase, got)
				}
			}
			for _, phase := range []string{"verify", "context_update", "after_action_review"} {
				if got := modelAliasForTaskPhaseV2(job, phase, input); got != "openai/gpt-6-luna" {
					t.Fatalf("%s: %s", phase, got)
				}
			}
			if got := modelAliasForTaskPhaseV2(job, "plan_repair", input); got != "openai/gpt-6.2-sol" {
				t.Fatal(got)
			}
		}
	}
	t.Setenv("CIATTO_BOT_MODEL_ESCALATION", "openai/gpt-6.1-sol")
	if got := modelAliasForTaskPhaseV2(task{}, "plan_repair", "repair"); got != "openai/gpt-6.1-sol" {
		t.Fatalf("operator escalation override was ignored: %s", got)
	}
	t.Setenv("CIATTO_BOT_MODEL_WORKHORSE", "premium/smart")
	if got := modelAliasForTaskPhaseV2(task{}, "final", "short"); got != "premium/smart" {
		t.Fatal(got)
	}
}

func TestActionCatalogExposesConversationAdministration(t *testing.T) {
	catalog := actionCatalogV2()
	for _, required := range []string{
		"update_bot",
		"create_schedule",
		"update_schedule",
		"schedule_control",
		"remember_item",
		"learn_skill",
		"set_policy",
		"plugin",
	} {
		if !strings.Contains(catalog, required) {
			t.Fatalf("action catalog is missing %q", required)
		}
	}
	if strings.Contains(catalog, "use o botão Tarefas") {
		t.Fatal("conversation catalog still redirects scheduling to the form")
	}
}

func TestBotPatchKeepsIdentityAndRoleSeparate(t *testing.T) {
	current := Bot{
		ID: "bot_123", Name: "Engineer", Nickname: "engineer", Role: "Engenharia",
		Capabilities: []string{"Go"}, Responsibilities: []string{"Entregar software"},
		Instructions: "Build carefully.", Memory: "private", Status: "active", Revision: 7,
	}
	updated := mergeBotPatchV2(current, Bot{Name: "Nilo", Nickname: "nilo"})
	if updated.ID != current.ID || updated.Revision != current.Revision {
		t.Fatal("friendly rename changed persistent identity")
	}
	if updated.Name != "Nilo" || updated.Nickname != "nilo" {
		t.Fatalf("rename failed: %+v", updated)
	}
	if updated.Role != "Engenharia" || len(updated.Capabilities) != 1 || updated.Capabilities[0] != "Go" || updated.Instructions != current.Instructions || updated.Memory != current.Memory {
		t.Fatal("friendly rename erased operational identity")
	}
}

func TestRiskyToolClassificationDefaultsToConfirmation(t *testing.T) {
	for _, safe := range []string{"get_status", "list_files", "read_document", "search_logs", "fetch_item", "inspect_config"} {
		if riskyTool(safe) {
			t.Fatalf("read-like tool classified as risky: %s", safe)
		}
	}
	for _, risky := range []string{"send_email", "delete_file", "deploy", "update_customer", "create_payment"} {
		if !riskyTool(risky) {
			t.Fatalf("side-effect tool classified as read-only: %s", risky)
		}
	}
}

func TestStructuredBotStringsRejectDuplicatesAndOversize(t *testing.T) {
	if !validBotStrings([]string{"Go", "Infraestrutura"}, 3, 20) {
		t.Fatal("valid bot capabilities rejected")
	}
	if validBotStrings([]string{"Go", "go"}, 3, 20) {
		t.Fatal("case-insensitive duplicate capability accepted")
	}
	if validBotStrings([]string{"", "Go"}, 3, 20) {
		t.Fatal("empty capability accepted")
	}
}

func TestPremiumResponseGuidanceIsDirectAndScopeHonest(t *testing.T) {
	guidance := strings.ToLower(premiumResponseGuidance())
	for _, required := range []string{
		"comece pela resposta",
		"sem preâmbulo",
		"não narre",
		"tabela somente",
		"paginados",
		"não chame",
		"evidência",
	} {
		if !strings.Contains(guidance, required) {
			t.Fatalf("premium response guidance is missing %q", required)
		}
	}
}

func TestConversationalResponsePromptIsPremiumAndControlPlaneFree(t *testing.T) {
	bot := Bot{
		Name: "Ciatto", Nickname: "ciatto", Role: "Coordenador executivo",
		Personality:  []string{"estrategico", "pragmatico"},
		Instructions: "Seja útil e direto.",
		Memory:       "O usuário prefere respostas em português.",
	}
	prompt := conversationalResponsePromptV2(
		bot,
		"Me ajude a escolher a melhor opção",
		"Me ajude a escolher a melhor opção",
		"Você: Estou comparando duas opções.\nCiatto: Posso comparar pelos trade-offs.",
	)
	lower := strings.ToLower(prompt)
	for _, required := range []string{
		"modo conversa premium",
		"trade-offs",
		"histórico autorizado",
		"me ajude a escolher",
		"natural",
	} {
		if !strings.Contains(lower, required) {
			t.Fatalf("conversation prompt missing %q: %s", required, prompt)
		}
	}
	for _, forbidden := range []string{
		"receipts verificados desta tarefa",
		"catálogo operacional disponível nesta tarefa",
		"responda somente json",
	} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("conversation prompt leaked control-plane text %q: %s", forbidden, prompt)
		}
	}
}

func TestPremiumResponseGuidanceAvoidsRoboticReportStyle(t *testing.T) {
	guidance := strings.ToLower(premiumResponseGuidance())
	for _, required := range []string{
		"assistente premium",
		"não soe como log",
		"perguntas simples",
		"trade-offs",
		"não transforme toda resposta em checklist",
		"perguntas desnecessárias",
	} {
		if !strings.Contains(guidance, required) {
			t.Fatalf("premium response guidance missing %q", required)
		}
	}
}

func TestOperationalResponsePromptUsesEvidenceWithoutPlannerNoise(t *testing.T) {
	bot := Bot{Name: "Ciatto", Nickname: "ciatto", Role: "Coordenador executivo"}
	brief := executionBrief{
		Objective:          "Verificar o estado do serviço",
		AcceptanceCriteria: []string{"Estado atual confirmado"},
		Plan:               []string{"Consultar a fonte autoritativa"},
	}
	prompt := operationalResponsePromptV2(
		bot,
		"Veja se o serviço está funcionando e me diga o resultado.",
		"Verificar o estado do serviço",
		brief,
		"PLUGIN_RESULT plugin=\"ops\" tool=\"health\" is_error=false status=healthy",
		true,
	)
	lower := strings.ToLower(prompt)
	for _, required := range []string{
		"modo síntese premium",
		"estado do serviço",
		"evidências verificadas",
		"status=healthy",
		"resultado",
	} {
		if !strings.Contains(lower, required) {
			t.Fatalf("operational response prompt missing %q: %s", required, prompt)
		}
	}
	for _, forbidden := range []string{
		"catálogo operacional disponível nesta tarefa",
		"manifesto de capacidades da equipe",
		"input_schema",
		"responda somente json",
	} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("operational final synthesis leaked planner/tool context %q: %s", forbidden, prompt)
		}
	}
}

func TestOperationalResponsePromptMarksUnreadyEvidence(t *testing.T) {
	prompt := strings.ToLower(operationalResponsePromptV2(
		Bot{Name: "Ciatto", Nickname: "ciatto"},
		"Qual é o total?",
		"Descobrir o total",
		executionBrief{Objective: "Descobrir o total"},
		"apenas uma amostra foi retornada",
		false,
	))
	if !strings.Contains(prompt, "não confirmou cobertura completa") ||
		!strings.Contains(prompt, "não transforme aproximação") {
		t.Fatalf("unready evidence guard missing: %s", prompt)
	}
}

func TestConversationalIntentClassifierPrefersNaturalDialogue(t *testing.T) {
	for _, objective := range []string{
		"Qual sua opinião sobre essa arquitetura?",
		"Como funciona o cache distribuído?",
		"Me ajude a escolher entre essas duas opções",
		"Vale a pena usar Go aqui?",
		"Compare PostgreSQL e MySQL para esse caso",
		"Reescreva essa explicação de forma mais clara",
	} {
		if !isConversationalOnlyObjective(objective) {
			t.Fatalf("natural dialogue was sent to operational pipeline: %q", objective)
		}
	}
}

func TestConversationalIntentClassifierPreservesOperationalRequests(t *testing.T) {
	for _, objective := range []string{
		"Verifique os logs do Ciatto Bot",
		"Qual o status do serviço agora?",
		"Configure a integração",
		"Publique a correção",
		"Crie uma rotina para executar isso todo dia",
		"Corrija no código e faça o deploy",
	} {
		if isConversationalOnlyObjective(objective) {
			t.Fatalf("operational request was misclassified as conversation: %q", objective)
		}
	}
}
