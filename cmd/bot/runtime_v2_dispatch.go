package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"
)

type runtimeV2DispatchResult struct {
	Verification        taskVerification
	Receipts            string
	DirectRead          bool
	Skip, Stop          bool
	Result              any
	Summary             string
	DirectEvidenceReady bool
}

// dispatchRuntimeV2Action is the admission and durable execution boundary.
// No external effect may precede revalidation, replay protection and approval.
func (a *application) dispatchRuntimeV2Action(ctx context.Context, session string, who actor, t task, bot Bot, act action, step int, budget executionBudget, directRead bool, directRecipe directReadRecipe, receipts string) (runtimeV2DispatchResult, error) {
	out := runtimeV2DispatchResult{Receipts: receipts, DirectRead: directRead}
	var e error
	if e = a.revalidateRuntimeV2Action(ctx, session, t, bot); e != nil {
		return out, e
	}

	if act.Action == "plugin" {
		toolFailures, failureErr := a.toolFailureCount(ctx, t)
		if failureErr != nil {
			return out, failureErr
		}
		if toolFailures >= budget.MaxToolFailures {
			out.Receipts += fmt.Sprintf("\nTOOL_FAILURE_BUDGET_EXHAUSTED: %d falhas de ferramenta já ocorreram; escolha uma alternativa não repetitiva ou responda com bloqueio verificável.", toolFailures)
			// The budget is shared by the whole root chain. Do not spend the
			// remaining planner steps repeatedly requesting tools that can no
			// longer be admitted; synthesize the verified limitation now.
			out.Stop = true
			return out, nil
		}
	}

	replayState, replayErr := a.actionReplayGuard(ctx, t, act)
	if replayErr != nil {
		return out, replayErr
	}
	if next, blocked, err := runtimeV2ReplayDecision(out, replayState); blocked {
		return next, err
	}
	approvalID, approvalErr := a.ensureApproval(ctx, who, t, bot, act)
	if errors.Is(approvalErr, errApprovalPending) {
		return runtimeV2DispatchResult{Verification: taskVerification{Outcome: "waiting", Summary: "Aguardando aprovação do usuário para continuar."}}, errApprovalPending
	}
	if errors.Is(approvalErr, errActionDenied) {
		if approvalID == "" {
			_ = a.recordActionReceipt(ctx, t, bot.ID, step, act, "denied", "A política atual negou esta ação.", 0, "")
		}
		out.Receipts += "\nAção negada pela política ou pelo usuário; não foi executada."
		out.Skip = true
		return out, nil
	}
	if approvalErr != nil {
		return out, approvalErr
	}

	intentID := ""
	if act.Action == "plugin" {
		safe, safeErr := a.pluginActionIsReadOnly(ctx, t.Workspace, act)
		if safeErr != nil {
			return out, safeErr
		}
		if !safe {
			intentID, e = a.reservePluginIntent(ctx, t, bot.ID, step, act, approvalID)
			if e != nil {
				return out, e
			}
		}
	}
	started := time.Now()
	result, actionErr := a.performActionV2(ctx, who, t, bot, act, step)
	if actionErr != nil {
		if intentID != "" {
			receiptStatus := "unknown"
			if errors.Is(actionErr, errPluginNotExecuted) {
				receiptStatus = "not_executed"
			}
			if receiptErr := a.finishPluginIntent(ctx, t, intentID, receiptStatus, actionErr.Error(), time.Since(started)); receiptErr != nil {
				return out, receiptErr
			}
			if receiptStatus == "unknown" {
				log.Printf("ciatto-bot plugin-action task_id=%s plugin_id=%s tool=%s status=unknown duration_ms=%d", t.ID, act.PluginID, act.Tool, time.Since(started).Milliseconds())
				return runtimeV2DispatchResult{Verification: taskVerification{Outcome: "blocked", Summary: "A chamada externa perdeu a confirmação. O efeito pode ter ocorrido; retry automático foi bloqueado."}}, errExternalOutcomeUnknown
			}
		} else if receiptErr := a.recordActionReceipt(ctx, t, bot.ID, step, act, "failed", actionErr.Error(), time.Since(started), approvalID); receiptErr != nil {
			return out, receiptErr
		}
		out.Receipts += "\nACTION_FAILED action=" + act.Action + " plugin=" + act.PluginID + " tool=" + act.Tool + " error=" + actionErr.Error()
		if errors.Is(actionErr, errDelegationBudgetExhausted) {
			return runtimeV2DispatchResult{Verification: taskVerification{Outcome: "blocked", Summary: "O orçamento de delegações da tarefa foi atingido; nenhuma nova tarefa foi criada."}}, actionErr
		}
		out.Skip = true
		return out, nil
	}
	directEvidenceReady := false
	var summary string
	var observation *readObservation
	if act.Action == "plugin" {
		evidence, ok := result.(pluginCallEvidence)
		if !ok {
			return out, errors.New("invalid plugin evidence")
		}
		summary = pluginEvidenceSummary(act.PluginID, act.Tool, evidence)
		observation = evidence.Observation
		if out.DirectRead && step == 0 {
			directEvidenceReady = directReadEvidenceReady(directRecipe, evidence)
		}
		if evidence.IsError {
			log.Printf("ciatto-bot plugin-action task_id=%s plugin_id=%s tool=%s status=provider_error duration_ms=%d", t.ID, act.PluginID, act.Tool, time.Since(started).Milliseconds())
			if intentID != "" {
				if receiptErr := a.finishPluginIntent(ctx, t, intentID, "unknown", summary, time.Since(started)); receiptErr != nil {
					return out, receiptErr
				}
				return runtimeV2DispatchResult{Verification: taskVerification{Outcome: "blocked", Summary: "A ferramenta retornou erro para uma operação com efeitos possíveis. Reconcilie o resultado; retry automático bloqueado."}}, errExternalOutcomeUnknown
			}
			if receiptErr := a.recordActionReceipt(ctx, t, bot.ID, step, act, "failed", summary, time.Since(started), approvalID); receiptErr != nil {
				return out, receiptErr
			}
			out.Receipts += "\n" + summary
			if out.DirectRead && step == 0 {
				out.DirectRead = false
				out.Receipts += "\nDIRECT_READ_FALLBACK: a leitura autoritativa falhou; retomando planner completo."
			}
			out.Skip = true
			return out, nil
		}
	} else {
		encoded, _ := json.Marshal(result)
		summary = string(encoded)
	}
	summary = truncateUTF8Prefix(summary, 12000)
	if intentID != "" {
		e = a.finishPluginIntent(ctx, t, intentID, "succeeded", summary, time.Since(started))
	} else {
		e = a.recordActionReceipt(ctx, t, bot.ID, step, act, "succeeded", summary, time.Since(started), approvalID, observation)
	}
	if e != nil {
		return out, e
	}
	a.consumeApproval(ctx, who.workspace, approvalID)
	out.Receipts += fmt.Sprintf("\nACTION_EXECUTED: action=%s plugin_id=%s tool=%s origin=%s executed_at=%s status=succeeded",
		act.Action, act.PluginID, act.Tool, toolEvidenceOrigin(act.Action, act.PluginID, act.Tool), time.Now().UTC().Format(time.RFC3339Nano))
	out.Result = result
	out.Summary = summary
	out.DirectEvidenceReady = directEvidenceReady
	return out, nil
}

// runtimeV2ReplayDecision converts the durable replay guard into a dispatch
// decision, keeping previously completed or uncertain actions non-repeatable.
func runtimeV2ReplayDecision(out runtimeV2DispatchResult, replayState string) (runtimeV2DispatchResult, bool, error) {
	if replayState == "already_succeeded" {
		out.Receipts += "\nAção idêntica já possui receipt succeeded; não será repetida."
		out.Skip = true
		return out, true, nil
	}
	if replayState == "outcome_unknown" {
		return runtimeV2DispatchResult{Verification: taskVerification{Outcome: "blocked", Summary: "Uma chamada externa tem resultado desconhecido. Reconcilie o efeito no serviço antes de uma nova tentativa."}}, true, errExternalOutcomeUnknown
	}
	if replayState == "retry_budget_exhausted" {
		out.Receipts += "\nAção idêntica falhou duas vezes; retry automático bloqueado."
		out.Skip = true
		return out, true, nil
	}
	return out, false, nil
}
