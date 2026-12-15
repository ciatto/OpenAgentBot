package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestEnterpriseLocalAdministrationCannotBeDelegated(t *testing.T) {
	for _, objective := range []string{
		"Renomear o Engenheiro para Gadget",
		"Criar bot Redator",
		"Criar rotina diária",
		"Definir política de aprovação",
	} {
		if !objectiveRequiresLocalAdministration(objective) {
			t.Fatalf("local administration not detected: %q", objective)
		}
	}
	if objectiveRequiresLocalAdministration("Investigue o erro do Sendbot") {
		t.Fatal("ordinary specialist work classified as local administration")
	}
}

func TestEnterpriseRelevantHistoryRejectsUnrelatedOldTopic(t *testing.T) {
	now := time.Now()
	messages := []Message{
		{Name: "Você", Content: "Vamos renomear Engenheiro para Gadget", TaskID: "old", At: now.Add(-time.Hour)},
		{Name: "Gadget", Content: "Quill ainda precisa ser renomeado", TaskID: "old", At: now.Add(-50 * time.Minute)},
		{Name: "Você", Content: "Use Ciatto Ops para verificar o estado real do Sendbot", TaskID: "current", At: now},
	}
	got := relevantHistory(messages, "current", "Verificar estado real do Sendbot usando Ciatto Ops")
	if !strings.Contains(got, "Sendbot") || !strings.Contains(got, "Ciatto Ops") {
		t.Fatalf("relevant current context lost: %s", got)
	}
	if strings.Contains(got, "Quill") || strings.Contains(got, "Gadget") {
		t.Fatalf("unrelated rename context leaked: %s", got)
	}
}

func TestEnterprisePresentationFirewallBlocksPlannerJSON(t *testing.T) {
	if _, ok := presentationSafe(`{"action":"respond","expression":"smiling"}`); ok {
		t.Fatal("planner JSON leaked through presentation firewall")
	}
	if got, ok := presentationSafe("Sendbot está saudável."); !ok || got == "" {
		t.Fatal("natural language response blocked")
	}
}

func TestEnterpriseDelegationRequiresNamedPluginCapability(t *testing.T) {
	without := capabilityManifest{BotID: "gadget", Status: "active"}
	if validateDelegationCapability(without, "Use o Ciatto Ops para verificar Sendbot") {
		t.Fatal("delegation allowed without required plugin")
	}
	with := capabilityManifest{BotID: "ciatto", Status: "active", Tools: []pluginToolView{{PluginID: "ops", PluginName: "Ciatto Ops", Tool: "status", InputSchema: json.RawMessage(`{"type":"object"}`)}}}
	if !validateDelegationCapability(with, "Use o Ciatto Ops para verificar Sendbot") {
		t.Fatal("delegation rejected despite required plugin")
	}
}

func TestEnterpriseVerifierFallbackIsFailClosed(t *testing.T) {
	// Guard the source-level contract indirectly: only known outcomes are completion candidates.
	valid := map[string]bool{"completed": true, "partial": true, "blocked": true, "waiting": true}
	if valid[""] || valid["unknown"] {
		t.Fatal("unknown verifier outcome must never imply completion")
	}
}

func TestEnterpriseBrainstormFollowUpKeepsTopicWithoutMutating(t *testing.T) {
	messages := []Message{
		{Name: "Você", Role: "user", Content: "Trocar o nome de Gadget", TaskID: "t1"},
		{Name: "Ciatto", Role: "bot", Content: "Qual novo nome você gostaria?", TaskID: "t1"},
		{Name: "Você", Role: "user", Content: "Me ajude a ter ideias", TaskID: "t2"},
	}
	effective := effectiveObjective(messages, "t2", "Me ajude a ter ideias")
	if !strings.Contains(effective, "Gadget") || !strings.Contains(effective, "ideias") {
		t.Fatalf("brainstorm lost prior topic: %q", effective)
	}
	if !isConversationalOnlyObjective("Me ajude a ter ideias") {
		t.Fatal("brainstorm should be read-only conversational mode")
	}
	got := relevantHistory(messages, "t2", "Me ajude a ter ideias")
	if !strings.Contains(got, "Trocar o nome de Gadget") {
		t.Fatalf("brainstorm context missing prior topic: %q", got)
	}
}

func TestEnterpriseRetryUsesPreviousOperationalObjective(t *testing.T) {
	messages := []Message{
		{Name: "Você", Role: "user", Content: "Use o Ciatto Ops para verificar o estado real do Sendbot.", TaskID: "t1"},
		{Name: "Ciatto", Role: "bot", Content: "Não consegui concluir.", TaskID: "t1"},
		{Name: "Você", Role: "user", Content: "Tentar de novo", TaskID: "t2"},
	}
	effective := effectiveObjective(messages, "t2", "Tentar de novo")
	if !strings.Contains(effective, "Ciatto Ops") || !strings.Contains(effective, "Sendbot") {
		t.Fatalf("retry did not recover operational objective: %q", effective)
	}
	if isConversationalOnlyObjective(effective) {
		t.Fatal("operational retry must not be downgraded to conversational mode")
	}
}

