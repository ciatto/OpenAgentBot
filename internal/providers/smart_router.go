package providers

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

type RoutingPolicy struct {
	Strategy          string   `json:"strategy"` // balanced | lowest_cost | highest_quality | latency | enterprise_strict
	MaxCostPerTurnUSD float64  `json:"max_cost_per_turn_usd"`
	AllowedProviders  []string `json:"allowed_providers"`
	FallbackChain     []string `json:"fallback_chain"`
}

type RouteCandidate struct {
	ProviderID          string  `json:"provider_id"`
	AccountID           string  `json:"account_id,omitempty"`
	ModelID             string  `json:"model_id"`
	CostPer1KInUSD      float64 `json:"cost_per_1k_in_usd"`
	CostPer1KOutUSD     float64 `json:"cost_per_1k_out_usd"`
	QualityScore        int     `json:"quality_score"` // 1..100
	LatencyMs           int     `json:"latency_ms"`
	EnterpriseCompliant bool    `json:"enterprise_compliant"`
}

type RouteDecision struct {
	Selected         RouteCandidate   `json:"selected"`
	EstimatedTurnUSD float64          `json:"estimated_turn_usd"`
	Fallbacks        []RouteCandidate `json:"fallbacks"`
	Strategy         string           `json:"strategy"`
	Reason           string           `json:"reason"`
	BudgetExceeded   bool             `json:"budget_exceeded,omitempty"`
}

func DefaultRouterCatalog() []RouteCandidate {
	return []RouteCandidate{
		{ProviderID: "antigravity", ModelID: "gemini-3.8-flash", CostPer1KInUSD: 0.00015, CostPer1KOutUSD: 0.00060, QualityScore: 86, LatencyMs: 420, EnterpriseCompliant: true},
		{ProviderID: "antigravity", ModelID: "gemini-3.8-pro", CostPer1KInUSD: 0.00125, CostPer1KOutUSD: 0.00500, QualityScore: 95, LatencyMs: 980, EnterpriseCompliant: true},
		{ProviderID: "codex", ModelID: "gpt-5.3-codex", CostPer1KInUSD: 0.00200, CostPer1KOutUSD: 0.00800, QualityScore: 96, LatencyMs: 1150, EnterpriseCompliant: true},
		{ProviderID: "claude", ModelID: "claude-sonnet-4-6", CostPer1KInUSD: 0.00300, CostPer1KOutUSD: 0.01500, QualityScore: 97, LatencyMs: 1200, EnterpriseCompliant: true},
		{ProviderID: "claude", ModelID: "claude-haiku-4-5", CostPer1KInUSD: 0.00080, CostPer1KOutUSD: 0.00400, QualityScore: 87, LatencyMs: 520, EnterpriseCompliant: true},
		{ProviderID: "openai", ModelID: "gpt-4.1-mini", CostPer1KInUSD: 0.00040, CostPer1KOutUSD: 0.00160, QualityScore: 85, LatencyMs: 490, EnterpriseCompliant: true},
		{ProviderID: "grok", ModelID: "grok-3", CostPer1KInUSD: 0.00200, CostPer1KOutUSD: 0.01000, QualityScore: 90, LatencyMs: 840, EnterpriseCompliant: false},
		{ProviderID: "mistral", ModelID: "devstral-small", CostPer1KInUSD: 0.00010, CostPer1KOutUSD: 0.00030, QualityScore: 80, LatencyMs: 390, EnterpriseCompliant: false},
		{ProviderID: "copilot", ModelID: "copilot-agent", CostPer1KInUSD: 0.00090, CostPer1KOutUSD: 0.00300, QualityScore: 88, LatencyMs: 760, EnterpriseCompliant: true},
	}
}

func estimateTurnCostUSD(c RouteCandidate, totalTokens int) float64 {
	if totalTokens <= 0 {
		totalTokens = 1500
	}
	inTok := float64(totalTokens) * 0.65
	outTok := float64(totalTokens) * 0.35
	raw := (inTok/1000.0)*c.CostPer1KInUSD + (outTok/1000.0)*c.CostPer1KOutUSD
	return math.Round(raw*1_000_000) / 1_000_000
}

