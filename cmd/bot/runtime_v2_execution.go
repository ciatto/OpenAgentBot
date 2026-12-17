package main

import (
	"context"
	"errors"
	"github.com/ciatto/OpenAgentBot/internal/providers"
	"log"
	"time"
)

func (a *application) executeTaskV2(parent context.Context, t task) {
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				tag, e := a.db.pool.Exec(ctx, "UPDATE bot_tasks SET lease_until=now()+interval '45 seconds' WHERE workspace_id=$1 AND id=$2 AND revision=$3 AND status='running'", t.Workspace, t.ID, t.Revision)
				if e != nil || tag.RowsAffected() != 1 {
					cancel()
					return
				}
			}
		}
	}()

	var targetBot Bot
	if allBots, botsErr := a.bots(ctx, t.Workspace); botsErr == nil {
		for _, b := range allBots {
			if b.ID == t.BotID && b.Status == "active" {
				targetBot = b
				break
			}
		}
	}
	useV3 := targetBot.ID != "" && ((targetBot.ProviderID != "" && targetBot.ProviderID != providers.ProviderCiattoAI) || targetBot.RunnerID != "")
	var verification taskVerification
	var runErr error
	useUnified := t.ProviderID == unifiedProviderID || targetBot.ProviderID == unifiedProviderID
	if useUnified {
		verification, runErr = a.runUnifiedTask(ctx, t, targetBot)
	} else if useV3 {
		verification, runErr = a.executeTaskV3(ctx, t, targetBot)
	} else {
		verification, runErr = a.runTaskV2(ctx, t)
	}
	finishCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()

	status, code := "succeeded", ""
	if verification.Outcome == "" {
		verification.Outcome = "blocked"
	}
	if verification.Summary == "" {
		verification.Summary = "Tarefa concluída."
	}
	if runErr != nil {
		if errors.Is(runErr, errApprovalPending) {
			status = "awaiting_approval"
			code = "APPROVAL_REQUIRED"
			verification.Outcome = "waiting"
			verification.Summary = "Aguardando aprovação do usuário para continuar."
		} else {
			status = "failed"
			code = "EXECUTION_FAILED"
			verification.Outcome = "failed"
			var aiErr *aiResponseError
			if errors.As(runErr, &aiErr) {
				code = aiErr.Code
				verification.Summary = aiErr.UserMessage()
			}
			if errors.Is(runErr, errExternalOutcomeUnknown) {
				code = "ACTION_OUTCOME_UNKNOWN"
				verification.Outcome = "blocked"
			}
			if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
				code = "INTERRUPTED"
			}
			if verification.Summary == "" || verification.Summary == "Tarefa concluída." {
				verification.Summary = "A execução não conseguiu concluir a tarefa."
			}
		}
	}

	tx, e := a.db.pool.Begin(finishCtx)
	if e != nil {
		return
	}
	defer tx.Rollback(finishCtx)
	tag, e := tx.Exec(finishCtx,
		"UPDATE bot_tasks SET status=$4,outcome=$5,result_summary=$6,error_code=$7,completed_at=CASE WHEN $4='awaiting_approval' THEN NULL ELSE now() END,lease_until=NULL WHERE workspace_id=$1 AND id=$2 AND revision=$3 AND status='running'",
		t.Workspace, t.ID, t.Revision, status, verification.Outcome, verification.Summary, code)
	if e != nil || tag.RowsAffected() != 1 {
		return
	}

	if runErr != nil && !errors.Is(runErr, errApprovalPending) {
		log.Printf("ciatto-bot task failure task_id=%s bot_id=%s code=%s err=%v", t.ID, t.BotID, code, runErr)
		if a.taskReplyVisible(finishCtx, t) {
			content := "A tarefa falhou antes de concluir. O trabalho já registrado foi preservado; nenhuma ação externa será repetida automaticamente."
			var aiErr *aiResponseError
			if errors.As(runErr, &aiErr) {
				content = aiErr.UserMessage()
			}
			if code == "ACTION_OUTCOME_UNKNOWN" {
				content = "A ferramenta não confirmou o resultado. O efeito pode ter ocorrido; nenhuma nova tentativa automática será feita. Confira o recurso no serviço externo antes de reenviar a operação."
			}
			if code == "INTERRUPTED" {
				content = "A tarefa foi interrompida antes de concluir. O trabalho já registrado foi preservado; nenhuma ação externa será repetida automaticamente."
			}
			m := Message{
				ID: newID("msg"), Channel: t.Channel, ThreadID: normalizeThreadID(t.ThreadID), SenderID: t.BotID, Name: t.BotID, Role: "system",
				Content: content,
				Status:  "error", TaskID: t.ID, At: time.Now().UTC(),
			}
			if e = insertMessage(finishCtx, tx, t.Workspace, &m); e == nil {
				e = emit(finishCtx, tx, t.Workspace, t.Channel, "message", m)
			}
			if e != nil {
				return
			}
		}
	}
	if e = emit(finishCtx, tx, t.Workspace, t.Channel, "workspace", map[string]any{
		"task_id": t.ID, "status": status, "outcome": verification.Outcome,
	}); e != nil {
		return
	}
	if e = tx.Commit(finishCtx); e != nil {
		return
	}
	a.eventStreams.notify(t.Workspace)
	if !useUnified && !useV3 && a.afterActionReviews && status != "awaiting_approval" && !isAIQuotaError(runErr) {
		a.scheduleAfterActionReview(t, verification, status)
	}
	if runErr != nil && !errors.Is(runErr, errApprovalPending) {
		handoffCtx, cancelHandoff := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelHandoff()
		if err := a.deliverFailureHandoff(handoffCtx, t, verification.Outcome, verification.Summary, code); err != nil {
			log.Printf("ciatto-bot failure handoff task_id=%s callback_error=%v", t.ID, err)
			// Handoff authentication/capacity can fail after the terminal result was
			// committed. Preserve visibility locally without reviving execution.
			noticeCtx, cancelNotice := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancelNotice()
			if noticeErr := a.persistFailureNotice(noticeCtx, t); noticeErr != nil {
				log.Printf("ciatto-bot failure notice task_id=%s notice_error=%v", t.ID, noticeErr)
			}
		}
	}
}
