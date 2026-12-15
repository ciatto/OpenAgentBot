package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestGoldenSendbotGlobalUsersRejectsWorkspaceEvidence(t *testing.T) {
	objective := "Preciso que me fale quais users o sendbot tem hoje"
	receipts := `PLUGIN_RESULT plugin="Ciatto Ops" tool="sendbot_list_workspaces" is_error=false
STRUCTURED: {"workspaces":[{"id":"ws_1"}]}
PLUGIN_RESULT plugin="Ciatto Ops" tool="sendbot.api_request" is_error=false
TEXT: GET /v3/workspaces/ws_1/members returned 1 member`
	got := deterministicScopeMismatch(objective, receipts)
	if got == "" {
		t.Fatal("workspace/member evidence was accepted as proof of global Sendbot users")
	}
	if !strings.Contains(strings.ToLower(got), "global") {
		t.Fatalf("scope mismatch does not explain the global scope problem: %q", got)
	}
}

func TestGoldenSendbotGlobalUsersAcceptsAuthoritativeAdminEvidence(t *testing.T) {
	objective := "Preciso que me fale quais users o sendbot tem hoje"
	receipts := `PLUGIN_RESULT plugin="Ciatto Ops" tool="sendbot.api_request" is_error=false
TEXT: GET /v3/admin/users
STRUCTURED: {"totalCount":586,"users":[{"id":"usr_1"}]}`
	if got := deterministicScopeMismatch(objective, receipts); got != "" {
		t.Fatalf("authoritative global user evidence was rejected: %s", got)
	}
}

func TestGoldenSendbotWorkspaceMembersKeepsWorkspaceScope(t *testing.T) {
	objective := "Quais usuários são membros deste workspace do Sendbot?"
	receipts := `PLUGIN_RESULT plugin="Ciatto Ops" tool="sendbot.api_request" is_error=false
TEXT: GET /v3/workspaces/ws_1/members returned 3 members`
	if got := deterministicScopeMismatch(objective, receipts); got != "" {
		t.Fatalf("workspace-scoped question was incorrectly forced global: %s", got)
	}
}

func TestAnswerReadinessPromptDemandsExactScope(t *testing.T) {
	prompt := answerReadinessPrompt(
		"Quantos usuários o Sendbot tem hoje?",
		executionBrief{Objective: "Contar usuários", AcceptanceCriteria: []string{"Total global atual"}, Plan: []string{"Consultar fonte"}},
		"workspace members = 1",
		"sendbot.api_request",
	)
	for _, required := range []string{
		"escopo",
		"subconjunto",
		"fonte autoritativa",
		"paginada",
		"totalcount",
		"exatamente",
		"ready",
	} {
		if !strings.Contains(strings.ToLower(prompt), strings.ToLower(required)) {
			t.Fatalf("readiness prompt is missing %q", required)
		}
	}
}

func TestParseAnswerReadiness(t *testing.T) {
	ready, err := parseAnswerReadiness(`{"ready":true,"reason":"Fonte global confirma o total.","missing":"","next_step":""}`)
	if err != nil || !ready.Ready {
		t.Fatalf("valid ready response rejected: %#v err=%v", ready, err)
	}
	notReady, err := parseAnswerReadiness(`{"ready":false,"reason":"Escopo errado.","missing":"Total global","next_step":"Consultar admin users"}`)
	if err != nil || notReady.Ready {
		t.Fatalf("valid not-ready response rejected: %#v err=%v", notReady, err)
	}
	if _, err := parseAnswerReadiness(`{"ready":false,"reason":""}`); err == nil {
		t.Fatal("invalid readiness response accepted")
	}
}

func TestSendbotGlobalUsersBoostsUniversalReadTool(t *testing.T) {
	tools := make([]pluginToolView, 0, 70)
	for i := 0; i < 65; i++ {
		tools = append(tools, pluginToolView{
			PluginID: "ops", PluginName: "Ciatto Ops",
			Tool:        "unrelated_" + string(rune('a'+(i%26))) + "_" + strings.Repeat("x", i%5),
			Description: "unrelated infrastructure helper",
			ReadOnly:    true,
		})
	}
	tools = append(tools,
		pluginToolView{PluginID: "ops", PluginName: "Ciatto Ops", Tool: "sendbot_list_workspaces", Description: "List workspaces accessible to the connected account.", ReadOnly: true},
		pluginToolView{PluginID: "ops", PluginName: "Ciatto Ops", Tool: "sendbot.api_request", Description: "Universal Sendbot API v3 access.", ReadOnly: false, InputSchema: json.RawMessage(`{"type":"object"}`)},
	)
	selected := selectRelevantToolViews(tools, "Preciso que me fale quais users o Sendbot tem hoje", 12)
	found := false
	for _, tool := range selected {
		if tool.Tool == "sendbot.api_request" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("universal Sendbot API tool was dropped from a global-user objective")
	}
}

func TestSendbotCatalogExplainsGlobalVersusWorkspaceScope(t *testing.T) {
	catalog := pluginToolCatalogPrompt([]pluginToolView{
		{PluginID: "ops", PluginName: "Ciatto Ops", Tool: "sendbot.api_request", Description: "Universal Sendbot API v3 access."},
	})
	for _, required := range []string{"/v3/admin/users", "workspace", "global", "fonte"} {
		if !strings.Contains(strings.ToLower(catalog), strings.ToLower(required)) {
			t.Fatalf("Sendbot scope guidance is missing %q: %s", required, catalog)
		}
	}
}

func TestGlobalSendbotScopeMismatchStopsHonestlyWhenAuthoritativeToolIsAbsent(t *testing.T) {
	decision, err := (&application{}).answerReadinessV2(
		context.Background(),
		task{ID: "task-no-global-tool"},
		"",
		executionBrief{Objective: "Listar usuários", AcceptanceCriteria: []string{"Escopo global"}, Plan: []string{"Consultar fonte"}},
		"Quais users o Sendbot tem hoje?",
		"PLUGIN_RESULT tool=sendbot_list_workspaces workspace members=1",
		"sendbot_list_workspaces",
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !decision.Ready {
		t.Fatalf("missing authoritative permission should be ready for an honest blocked response, got %#v", decision)
	}
	if !strings.Contains(strings.ToLower(decision.Reason), "não está concedida") {
		t.Fatalf("blocked explanation is not explicit: %#v", decision)
	}
}
