package main

import "strings"

func isResearchObjective(objective string) bool {
	q := strings.ToLower(strings.TrimSpace(objective))
	if q == "" {
		return false
	}
	for _, signal := range []string{
		"pesquise", "pesquisar", "investigue", "investigar", "procure", "busque", "encontre",
		"faça um levantamento", "faca um levantamento", "pesquisa profunda", "deep research",
		"compare fontes", "compare opções", "compare opcoes", "concorrentes", "mercado",
		"mais recente", "mais recentes", "últimas notícias", "ultimas noticias", "atualizado",
		"evidências", "evidencias", "fontes", "referências", "referencias",
	} {
		if strings.Contains(q, signal) {
			return true
		}
	}
	return false
}

func researchQualityGuidance(objective string) string {
	if !isResearchObjective(objective) {
		return ""
	}
	return "\nMODO PESQUISA PROFUNDA: não responda a partir de um único snippet, uma única busca ou uma única fonte quando houver meios de aprofundar. " +
		"Comece por fonte primária/autoritativa quando existir; amplie com pelo menos uma fonte independente para claims relevantes; faça consultas de follow-up quando a primeira busca for ampla ou ambígua; " +
		"verifique entidade, data, escopo e contradições; diferencie fato observado de inferência; e só encerre quando o contrato de evidência estiver satisfeito ou houver bloqueio real. " +
		"Para pedidos atuais/mais recentes, priorize evidência datada e compatível com a janela temporal pedida."
}

func researchFallbackBrief(objective string) executionBrief {
	return executionBrief{
		Objective: strings.TrimSpace(objective),
		Requirements: []string{
			"Usar somente capacidades e ferramentas realmente disponíveis ao executor",
			"Pesquisar de forma iterativa, começando por fonte primária ou autoritativa quando existir",
			"Cruzar claims relevantes com fonte independente quando possível",
			"Validar atualidade, entidade, escopo e contradições antes da síntese",
		},
		AcceptanceCriteria: []string{
			"Responder ao objetivo com profundidade suficiente e evidência rastreável",
			"Não tratar snippet, amostra ou uma única fonte como pesquisa completa quando houver meios de aprofundar",
			"Separar fatos observados, incertezas e inferências",
		},
		Plan: []string{
			"Definir exatamente o que precisa ser comprovado",
			"Consultar a fonte mais autoritativa disponível",
			"Fazer buscas/leituras complementares para ampliar ou confirmar",
			"Resolver contradições, lacunas e atualidade",
			"Validar cobertura do pedido",
			"Sintetizar com conclusão clara e limitações reais",
		},
		EvidenceRequired: []string{
			"Evidência atual e diretamente relacionada ao escopo pedido",
			"Mais de uma evidência/fonte relevante quando a natureza da pesquisa exigir triangulação",
		},
	}
}
