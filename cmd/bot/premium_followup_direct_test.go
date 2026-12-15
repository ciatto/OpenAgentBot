package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDirectReadAnswerIsDeterministicAndPaginationHonest(t *testing.T) {
	evidence := pluginCallEvidence{Structured: json.RawMessage(
		"{\"totalCount\":587,\"users\":[{\"name\":\"Alice | **Admin** `root`\",\"email\":\"alice@example.test\"},{\"name\":\"\",\"email\":\"bob@example.test\"}]}",
	)}
	answer, ok := sendbotGlobalUsersDirectAnswer("Preciso que me fale quais users o sendbot tem hoje", evidence)
	if !ok {
		t.Fatal("valid authoritative evidence did not render deterministically")
	}
	for _, required := range []string{"587 contas cadastradas", "Alice ¦ ＊＊Admin＊＊ ´root´", "bob@example.test", "Amostra de 2 de 587", "não é a lista completa"} {
		if !strings.Contains(answer, required) {
			t.Fatalf("answer missing %q: %s", required, answer)
		}
	}
	if strings.Contains(answer, "Alice |") || strings.Contains(answer, "**Admin**") || strings.Contains(answer, "`root`") {
		t.Fatal("untrusted markdown markers were not neutralized")
	}
}

func TestDirectReadCountOnlyAvoidsUnrequestedTable(t *testing.T) {
	evidence := pluginCallEvidence{Structured: json.RawMessage(
		"{\"totalCount\":587,\"users\":[{\"name\":\"Alice\",\"email\":\"alice@example.test\"}]}",
	)}
	answer, ok := sendbotGlobalUsersDirectAnswer("Quantos users o Sendbot tem hoje?", evidence)
	if !ok {
		t.Fatal("valid count evidence rejected")
	}
	if !strings.Contains(answer, "587 contas cadastradas") {
		t.Fatalf("count missing: %s", answer)
	}
	if strings.Contains(answer, "| Nome |") || strings.Contains(answer, "alice@example.test") {
		t.Fatalf("count-only request received an unrequested sample: %s", answer)
	}
}

func TestDirectReadRejectsImpossibleFirstPageShape(t *testing.T) {
	evidence := pluginCallEvidence{Structured: json.RawMessage("{\"totalCount\":10,\"users\":[]}")}
	if sendbotGlobalUsersEvidenceReady(evidence) {
		t.Fatal("non-empty collection with empty first page must fall back to full planner")
	}
	if _, ok := sendbotGlobalUsersDirectAnswer("Quais users o Sendbot tem?", evidence); ok {
		t.Fatal("inconsistent evidence rendered a final answer")
	}
}

func TestStatusFollowUpResolvesPreviousOperationalObjective(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "Publique a correção em produção", TaskID: "previous"},
		{Role: "bot", Content: "Estou validando.", TaskID: "previous"},
	}
	effective := effectiveObjective(messages, "current", "E aí?")
	if !strings.Contains(effective, "Publique a correção em produção") || !strings.Contains(effective, "Follow-up de status") {
		t.Fatalf("status follow-up lost operational context: %q", effective)
	}
	if conversationalOnlyForResolvedObjective("E aí?", effective) {
		t.Fatalf("resolved operational status follow-up was downgraded to casual conversation: %q", effective)
	}
}

func TestStatusFollowUpWithoutContextRemainsConversational(t *testing.T) {
	effective := effectiveObjective(nil, "current", "E aí?")
	if effective != "E aí?" {
		t.Fatalf("context-free greeting changed unexpectedly: %q", effective)
	}
	if !conversationalOnlyForResolvedObjective("E aí?", effective) {
		t.Fatal("context-free 'E aí?' should remain conversational")
	}
}

func TestStatusFollowUpAfterBrainstormRemainsConversational(t *testing.T) {
	messages := []Message{{Role: "user", Content: "Algum nome legal para o Engenheiro?", TaskID: "previous"}}
	effective := effectiveObjective(messages, "current", "E aí?")
	if !conversationalOnlyForResolvedObjective("E aí?", effective) {
		t.Fatalf("brainstorm status follow-up became operational: %q", effective)
	}
}

func TestCorrectionFollowUpPreservesPriorObjective(t *testing.T) {
	messages := []Message{{Role: "user", Content: "Vamos mudar os nomes dos bots para nomes de mascotes", TaskID: "previous"}}
	input := "Não literalmente mascote, e sim com nomes de mascotes"
	effective := effectiveObjective(messages, "current", input)
	if !strings.Contains(effective, "Vamos mudar os nomes") || !strings.Contains(effective, "Correção do usuário") || !strings.Contains(effective, input) {
		t.Fatalf("correction lost prior objective: %q", effective)
	}
	if !isFollowUpObjective(input) {
		t.Fatal("correction should be treated as contextual follow-up")
	}
}

