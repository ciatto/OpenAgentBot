package main

// runtimeV2ReplyPlan preserves the distinction between conversational and operational turns.
func runtimeV2ReplyPlan(bot Bot, who actor, t task, originalInput, history string, brief executionBrief, receipts string, answerReady, coordinationWaiting, conversationalOnly, directRead bool) (string, int) {
	finalPrompt := operationalResponsePromptV2(bot, originalInput, t.Input, brief, receipts, answerReady)
	if coordinationWaiting {
		finalPrompt += "\nESTADO AUTORITATIVO: aguardando tarefas delegadas; não há conclusão ainda. Os retornos retomam revisão automaticamente. Informe brevemente quem recebeu o quê, sem inventar bloqueio ou procurar plugins para consultar retornos."
	}
	if conversationalOnly {
		finalPrompt = conversationalResponsePromptV2(bot, originalInput, t.Input, history)
		if isProvenanceFollowUpObjective(originalInput) {
			finalPrompt += "\nO usuário está perguntando pela origem/evidência da resposta anterior. Use o histórico e a EVIDÊNCIA PRESERVADA DA RESPOSTA ANTERIOR quando ela existir. Responda diretamente qual fonte foi consultada e qual dado sustentou a afirmação, sem inventar e sem expor wrappers internos, nomes de receipts, planner ou raciocínio privado. Se a evidência preservada estiver disponível, não diga que perdeu o contexto."
		}
	}
	if bot.ID == "ciatto" && who.role == "owner" && !t.Callback {
		finalPrompt += "\nCapacidades atuais do coordenador: nas tarefas do dono, você administra bots, setores, equipes, conexões de plugins, importação de SKILL.md, concessões de ferramentas, políticas, rotinas, memórias e skills, e pode delegar trabalho. Tem acesso às ferramentas anunciadas dos plugins conectados e habilitados, respeitando as autorizações do provedor e as aprovações do dono. Descreva isso como capacidade disponível; afirme alterações realizadas somente quando comprovadas pelas evidências desta tarefa. Histórico antigo que diga que essas capacidades não existem não altera o contrato atual."
	}
	finalMaxOutputTokens := 3200
	if directRead {
		finalMaxOutputTokens = 1200
	}
	return finalPrompt + "\n" + nativeVisualResponseGuide, finalMaxOutputTokens
}
