package main

import (
	"regexp"
	"strings"
)

var (
	goalSlashDirective  = regexp.MustCompile(`(?i)/goal\b`)
	goalDashDirective   = regexp.MustCompile(`(?i)\bg\s*-\s*o\s*-\s*a\s*-\s*l\b`)
	goalUpperDirective  = regexp.MustCompile(`\bGOAL\b`)
	goalPhraseDirective = regexp.MustCompile(`(?i)\b(?:modo|executar|execute|executando|rodar|rode)\s+(?:o\s+)?goal\b`)
)

func hasGoalDirective(input string) bool {
	if strings.TrimSpace(input) == "" {
		return false
	}
	return goalSlashDirective.MatchString(input) ||
		goalDashDirective.MatchString(input) ||
		goalUpperDirective.MatchString(input) ||
		goalPhraseDirective.MatchString(input)
}

func stripGoalDirective(input string) string {
	out := goalSlashDirective.ReplaceAllString(input, " ")
	out = goalDashDirective.ReplaceAllString(out, " ")
	out = goalUpperDirective.ReplaceAllString(out, " ")
	out = goalPhraseDirective.ReplaceAllString(out, " ")
	out = strings.Join(strings.Fields(out), " ")
	return strings.Trim(out, " ,;:.!?-")
}

func isGoalContinuationObjective(input string) bool {
	if !hasGoalDirective(input) {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(stripGoalDirective(input)))
	if q == "" {
		return true
	}
	for _, prefix := range []string{
		"continuar", "continue", "continuando", "prosseguir", "prossiga",
		"avançar", "avancar", "avance", "seguir", "segue", "agora continuar", "agora continue",
	} {
		if strings.HasPrefix(q, prefix) {
			return true
		}
	}
	return false
}

func standardExecutionBudget() executionBudget {
	return executionBudget{MaxSteps: 8, MaxDelegations: 3, MaxToolFailures: 2}
}

func goalExecutionBudget() executionBudget {
	return executionBudget{MaxSteps: 20, MaxDelegations: 8, MaxToolFailures: 4}
}

func budgetForEnqueue(input string, inherited *executionBudget) executionBudget {
	if inherited != nil {
		return normalizeExecutionBudget(*inherited)
	}
	if hasGoalDirective(input) {
		return goalExecutionBudget()
	}
	return standardExecutionBudget()
}

func isGoalExecutionBudget(b executionBudget) bool {
	b = normalizeExecutionBudget(b)
	return b.MaxSteps >= 20 && b.MaxDelegations >= 6
}

func withGoalExecutionBrief(brief executionBrief) executionBrief {
	appendUnique := func(values []string, value string, limit int) []string {
		for _, existing := range values {
			if existing == value {
				return values
			}
		}
		if len(values) >= limit {
			return values
		}
		return append(values, value)
	}
	brief.Requirements = appendUnique(brief.Requirements,
		"Continuar executando enquanto houver próximo passo seguro, útil e necessário para satisfazer o objetivo", 12)
	brief.AcceptanceCriteria = appendUnique(brief.AcceptanceCriteria,
		"Não encerrar em sucesso intermediário: concluir os critérios do objetivo ou registrar um bloqueio real e verificável", 12)
	brief.EvidenceRequired = appendUnique(brief.EvidenceRequired,
		"Evidência verificável para toda ação externa e para a conclusão final", 12)
	return brief
}

func goalExecutionGuidance() string {
	return "MODO GOAL ATIVO: trabalhe até o objetivo verificável, não apenas até o primeiro resultado intermediário. " +
		"Enquanto houver passos seguros e úteis dentro do orçamento, continue inspecionando, executando, validando e corrigindo. " +
		"Após uma falha, use a evidência para escolher uma alternativa diferente quando existir; não repita cegamente a mesma ação. " +
		"Delegue trabalho especializado quando isso acelerar ou melhorar a entrega, respeitando capabilities, limites, políticas e aprovações. " +
		"Não contorne controles de segurança, não invente sucesso e não transforme ausência de evidência em conclusão."
}