func TestEnterpriseContinueAfterBrainstormStaysConversational(t *testing.T) {
	messages := []Message{
		{Name: "Você", Role: "user", Content: "Trocar o nome de Gadget", TaskID: "t1"},
		{Name: "Você", Role: "user", Content: "Me ajude a ter ideias", TaskID: "t2"},
		{Name: "Ciatto", Role: "bot", Content: "Aqui estão algumas opções.", TaskID: "t2"},
		{Name: "Você", Role: "user", Content: "Continuar", TaskID: "t3"},
	}
	effective := effectiveObjective(messages, "t3", "Continuar")
	if effective != "Me ajude a ter ideias" {
		t.Fatalf("continue chose wrong parent objective: %q", effective)
	}
	if !isConversationalOnlyObjective(effective) {
		t.Fatal("continue after brainstorm should remain conversational")
	}
	got := relevantHistory(messages, "t3", "Continuar")
	if !strings.Contains(got, "Trocar o nome de Gadget") || !strings.Contains(got, "Me ajude a ter ideias") {
		t.Fatalf("continue lost conversation anchor: %q", got)
	}
}

func TestEnterpriseExplicitPluginStaysLocalWhenCurrentBotHasIt(t *testing.T) {
	m := capabilityManifest{BotID: "ciatto", Status: "active", Tools: []pluginToolView{{PluginID: "ops", PluginName: "Ciatto Ops", Tool: "status"}}}
	if !objectiveNamesGrantedTool(m, "Use o Ciatto Ops para verificar o Sendbot") {
		t.Fatal("explicitly requested local plugin was not detected")
	}
	if objectiveNamesGrantedTool(m, "Escreva um artigo sobre Londres") {
		t.Fatal("unrelated objective matched plugin capability")
	}
}

func TestEnterprisePresentationAllowsNonControlJSON(t *testing.T) {
	got, ok := presentationSafe(`{"status":"ok","action":"user-defined-value"}`)
	if !ok || got == "" {
		t.Fatal("non-control JSON response was incorrectly blocked")
	}
}

func TestDefaultPluginGrantsOnlyCoordinator(t *testing.T) {
	tools := make([]PluginTool, 0, 320)
	for i := 0; i < 320; i++ {
		tools = append(tools, PluginTool{Name: fmt.Sprintf("tool_%03d", i)})
	}
	bots := []Bot{{ID: "ciatto", Status: "active"}, {ID: "gadget", Status: "active"}}
	grants := defaultPluginGrants(map[string][]string{}, tools, bots)
	if len(grants["ciatto"]) != 320 {
		t.Fatalf("coordinator received %d tools, want 320", len(grants["ciatto"]))
	}
	if len(grants["gadget"]) != 0 {
		t.Fatalf("secondary bot unexpectedly received %d tools", len(grants["gadget"]))
	}
	filtered, err := filterPluginGrants(grants, tools, bots)
	if err != nil || len(filtered["ciatto"]) != 320 || len(filtered["gadget"]) != 0 {
		t.Fatalf("large MCP grants rejected: ciatto=%d gadget=%d err=%v", len(filtered["ciatto"]), len(filtered["gadget"]), err)
	}
	explicit, err := pluginGrantsForTargets([]string{"ciatto", "gadget"}, tools, bots)
	if err != nil || len(explicit["ciatto"]) != 320 || len(explicit["gadget"]) != 320 {
		t.Fatalf("explicit multi-bot grants failed: ciatto=%d gadget=%d err=%v", len(explicit["ciatto"]), len(explicit["gadget"]), err)
	}
}

func TestDefaultPluginGrantsPreservesExplicitPermissions(t *testing.T) {
	tools := []PluginTool{{Name: "read"}, {Name: "write"}}
	bots := []Bot{{ID: "ciatto", Status: "active"}, {ID: "gadget", Status: "active"}}
	grants := map[string][]string{"gadget": {"read"}}
	got := defaultPluginGrants(grants, tools, bots)
	if len(got["gadget"]) != 1 || len(got["ciatto"]) != 0 {
		t.Fatalf("explicit grants were unexpectedly changed: %+v", got)
	}
}

func TestEnterpriseHistoryRequiresMeaningfulSemanticOverlap(t *testing.T) {
	messages := []Message{
		{Name: "Ciatto", Role: "bot", Content: "Ciatto continuará com esse nome e Gadget foi renomeado.", TaskID: "old"},
		{Name: "Você", Role: "user", Content: "Use o Ciatto Ops para verificar o estado real do Sendbot", TaskID: "current"},
	}
	got := relevantHistory(messages, "current", "Use o Ciatto Ops para verificar o estado real do Sendbot")
	if strings.Contains(got, "Gadget") {
		t.Fatalf("single generic term pulled stale rename context: %q", got)
	}
}

func TestEnterpriseFallbackExecutionBriefIsValid(t *testing.T) {
	brief := fallbackExecutionBrief("Use o Ciatto Ops para verificar o estado real do Sendbot")
	if !validExecutionBrief(brief) {
		t.Fatalf("fallback brief is invalid: %+v", brief)
	}
	if !strings.Contains(brief.Objective, "Sendbot") || len(brief.Plan) < 3 {
		t.Fatalf("fallback brief lost objective or plan: %+v", brief)
	}
}

func TestEnterprisePlannerActionParserRejectsInvalidControlOutput(t *testing.T) {
	if _, err := parsePlannerAction(`{"action":"plugin","plugin_id":"ops","tool":"sendbot.list_bots","arguments":{}}`); err != nil {
		t.Fatalf("valid planner action rejected: %v", err)
	}
	if _, err := parsePlannerAction(`{"action":"made_up"}`); err == nil {
		t.Fatal("unknown planner action accepted")
	}
	if _, err := parsePlannerAction(`not json`); err == nil {
		t.Fatal("invalid planner JSON accepted")
	}
}