func TestNamingSuggestionIsBrainstormButRenameCommandIsNot(t *testing.T) {
	if !isBrainstormObjective("Algum nome legal para o Engenheiro?") {
		t.Fatal("naming suggestion should be brainstorming")
	}
	if !isConversationalOnlyObjective("Algum nome legal para o Engenheiro?") {
		t.Fatal("naming suggestion should not execute tools")
	}
	if isBrainstormObjective("Mude o nome do Engenheiro para Bolt") {
		t.Fatal("explicit rename command must not be downgraded to brainstorming")
	}
}

func TestCorrectionWithoutPriorContextStaysConversational(t *testing.T) {
	input := "Não, era outra coisa"
	effective := effectiveObjective(nil, "current", input)
	if effective != input {
		t.Fatalf("context-free correction changed unexpectedly: %q", effective)
	}
	if !conversationalOnlyForResolvedObjective(input, effective) {
		t.Fatal("context-free correction should ask/answer conversationally, not execute")
	}
}

func TestCorrectionChainAnchorsOriginalSubstantiveObjective(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "Vamos mudar os nomes dos bots para nomes de mascotes", TaskID: "t1"},
		{Role: "bot", Content: "Sugeri nomes.", TaskID: "t1"},
		{Role: "user", Content: "Não literalmente mascote, e sim com nomes de mascotes", TaskID: "t2"},
		{Role: "bot", Content: "Entendi.", TaskID: "t2"},
	}
	input := "Não, Ciatto continua sendo Ciatto; mude só os outros"
	effective := effectiveObjective(messages, "current", input)
	if !strings.Contains(effective, "Vamos mudar os nomes") || !strings.Contains(effective, input) {
		t.Fatalf("correction chain did not recover original objective: %q", effective)
	}
	anchor := followUpAnchor(messages, "current", input)
	if anchor != 0 {
		t.Fatalf("correction chain anchored at %d, want original substantive message 0", anchor)
	}
}

func TestFactualCurrentNameQuestionIsNotBrainstorm(t *testing.T) {
	if isBrainstormObjective("Qual nome do bot atual?") {
		t.Fatal("factual current-name question must not be treated as suggestion brainstorming")
	}
	if !isBrainstormObjective("Qual nome você sugere para o Engenheiro?") {
		t.Fatal("explicit naming suggestion should be brainstorming")
	}
}

func TestDirectReadDeterministicAnswerPassesPresentationFirewall(t *testing.T) {
	evidence := pluginCallEvidence{Structured: json.RawMessage(
		"{\"totalCount\":2,\"users\":[{\"name\":\"Alice\",\"email\":\"alice@example.test\"},{\"name\":\"Bob\",\"email\":\"bob@example.test\"}]}",
	)}
	answer, ok := sendbotGlobalUsersDirectAnswer("Quais users o Sendbot tem hoje?", evidence)
	if !ok {
		t.Fatal("direct answer failed")
	}
	safe, ok := presentationSafe(answer)
	if !ok || safe != answer {
		t.Fatalf("deterministic answer did not pass presentation firewall: ok=%v safe=%q", ok, safe)
	}
}

func TestProvenanceFollowUpPreservesPreviousTurn(t *testing.T) {
	messages := []Message{
		{Role: "user", Name: "Elton", Content: "Quantos users o SendBot tem agora?", TaskID: "previous"},
		{Role: "bot", Name: "Ciatto", Content: "Agora, o Sendbot retorna 590 contas cadastradas.", TaskID: "previous"},
		{Role: "user", Name: "Elton", Content: "Como você sabe disso?", TaskID: "current"},
	}
	input := "Como você sabe disso?"
	if !isProvenanceFollowUpObjective(input) || !isFollowUpObjective(input) {
		t.Fatal("provenance question must be classified as contextual follow-up")
	}
	effective := effectiveObjective(messages, "current", input)
	if !strings.Contains(effective, "Quantos users o SendBot tem agora?") || !strings.Contains(effective, "Pergunta de origem/evidência") {
		t.Fatalf("provenance follow-up lost previous objective: %q", effective)
	}
	if !conversationalOnlyForResolvedObjective(input, effective) {
		t.Fatal("provenance follow-up must explain prior evidence without repeating operational actions")
	}
	history := relevantHistory(messages, "current", input)
	for _, required := range []string{"Quantos users o SendBot tem agora?", "590 contas cadastradas", "Como você sabe disso?"} {
		if !strings.Contains(history, required) {
			t.Fatalf("provenance history missing %q: %q", required, history)
		}
	}
	if got := priorAnswerTaskID(messages, "current"); got != "previous" {
		t.Fatalf("prior answer task=%q, want previous", got)
	}
}

func TestProvenanceClassifierAvoidsGenericHowToQuestion(t *testing.T) {
	if isProvenanceFollowUpObjective("Como você sabe configurar um servidor Linux?") {
		t.Fatal("generic how-to question must not be treated as provenance follow-up")
	}
}
