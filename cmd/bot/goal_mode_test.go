package main

import "testing"

func TestGoalDirectiveParsing(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"/goal Corrija e valide tudo", "Corrija e valide tudo"},
		{"Continuar agora G-O-A-L.", "Continuar agora"},
		{"GOAL executar a certificação", "executar a certificação"},
		{"Executar o goal e seguir", "e seguir"},
	}
	for _, tt := range cases {
		if !hasGoalDirective(tt.input) {
			t.Fatalf("goal directive not detected: %q", tt.input)
		}
		if got := stripGoalDirective(tt.input); got != tt.want {
			t.Fatalf("stripGoalDirective(%q)=%q want=%q", tt.input, got, tt.want)
		}
	}
	if hasGoalDirective("Qual é o goal do projeto?") {
		t.Fatal("ordinary lowercase noun must not activate GOAL mode")
	}
}

func TestGoalContinuationAndBudget(t *testing.T) {
	if !isGoalContinuationObjective("Continuar agora pra avançar. G-O-A-L.") {
		t.Fatal("GOAL continuation not recognized")
	}
	if isGoalContinuationObjective("GOAL implemente uma feature nova") {
		t.Fatal("substantive GOAL objective misclassified as continuation")
	}
	budget := budgetForEnqueue("/goal concluir tudo", nil)
	if budget.MaxSteps != 20 || budget.MaxDelegations != 8 || budget.MaxToolFailures != 4 {
		t.Fatalf("unexpected GOAL budget: %#v", budget)
	}
	if !isGoalExecutionBudget(budget) {
		t.Fatal("GOAL budget not recognized")
	}
	standard := budgetForEnqueue("explique isto", nil)
	if standard != (executionBudget{MaxSteps: 8, MaxDelegations: 3, MaxToolFailures: 2}) {
		t.Fatalf("unexpected standard budget: %#v", standard)
	}
}

func TestGoalExecutionBriefHardensCompletion(t *testing.T) {
	brief := fallbackExecutionBrief("Concluir tarefa")
	got := withGoalExecutionBrief(brief)
	if len(got.AcceptanceCriteria) <= len(brief.AcceptanceCriteria) {
		t.Fatal("GOAL acceptance criterion was not added")
	}
	if len(got.Requirements) <= len(brief.Requirements) {
		t.Fatal("GOAL requirement was not added")
	}
	if !validExecutionBrief(got) {
		t.Fatalf("GOAL brief became invalid: %#v", got)
	}
}