func SelectOptimalRoute(policy RoutingPolicy, candidates []RouteCandidate, complexity string, estimatedTokens int) (RouteDecision, error) {
	if len(candidates) == 0 {
		candidates = DefaultRouterCatalog()
	}
	strategy := strings.ToLower(strings.TrimSpace(policy.Strategy))
	switch strategy {
	case "balanced", "lowest_cost", "highest_quality", "latency", "enterprise_strict":
	default:
		strategy = "balanced"
	}

	allowMap := map[string]bool{}
	for _, p := range policy.AllowedProviders {
		if clean := strings.ToLower(strings.TrimSpace(p)); clean != "" {
			allowMap[clean] = true
		}
	}

	filtered := make([]RouteCandidate, 0, len(candidates))
	for _, c := range candidates {
		if len(allowMap) > 0 && !allowMap[strings.ToLower(strings.TrimSpace(c.ProviderID))] {
			continue
		}
		if strategy == "enterprise_strict" && !c.EnterpriseCompliant {
			continue
		}
		filtered = append(filtered, c)
	}
	if len(filtered) == 0 {
		return RouteDecision{}, errors.New("nenhum modelo compatível com os critérios de roteamento/compliance")
	}

	budgetExceeded := false
	if policy.MaxCostPerTurnUSD > 0 {
		underBudget := make([]RouteCandidate, 0, len(filtered))
		for _, c := range filtered {
			if estimateTurnCostUSD(c, estimatedTokens) <= policy.MaxCostPerTurnUSD {
				underBudget = append(underBudget, c)
			}
		}
		if len(underBudget) > 0 {
			filtered = underBudget
		} else {
			budgetExceeded = true
		}
	}

	fallbackRank := map[string]int{}
	for idx, pid := range policy.FallbackChain {
		fallbackRank[strings.ToLower(strings.TrimSpace(pid))] = idx + 1
	}

	complexityBoost := 1.0
	if strings.EqualFold(strings.TrimSpace(complexity), "high") {
		complexityBoost = 1.35
	}

	scoreOf := func(c RouteCandidate) float64 {
		cost := estimateTurnCostUSD(c, estimatedTokens)
		switch strategy {
		case "lowest_cost":
			return -cost*10000.0 + float64(c.QualityScore)*0.05
		case "highest_quality":
			return float64(c.QualityScore)*10.0 - float64(c.LatencyMs)*0.005 - cost*50.0
		case "latency":
			return -float64(c.LatencyMs) + float64(c.QualityScore)*0.2
		case "enterprise_strict":
			comp := 0.0
			if c.EnterpriseCompliant {
				comp = 100.0
			}
			return comp + float64(c.QualityScore)*complexityBoost - cost*100.0
		default: // balanced
			return float64(c.QualityScore)*complexityBoost - float64(c.LatencyMs)/120.0 - cost*1200.0
		}
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		if budgetExceeded && policy.MaxCostPerTurnUSD > 0 {
			ci := estimateTurnCostUSD(filtered[i], estimatedTokens)
			cj := estimateTurnCostUSD(filtered[j], estimatedTokens)
			if ci != cj {
				return ci < cj
			}
		}
		si, sj := scoreOf(filtered[i]), scoreOf(filtered[j])
		if si != sj {
			return si > sj
		}
		return filtered[i].ModelID < filtered[j].ModelID
	})

	selected := filtered[0]
	rest := append([]RouteCandidate{}, filtered[1:]...)
	if len(fallbackRank) > 0 {
		sort.SliceStable(rest, func(i, j int) bool {
			ri := fallbackRank[strings.ToLower(rest[i].ProviderID)]
			rj := fallbackRank[strings.ToLower(rest[j].ProviderID)]
			if ri > 0 && rj > 0 && ri != rj {
				return ri < rj
			}
			if (ri > 0) != (rj > 0) {
				return ri > 0
			}
			return scoreOf(rest[i]) > scoreOf(rest[j])
		})
	}
	if len(rest) > 4 {
		rest = rest[:4]
	}

	estCost := estimateTurnCostUSD(selected, estimatedTokens)
	reason := fmt.Sprintf("Estratégia %s selecionou %s/%s (qualidade=%d, latência=%dms, custo_estimado=$%.6f).",
		strategy, selected.ProviderID, selected.ModelID, selected.QualityScore, selected.LatencyMs, estCost)
	if budgetExceeded {
		reason += fmt.Sprintf(" Aviso: nenhum candidato coube no teto de $%.4f; escolhido o mais econômico disponível.", policy.MaxCostPerTurnUSD)
	}

	return RouteDecision{
		Selected:         selected,
		EstimatedTurnUSD: estCost,
		Fallbacks:        rest,
		Strategy:         strategy,
		Reason:           reason,
		BudgetExceeded:   budgetExceeded,
	}, nil
}
