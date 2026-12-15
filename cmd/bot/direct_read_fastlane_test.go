package main

import (
	"encoding/json"
	"testing"
)

func TestDirectReadFastLaneRoutesSimpleGlobalSendbotUsers(t *testing.T) {
	tools := []pluginToolView{{
		PluginID:    "ops",
		Tool:        "sendbot.api_request",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"method":{"type":"string"},"path":{"type":"string"},"query":{"type":"object"}}}`),
	}}
	recipe, ok := directReadRecipeForObjective("Preciso que me fale quais users o sendbot tem hoje", tools)
	if !ok {
		t.Fatal("simple global Sendbot user read should use the deterministic fast lane")
	}
	if recipe.Action.Action != "plugin" || recipe.Action.Tool != "sendbot.api_request" {
		t.Fatalf("unexpected direct action: %#v", recipe.Action)
	}
	var args struct {
		Method string            `json:"method"`
		Path   string            `json:"path"`
		Query  map[string]string `json:"query"`
	}
	if err := json.Unmarshal(recipe.Action.Arguments, &args); err != nil {
		t.Fatal(err)
	}
	if args.Method != "GET" || args.Path != "/v3/admin/users" || args.Query["page"] != "1" || args.Query["pageSize"] != "10" {
		t.Fatalf("unexpected direct arguments: %#v", args)
	}
	if recipe.AuthorityMarker == "" || len(recipe.Brief.AcceptanceCriteria) == 0 {
		t.Fatalf("recipe lacks deterministic evidence contract: %#v", recipe)
	}
}

func TestDirectReadFastLaneRejectsQualifiedOrCompleteRequests(t *testing.T) {
	tools := []pluginToolView{{PluginID: "ops", Tool: "sendbot.api_request"}}
	for _, prompt := range []string{
		"Quais usuários ativos o Sendbot tem hoje?",
		"Quantos assinantes pagos o Sendbot tem?",
		"Liste todos os usuários do Sendbot",
		"Exporte todos os usuários do Sendbot para CSV",
		"Quantos usuários por país o Sendbot tem?",
	} {
		if _, ok := directReadRecipeForObjective(prompt, tools); ok {
			t.Fatalf("fast lane must reject qualified/complete request %q", prompt)
		}
	}
}

func TestDirectReadFastLaneRequiresGrantedAuthoritativeTool(t *testing.T) {
	if _, ok := directReadRecipeForObjective(
		"Quantos users o Sendbot tem hoje?",
		[]pluginToolView{{PluginID: "ops", Tool: "sendbot_list_workspaces"}},
	); ok {
		t.Fatal("fast lane must not invent an ungranted authoritative tool")
	}
}

func TestDirectReadVerificationRequiresAuthoritativeEvidence(t *testing.T) {
	recipe := directReadRecipe{AuthorityMarker: "DIRECT_READ_AUTHORITY scope=test"}
	if _, ok := directReadVerification(recipe, false); ok {
		t.Fatal("unready evidence must not be deterministically marked completed")
	}
	got, ok := directReadVerification(recipe, true)
	if !ok || got.Outcome != "completed" {
		t.Fatalf("ready authoritative read not verified: %#v ok=%v", got, ok)
	}
}

func TestDirectReadEvidenceRequiresAuthoritativeShape(t *testing.T) {
	recipe := directReadRecipe{AuthorityMarker: "DIRECT_READ_AUTHORITY scope=sendbot.global_users"}
	good := pluginCallEvidence{Structured: json.RawMessage(`{"totalCount":586,"users":[{"id":"usr_1"}]}`)}
	if !directReadEvidenceReady(recipe, good) {
		t.Fatal("valid Sendbot admin users evidence was rejected")
	}
	zero := pluginCallEvidence{Structured: json.RawMessage(`{"totalCount":0,"users":[]}`)}
	if !directReadEvidenceReady(recipe, zero) {
		t.Fatal("valid empty user base was rejected")
	}
	for _, bad := range []pluginCallEvidence{
		{Structured: json.RawMessage(`{"users":[]}`)},
		{Structured: json.RawMessage(`{"totalCount":586}`)},
		{Structured: json.RawMessage(`{"totalCount":-1,"users":[]}`)},
		{Text: `not json`},
		{IsError: true, Structured: json.RawMessage(`{"totalCount":586,"users":[]}`)},
	} {
		if directReadEvidenceReady(recipe, bad) {
			t.Fatalf("invalid evidence was accepted: %#v", bad)
		}
	}
}

func TestGlobalSendbotUserIntentAvoidsSubstringAndBankAccountFalsePositives(t *testing.T) {
	for _, prompt := range []string{
		"Quais contatos o Sendbot tem hoje?",
		"Como está a contabilidade do Sendbot?",
		"Quais contas bancárias o Sendbot usa?",
		"Mostre o financeiro das contas do Sendbot",
	} {
		if isGlobalSendbotUserObjective(prompt) {
			t.Fatalf("non-user objective misclassified as global users: %q", prompt)
		}
	}
	for _, prompt := range []string{
		"Quais users o Sendbot tem hoje?",
		"Quantos usuários o Sendbot tem?",
		"Quantas contas existem no Sendbot?",
	} {
		if !isGlobalSendbotUserObjective(prompt) {
			t.Fatalf("real global-user objective not recognized: %q", prompt)
		}
	}
}
