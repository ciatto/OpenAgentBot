package main

import (
	"context"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

func TestRuntimeV3ProviderPlanDefaultsAndAccountScope(t *testing.T) {
	accounts := []providers.AccountConfig{
		{ProviderID: providers.ProviderCiattoAI, ID: "default"},
		{ProviderID: providers.ProviderCiattoAI, ID: "secondary"},
		{ProviderID: "fixture-other", ID: "default"},
	}
	plan := planRuntimeV3Provider(Bot{}, accounts)
	if plan.Primary.ProviderID != providers.ProviderCiattoAI || plan.Primary.AccountID != "default" || plan.Autonomy != providers.AutonomyAutonomous {
		t.Fatalf("default plan: %+v", plan.Primary)
	}
	if len(plan.Accounts) != 2 || len(plan.AllAccounts) != 3 || plan.AllAccounts["fixture-other\x00default"].ProviderID != "fixture-other" {
		t.Fatal("provider account isolation lost")
	}
	for _, acct := range plan.Accounts {
		if acct.ProviderID != providers.ProviderCiattoAI {
			t.Fatal("unrelated provider admitted into primary pool")
		}
	}
	configured := Bot{ProviderID: "fixture-other", ProviderAccountID: "default", ModelID: "fixture-model", ReasoningEffort: "high", AutonomyMode: "enterprise"}
	plan = planRuntimeV3Provider(configured, accounts)
	if plan.Primary.ProviderID != "fixture-other" || plan.Primary.AccountID != "default" || plan.Primary.ModelID != "fixture-model" || plan.Primary.Effort != "high" || plan.Autonomy != "enterprise" || len(plan.Accounts) != 1 {
		t.Fatal("explicit configuration not preserved")
	}
}
func TestRuntimeV3ProviderUnavailableFailsWithoutEvents(t *testing.T) {
	a := &application{}
	bot := Bot{ID: "fixture", RunnerID: "unavailable"}
	plan := planRuntimeV3Provider(bot, nil)
	called := false
	_, err := a.runRuntimeV3Provider(context.Background(), task{}, bot, "fixture-session", plan, providers.TurnRequest{}, func(providers.StreamEvent) { called = true })
	if err == nil || err.Error() != "provider runtime unavailable" || called {
		t.Fatalf("unexpected provider availability result: %v, event=%v", err, called)
	}
}
