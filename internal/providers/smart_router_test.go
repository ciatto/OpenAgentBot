package providers

import "testing"

func TestSelectOptimalRouteStrategies(t *testing.T) {
	catalog := DefaultRouterCatalog()

	lowCost, err := SelectOptimalRoute(RoutingPolicy{Strategy: "lowest_cost"}, catalog, "medium", 2000)
	if err != nil {
		t.Fatalf("lowest_cost failed: %v", err)
	}
	if lowCost.Selected.ProviderID != "mistral" {
		t.Fatalf("expected cheapest provider mistral, got %s/%s", lowCost.Selected.ProviderID, lowCost.Selected.ModelID)
	}

	highQual, err := SelectOptimalRoute(RoutingPolicy{Strategy: "highest_quality"}, catalog, "high", 2000)
	if err != nil {
		t.Fatalf("highest_quality failed: %v", err)
	}
	if highQual.Selected.QualityScore < 95 {
		t.Fatalf("expected top quality score >= 95, got %d", highQual.Selected.QualityScore)
	}

	fast, err := SelectOptimalRoute(RoutingPolicy{Strategy: "latency"}, catalog, "low", 1000)
	if err != nil {
		t.Fatalf("latency failed: %v", err)
	}
	if fast.Selected.LatencyMs > 500 {
		t.Fatalf("expected low latency <= 500ms, got %dms", fast.Selected.LatencyMs)
	}

	ent, err := SelectOptimalRoute(RoutingPolicy{
		Strategy:         "enterprise_strict",
		AllowedProviders: []string{"claude", "antigravity", "grok"},
		FallbackChain:    []string{"antigravity", "claude"},
	}, catalog, "high", 2000)
	if err != nil {
		t.Fatalf("enterprise_strict failed: %v", err)
	}
	if !ent.Selected.EnterpriseCompliant || ent.Selected.ProviderID == "grok" {
		t.Fatalf("expected enterprise compliant provider excluding grok, got %+v", ent.Selected)
	}
	if len(ent.Fallbacks) == 0 || ent.Fallbacks[0].ProviderID != "antigravity" {
		t.Fatalf("expected fallback_chain prioritized antigravity first, got %+v", ent.Fallbacks)
	}

	budgetTight, err := SelectOptimalRoute(RoutingPolicy{
		Strategy:          "highest_quality",
		MaxCostPerTurnUSD: 0.002,
	}, catalog, "medium", 2000)
	if err != nil {
		t.Fatalf("budget cap route failed: %v", err)
	}
	if budgetTight.EstimatedTurnUSD > 0.002 {
		t.Fatalf("expected turn cost <= $0.002, got $%.6f", budgetTight.EstimatedTurnUSD)
	}
}
