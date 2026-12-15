package main

import (
	"encoding/json"
	"strings"
)

func isControlActionName(name string) bool {
	if coordinatorAdminAction(name) {
		return true
	}
	switch name {
	case "respond", "create_bot", "update_bot", "create_group", "update_group", "remember", "remember_item", "learn_skill", "create_schedule", "update_schedule", "schedule_control", "set_policy", "delegate", "plugin", "inspect_task", "inspect_workspace", "set_plugin_permissions", "refresh_plugin", "connect_plugin", "import_skill", "inspect_models":
		return true
	}
	return false
}

func presentationSafe(raw string) (string, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", false
	}
	var act action
	if json.Unmarshal([]byte(trimModelJSONV2(text)), &act) == nil && isControlActionName(act.Action) {
		return "", false
	}
	return raw, true
}

func premiumResponseGuidance() string {
	return " Qualidade de apresentação: comece pela resposta que resolve o pedido, sem preâmbulo genérico. " +
		"Escreva como um assistente premium: natural, preciso, contextual e confiante na medida da evidência; não soe como log, ticket, relatório de sistema ou manual corporativo. " +
		"Adapte profundidade e estrutura ao pedido: perguntas simples merecem respostas simples; problemas complexos merecem análise, síntese, trade-offs e recomendação clara. " +
		"Não transforme toda resposta em checklist, status de execução ou lista de tópicos. Não repita o pedido do usuário nem faça perguntas desnecessárias quando já houver contexto suficiente. " +
		"Se precisar explicar escopo ou limitação, faça depois da resposta principal e de forma curta. " +
		"Não narre planner, receipts, ferramentas, cadeia interna, modelo, provider ou raciocínio. " +
		"Não use negrito em excesso. Use listas quando melhorarem leitura; use tabela somente para comparação tabular real, nunca para uma única linha que cabe melhor em frase ou lista. " +
		"Em dados paginados, não chame uma página/amostra de lista completa ou total. " +
		"Se a evidência não cobrir o pedido inteiro, diga exatamente o que foi comprovado e o que ainda não foi, sem preencher lacunas por inferência."
}

func conversationalResponsePromptV2(bot Bot, originalInput, effectiveObjective, history string) string {
	role := strings.TrimSpace(bot.Role)
	if role == "" {
		role = "assistente de IA do workspace"
	}
	personality, _ := json.Marshal(bot.Personality)
	instructions := truncateUTF8Suffix(strings.TrimSpace(bot.Instructions), 6000)
	memory := truncateUTF8Suffix(strings.TrimSpace(bot.Memory), 4000)
	history = truncateUTF8Suffix(strings.TrimSpace(history), 16000)

	return "Você é " + bot.Name + " (@" + bot.Nickname + "), " + role + ". Não se apresente como humano.\n" +
		"MODO CONVERSA PREMIUM. Esta resposta é uma conversa com o usuário, não uma execução de control-plane.\n" +
		"Personalidade configurada: " + string(personality) + "\n" +
		"Instruções relevantes do bot: " + instructions + "\n" +
		"Memória privada relevante disponível ao bot: " + memory + "\n" +
		"Histórico autorizado da conversa:\n" + history + "\n\n" +
		"Mensagem recebida: " + originalInput + "\n" +
		"Objetivo efetivo: " + effectiveObjective + "\n\n" +
		"Responda ao que o usuário realmente quer agora. Use o histórico para continuidade, não para repetir informações. " +
		"Se ele corrigiu algo, incorpore a correção. Se pediu opinião, dê uma conclusão útil com os trade-offs relevantes. " +
		"Se pediu brainstorming, gere opções distintas e explique rapidamente por que cada uma pode funcionar. " +
		"Não invente ações executadas, não mencione ferramentas internas e não use linguagem de workflow quando uma conversa natural resolve. " +
		premiumResponseGuidance()
}

func operationalResponsePromptV2(bot Bot, originalInput, effectiveObjective string, brief executionBrief, receipts string, answerReady bool) string {
	role := strings.TrimSpace(bot.Role)
	if role == "" {
		role = "assistente de IA do workspace"
	}
	briefJSON, _ := json.Marshal(brief)
	receipts = boundedReadinessText(receipts, 28000)

	prompt := "Você é " + bot.Name + " (@" + bot.Nickname + "), " + role + ". Não se apresente como humano.\n" +
		"MODO SÍNTESE PREMIUM. A execução e as ferramentas já aconteceram; sua única função agora é entregar ao usuário uma resposta excelente sobre o resultado.\n" + knownReadRecoveryGuidance() +
		"Pedido recebido: " + originalInput + "\n" +
		"Objetivo efetivo: " + effectiveObjective + "\n" +
		"Identidade de execução: bot_id=" + bot.ID + "; self refere-se a este bot.\n" +
		"Contrato relevante: " + string(briefJSON) + "\n" +
		"Evidências verificadas desta tarefa:\n" + receipts + "\n\n" +
		"Use somente essas evidências para afirmar o que aconteceu. Não execute, planeje ou sugira tool calls nesta etapa. " +
		"Registros internos ACTION_EXECUTED/executed_at comprovam chamadas desta tarefa, mesmo que observed_at do dado seja anterior por cache. origin=native_tool identifica ferramenta nativa, não plugin externo. " +
		"Compactação intencional (truncated=true com resposta sem erro) limita cobertura; não declare falha de transporte apenas por isso. Cite links preservados quando solicitados. " +
		"Não exponha wrappers de receipts, planner, manifests ou raciocínio privado. Quando o pedido exigir modelos, fontes, hashes ou escopos, informe esses fatos comprovados com clareza. " +
		"Responda primeiro ao resultado que o usuário queria; detalhes de execução só entram se forem úteis para compreender o resultado. " +
		"Se houve ação concluída, diga o resultado concreto. Se houve bloqueio ou parcial, explique de forma curta o que ficou faltando e por quê. " +
		premiumResponseGuidance()
	if !answerReady {
		prompt += " O gate de evidência não confirmou cobertura completa do pedido. Não transforme aproximação, subconjunto ou inferência em resposta completa; deixe claro o limite comprovado."
	}
	return prompt
}

func relevantWorkEntries(objective string, entries []string, limit int) []string {
	terms := semanticTerms(objective)
	type item struct {
		value string
		score int
		index int
	}
	scored := make([]item, 0, len(entries))
	for i, entry := range entries {
		lower := strings.ToLower(entry)
		score := 0
		for _, term := range terms {
			if strings.Contains(lower, term) {
				score += 3
			}
		}
		if score > 0 {
			scored = append(scored, item{value: entry, score: score, index: i})
		}
	}
	// No semantic match means no work-memory injection. Recency alone is not relevance.
	if len(scored) == 0 {
		return nil
	}
	for i := 0; i < len(scored); i++ {
		for j := i + 1; j < len(scored); j++ {
			if scored[j].score > scored[i].score {
				scored[i], scored[j] = scored[j], scored[i]
			}
		}
	}
	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]string, 0, len(scored))
	for _, v := range scored {
		out = append(out, v.value)
	}
	return out
}
