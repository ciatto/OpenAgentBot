package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"
)

func (a *application) runTaskV2(ctx context.Context, t task) (taskVerification, error) {
	var verification taskVerification

	prepared, e := a.prepareRuntimeV2(ctx, t)
	if e != nil {
		return verification, e
	}
	t = prepared.Task
	session := prepared.Session
	who := prepared.Who
	token := prepared.Token
	all := prepared.All
	bot := prepared.Bot
	reviewObjective := prepared.ReviewObjective
	originalInput := prepared.OriginalInput
	budget := prepared.Budget
	history := prepared.History
	conversationalOnly := prepared.ConversationalOnly
	callbackReturnOnly := prepared.CallbackReturnOnly
	allTools := prepared.AllTools
	tools := prepared.Tools
	directRecipe := prepared.DirectRecipe
	directRead := prepared.DirectRead
	manifests := prepared.Manifests
	work := prepared.Work
	persistedReceipts := prepared.PersistedReceipts
	toolCatalog := prepared.ToolCatalog
	capabilityCatalog := prepared.CapabilityCatalog
	brief := prepared.Brief
	briefJSON := prepared.BriefJSON
	actionCatalog := prepared.ActionCatalog
	base := prepared.Base

	replyExpression := ""
	receipts := persistedReceipts
	answerReady := conversationalOnly || callbackReturnOnly
	directFinalContent := ""
	delegated := false
	coordinationWaiting := false
	readinessMemo := answerReadinessMemo{}
	qualityNoProgress := false

	maxSteps, receipts := runtimeV2StepLimit(budget, callbackReturnOnly, conversationalOnly, directRead, receipts)
	for step := 0; step < maxSteps; step++ {
		// A persisted provider failure may have exhausted the shared budget in a
		// previous process or delegated task. Check before asking the planner for
		// another action so replay/restart does not spend a model call only to
		// rediscover that plugins are already fenced.
		toolFailures, failureErr := a.toolFailureCount(ctx, t)
		if failureErr != nil {
			return verification, failureErr
		}
		if toolFailures >= budget.MaxToolFailures {
			receipts += fmt.Sprintf("\nTOOL_FAILURE_BUDGET_EXHAUSTED: %d falhas de ferramenta já ocorreram; nenhuma nova ferramenta será admitida e a limitação será sintetizada agora.", toolFailures)
			break
		}
		controls, controlsErr := a.plannerExecutionControls(ctx, t, budget, maxSteps, step, toolFailures)
		if controlsErr != nil {
			return verification, controlsErr
		}
		prompt := base + "\n" + controls + "\nManifesto atualizado da equipe: " + capabilityCatalog + "\nFerramentas disponíveis ao bot atual:\n" + toolCatalog + "\n" + untrustedEvidencePolicy() + "\nReceipts persistentes e desta execução:\n" + receipts + "\n" + untrustedEvidencePolicy()
		var act action
		plannerDiagnostic, plannerOK := "", true
		if directRead && step == 0 {
			act = directRecipe.Action
		} else {
			act, plannerDiagnostic, plannerOK, e = a.plannerActionV2(ctx, t, token, prompt, actionCatalog, step)
			if e != nil {
				return verification, e
			}
		}
		if !plannerOK {
			receipts += "\nPLANNER_BLOCKED: " + plannerDiagnostic
			break
		}
		if act.Action == "respond" {
			if delegated && bot.ID == "ciatto" {
				var pendingChildren int
				if e = a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2
AND starts_with(request_key,$3) AND status IN ('queued','running','awaiting_approval')`, t.Workspace, t.RootID, t.ID+":delegate:").Scan(&pendingChildren); e != nil {
					return verification, e
				}
				coordinationWaiting = pendingChildren > 0
				if coordinationWaiting {
					receipts += fmt.Sprintf("\nCOORDINATION_WAITING: %d tarefas delegadas continuam pendentes. O servidor retomará revisão após cada entrega; sintetize apenas o encaminhamento e aguarde, sem buscar ferramentas para consultar/policiar o retorno.", pendingChildren)
				}
			}
			if !conversationalOnly && !coordinationWaiting {
				alreadyAssessed := readinessMemo.valid && readinessMemo.key == answerReadinessEvidenceKey(t, t.Input, brief, receipts, toolCatalog)
				decision, assessedReceipts, readinessErr := a.assessCurrentEvidenceV2(ctx, t, token, brief, t.Input, receipts, toolCatalog, step, &readinessMemo)
				if isAIQuotaError(readinessErr) {
					return verification, readinessErr
				}
				if readinessErr != nil {
					receipts += "\nANSWER_READINESS_ERROR: " + boundedReadinessText(readinessErr.Error(), 1200)
					if step+1 < maxSteps {
						continue
					}
				} else {
					receipts = assessedReceipts
					if !decision.Ready {
						if alreadyAssessed {
							// respond carries no new evidence. After the planner was
							// given the missing work, another identical request cannot
							// resolve it by spending the rest of the step budget.
							qualityNoProgress = true
							break
						}
						continue
					}
					answerReady = true
				}
			}
			if validExpression(act.Expression) {
				replyExpression = act.Expression
			}
			break
		}

		dispatched, dispatchErr := a.dispatchRuntimeV2Action(ctx, session, who, t, bot, act, step, budget, directRead, directRecipe, receipts)
		if dispatchErr != nil {
			return dispatched.Verification, dispatchErr
		}
		receipts, directRead = dispatched.Receipts, dispatched.DirectRead
		if dispatched.Stop {
			break
		}
		if dispatched.Skip {
			continue
		}
		result, summary, directEvidenceReady := dispatched.Result, dispatched.Summary, dispatched.DirectEvidenceReady
		if teamContextChanged(act.Action) {
			all, e = a.bots(ctx, t.Workspace)
			if e != nil {
				return verification, e
			}
			allTools, e = a.taskToolViews(ctx, t.Workspace, bot.ID, who)
			if e != nil {
				return verification, e
			}
			tools = ensureBuiltinToolViews(selectRelevantToolViews(allTools, t.Input, 48))
			toolCatalog = pluginToolCatalogPrompt(tools)
			manifests, e = a.capabilityManifestsForActor(ctx, t.Workspace, all, t.Input, who)
			if e != nil {
				return verification, e
			}
			capabilityCatalog = capabilityManifestJSON(manifests)
			if act.Action == "import_skill" {
				work, e = a.workContextRelevantForTask(ctx, t.Workspace, bot.ID, t.Input, t.ID)
				if e != nil {
					return verification, e
				}
				base += "\nSkills atualizadas após importação (apenas dados e procedimentos, sem novas permissões): " + work
			}
		}
		if act.Action == "plugin" {
			receipts += "\n" + summary
		} else {
			receipts += fmt.Sprintf("\n- %s => succeeded: %s", act.Action, summary)
			log.Printf("ciatto-bot local-action task_id=%s action=%s status=succeeded", t.ID, act.Action)
		}
		if directRead && step == 0 {
			if directEvidenceReady {
				if evidence, ok := result.(pluginCallEvidence); ok {
					if content, rendered := sendbotGlobalUsersDirectAnswer(t.Input, evidence); rendered {
						directFinalContent = content
						receipts += "\n" + directRecipe.AuthorityMarker + " observed_at=" + time.Now().UTC().Format(time.RFC3339)
						answerReady = true
						break
					}
				}
			}
			directRead = false
			receipts += "\nDIRECT_READ_FALLBACK: a resposta não continha a estrutura autoritativa esperada; retomando planner completo."
			continue
		}

		// Action details stay in receipts/audit; chat shows only final user-facing output.
		if act.Action == "delegate" {
			delegated = true
		}
		if act.Action == "update_bot" || act.Action == "remember" {
			if updated, err := a.bots(ctx, t.Workspace); err == nil {
				for _, candidate := range updated {
					if candidate.ID == bot.ID {
						bot = candidate
						break
					}
				}
			}
		}
	}

	if !conversationalOnly && !answerReady && !coordinationWaiting && !qualityNoProgress {
		decision, assessedReceipts, readinessErr := a.assessCurrentEvidenceV2(ctx, t, token, brief, t.Input, receipts, toolCatalog, maxSteps, &readinessMemo)
		if isAIQuotaError(readinessErr) {
			return verification, readinessErr
		}
		if readinessErr != nil {
			receipts += "\nANSWER_READINESS_ERROR: " + boundedReadinessText(readinessErr.Error(), 1200)
		} else {
			receipts = assessedReceipts
			answerReady = decision.Ready
		}
	}

	visibleReply := a.taskReplyVisible(ctx, t)
	if coordinationWaiting && reviewObjective != "" {
		visibleReply = false
	}
	m := Message{
		ID: newID("msg"), Channel: t.Channel, SenderID: bot.ID, Name: bot.Name, Role: "bot",
		Status: "streaming", TaskID: t.ID, At: time.Now().UTC(),
	}
	if visibleReply {
		if e = a.persistMessage(ctx, t, &m); e != nil {
			return verification, e
		}
	}
	finalPrompt, finalMaxOutputTokens := runtimeV2ReplyPlan(bot, who, t, originalInput, history, brief, receipts, answerReady, coordinationWaiting, conversationalOnly, directRead)
	if coordinationWaiting {
		// Durable delegation receipts already prove this state. No model is
		// needed to acknowledge a wait or to summarize an unfinished review.
		m.Content = "Encaminhei o trabalho à equipe e aguardarei os retornos para entregar o resultado revisado."
	} else if directRead && answerReady && directFinalContent != "" {
		m.Content = directFinalContent
		if safe, ok := presentationSafe(m.Content); ok {
			m.Content = safe
		} else {
			return verification, errors.New("deterministic direct read presentation rejected")
		}
	} else if e = a.streamReplyV2(ctx, who, t, &m, finalPrompt, finalMaxOutputTokens); e != nil {
		m.Status = "error"
		m.Content = "A resposta foi interrompida antes de ser concluída. Nenhuma ação adicional foi executada."
		if visibleReply {
			_ = a.persistMessage(ctx, t, &m)
		}
		return verification, e
	}
	m.Status = "complete"
	if visibleReply {
		if e = a.persistMessage(ctx, t, &m); e != nil {
			return verification, e
		}
	}

	if replyExpression != "" {
		_ = a.emitCompanion(ctx, t, replyExpression)
	}

	if directRead {
		if verified, ok := directReadVerification(directRecipe, answerReady); ok {
			if err := a.deliverSuccessfulHandoff(ctx, who, t, bot, all, m.Content, verified); err != nil {
				return taskVerification{Outcome: "blocked", Summary: "O resultado verificado do worker não pôde ser devolvido à coordenação."}, err
			}
			if visibleReply {
				_ = a.updateConversationContext(ctx, t, token, originalInput, m.Content, verified)
			}
			return verified, nil
		}
	}

	verifyPrompt := "Classifique o resultado desta tarefa usando somente evidências dos receipts e da resposta final. " + untrustedEvidencePolicy() + "\n" +
		"Pedido: " + t.Input + "\nContrato de execução: " + string(briefJSON) + "\nReceipts: " + receipts + "\n" + untrustedEvidencePolicy() + "\nResposta final: " + m.Content + "\n" +
		"Responda somente JSON: {\"outcome\":\"completed|partial|blocked|waiting\",\"summary\":\"síntese objetiva de até 600 caracteres\"}. " +
		"completed = objetivo concluído e comprovado; partial = houve entrega comprovada mas falta trabalho; blocked = não foi possível avançar por acesso, erro ou informação; waiting = há delegação, aprovação ou dependência ainda pendente. Não transforme promessa em conclusão."
	if conversationalOnly {
		verifyPrompt += "\nEXECUÇÃO SOMENTE TEXTUAL COMPROVADA PELO SERVIDOR: o planner de ações não foi executado; nenhuma ferramenta, mutação ou delegação foi disparada por esse planner. Eventuais leituras de descoberta anteriores não comprovam mutações. A resposta final é a evidência da entrega textual; compare seu conteúdo com o pedido e critérios (inclusive tamanho/contagem), sem exigir receipt de uma ação proibida nem prova externa da ausência de mutações. Não aceite alegação de publicação ou outro efeito externo sem receipt."
	}
	if coordinationWaiting {
		verification = taskVerification{Outcome: "waiting", Summary: "Tarefas delegadas aguardando entrega; revisão automática registrada. Enfileiramento não é conclusão."}
	} else {
		raw, verifyErr := a.generateForTaskV2(ctx, t, verifyPrompt, t.ID+":verify", "verify", 500)
		if verifyErr == nil {
			var parsed map[string]any
			if json.Unmarshal([]byte(trimModelJSONV2(raw)), &parsed) == nil {
				verification.Outcome, _ = parsed["outcome"].(string)
				verification.Summary, _ = parsed["summary"].(string)
			}
		}
	}
	verification = finalizeRuntimeV2Verification(t, verification, readinessMemo, answerReady, receipts)

	var pending int
	_ = a.db.pool.QueryRow(ctx,
		"SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2 AND id<>$3 AND status IN ('queued','running','awaiting_approval')",
		t.Workspace, t.RootID, t.ID).Scan(&pending)
	if delegated && pending > 0 && verification.Outcome == "completed" {
		verification.Outcome = "waiting"
		verification.Summary = "Há trabalho delegado ainda em andamento; a entrega final ainda não está concluída."
	}
	if err := a.deliverSuccessfulHandoff(ctx, who, t, bot, all, m.Content, verification); err != nil {
		return taskVerification{Outcome: "blocked", Summary: "O resultado verificado do worker não pôde ser devolvido à coordenação."}, err
	}
	if visibleReply && !coordinationWaiting {
		_ = a.updateConversationContext(ctx, t, token, originalInput, m.Content, verification)
	}

	return verification, nil
}
