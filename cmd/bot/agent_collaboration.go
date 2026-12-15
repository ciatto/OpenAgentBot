package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (a *application) rootCoordinatorID(ctx context.Context, t task) string {
	if strings.TrimSpace(t.RootID) == "" {
		return ""
	}
	var coordinator string
	err := a.db.pool.QueryRow(ctx, `
SELECT sender_id
FROM bot_tasks
WHERE workspace_id=$1 AND root_id=$2 AND sender_id<>''
ORDER BY depth ASC, created_at ASC
LIMIT 1
`, t.Workspace, t.RootID).Scan(&coordinator)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(coordinator)
}

func (a *application) taskReplyVisible(ctx context.Context, t task) bool {
	if t.SenderID == "" {
		return true
	}
	if !t.Callback {
		return false
	}
	coordinator := a.rootCoordinatorID(ctx, t)
	if coordinator == "" {
		return true
	}
	return t.BotID == coordinator
}

func (a *application) callbackRecipientID(ctx context.Context, t task) string {
	if strings.TrimSpace(t.SenderID) == "" {
		return ""
	}
	if !t.Callback {
		return strings.TrimSpace(t.SenderID)
	}
	coordinator := a.rootCoordinatorID(ctx, t)
	if coordinator != "" && coordinator != t.BotID {
		return coordinator
	}
	return ""
}

func (a *application) taskHandoffEvidence(ctx context.Context, t task) string {
	rows, err := a.db.pool.Query(ctx, `SELECT action,tool,status,summary,COALESCE(evidence->'read_observation','null'::jsonb)
FROM bot_action_receipts
WHERE workspace_id=$1 AND task_id=$2 AND action<>'agent_report'
ORDER BY created_at ASC LIMIT 12`, t.Workspace, t.ID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var out strings.Builder
	for rows.Next() {
		var actionName, tool, status, summary string
		var observation []byte
		if rows.Scan(&actionName, &tool, &status, &summary, &observation) != nil {
			return out.String()
		}
		if actionName == "plugin" {
			summary = persistedPluginEvidence(status, summary, observation)
		}
		summary = boundedHandoffText(strings.TrimSpace(summary), 700)
		label := strings.TrimSpace(actionName)
		if tool != "" {
			label += ":" + tool
		}
		fmt.Fprintf(&out, "- %s => %s: %s\n", label, strings.TrimSpace(status), summary)
	}
	return strings.TrimSpace(out.String())
}

func (a *application) teamHandoffPromptV2(ctx context.Context, t task, worker Bot, report string, verification taskVerification) string {
	if persisted, err := a.loadWorkerReport(ctx, t); err == nil && persisted != "" {
		report = persisted
	}
	var pending int
	_ = a.db.pool.QueryRow(ctx,
		"SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2 AND id<>$3 AND NOT starts_with(request_key,$4) AND status IN ('queued','running','awaiting_approval')",
		t.Workspace, t.RootID, t.ID, t.ID+":result:",
	).Scan(&pending)

	return formatTeamHandoffPrompt(t, worker, report, verification, a.taskHandoffEvidence(ctx, t), pending)
}

const teamHandoffFooter = "Este é um handoff interno entre agentes, não um novo pedido do usuário. " +
	"Absorva o resultado no contexto da conversa e NÃO repita ações/ferramentas já concluídas pelo worker. " +
	"Confie mais no outcome/resumo verificado e nos receipts sanitizados do que em promessas textuais do worker. " +
	"Se ainda houver trabalho da cadeia em andamento, atualize o usuário de forma breve somente quando isso for útil. " +
	"Se a cadeia estiver concluída, entregue uma síntese final clara dizendo qual agente concluiu o quê, o resultado e qualquer pendência real. " +
	"Trechos podem estar abreviados; worker_task_id referencia o estado e os receipts persistidos, não a recuperação do relatório completo."

const handoffTruncationMarker = "\n[TRUNCATED; evidence via worker_task_id/receipts]"

// Bound content fields before formatting; never slice the completed envelope
// because that can remove the close tag and the no-replay instructions.
func formatTeamHandoffPrompt(t task, worker Bot, report string, verification taskVerification, actions string, pending int) string {
	format := func(parts []string) string {
		return fmt.Sprintf(
			"[TEAM_HANDOFF]\n"+
				"worker=@%s\nworker_task_id=%s\nroot_id=%s\nworker_objective=%s\n"+
				"verified_outcome=%s\nverified_summary=%s\npending_chain_tasks=%d\n"+
				"verified_actions=%s\nworker_report=%s\n"+
				"[/TEAM_HANDOFF]\n%s",
			worker.Nickname, t.ID, t.RootID, parts[0], verification.Outcome, parts[1], pending, parts[2], parts[3], teamHandoffFooter,
		)
	}
	values := []string{t.Input, verification.Summary, actions, report}
	limits := []int{8000, 1800, 6000, 12000}
	budget := maxTaskInputBytes - len(format([]string{"", "", "", ""}))
	total, reserved := 0, 0
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
		if len(values[i]) < limits[i] {
			limits[i] = len(values[i])
		}
		total += limits[i]
		reserved += min(limits[i], len(handoffTruncationMarker))
	}
	// Distribute the available bytes proportionally across the original section
	// caps after reserving complete markers (or complete small fields). UTF-8
	// rounding only frees bytes.
	for i := range values {
		limit := limits[i]
		if total > budget {
			minimum := min(limit, len(handoffTruncationMarker))
			limit = minimum + (limit-minimum)*(budget-reserved)/(total-reserved)
		}
		values[i] = boundedHandoffText(values[i], limit)
	}
	return format(values)
}

func boundedHandoffText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	if limit < len(handoffTruncationMarker) {
		return truncateUTF8Prefix(handoffTruncationMarker, limit)
	}
	return truncateUTF8Prefix(value, limit-len(handoffTruncationMarker)) + handoffTruncationMarker
}

func (a *application) deliverSuccessfulHandoff(ctx context.Context, who actor, t task, worker Bot, all []Bot, report string, verification taskVerification) error {
	targetID := a.callbackRecipientID(ctx, t)
	if targetID == "" {
		return nil
	}
	persistedReport, err := a.persistWorkerReport(ctx, t, worker.ID, report, verification)
	if err != nil {
		return err
	}
	for _, recipient := range all {
		if recipient.ID != targetID || recipient.Status != "active" {
			continue
		}
		handoff := a.teamHandoffPromptV2(ctx, t, worker, persistedReport, verification)
		if handled, reviewErr := a.deliverCoordinationReview(ctx, t, worker, recipient, handoff); handled || reviewErr != nil {
			return reviewErr
		}
		inheritedBudget, budgetErr := a.executionBudgetForTask(ctx, t)
		if budgetErr != nil {
			return budgetErr
		}
		_, err := a.enqueueWithOptions(ctx, who, t.Channel, handoff, worker.ID, []Bot{recipient}, t.ID+":result:"+targetID, t.RootID, t.Depth+1, enqueueOptions{Callback: true, Budget: &inheritedBudget})
		return err
	}
	return fmt.Errorf("callback target unavailable")
}

func (a *application) actorForTaskSession(ctx context.Context, t task) (actor, error) {
	session, err := a.db.open(t.Session, t.Workspace+":"+t.ID)
	if err != nil {
		return actor{}, err
	}
	return a.actorForWorkspaceSession(ctx, session, t.Workspace)
}

func (a *application) deliverFailureHandoff(ctx context.Context, t task, outcome, summary, errorCode string) error {
	targetID := a.callbackRecipientID(ctx, t)
	if targetID == "" {
		return nil
	}
	who, err := a.actorForTaskSession(ctx, t)
	if err != nil {
		return err
	}
	bots, err := a.bots(ctx, t.Workspace)
	if err != nil {
		return err
	}
	var target, worker Bot
	for _, b := range bots {
		if b.ID == targetID {
			target = b
		}
		if b.ID == t.BotID {
			worker = b
		}
	}
	if target.ID == "" || target.Status != "active" {
		return fmt.Errorf("callback target unavailable")
	}
	if worker.ID == "" {
		worker = Bot{ID: t.BotID, Nickname: t.BotID, Name: t.BotID}
	}
	payload := fmt.Sprintf(
		"[TEAM_HANDOFF_FAILURE]\nworker=@%s\nworker_task_id=%s\nroot_id=%s\noutcome=%s\nerror_code=%s\nverified_summary=%s\n[/TEAM_HANDOFF_FAILURE]\n"+
			"Este é um handoff interno de falha/interrupção. Informe ao usuário de forma objetiva o que falhou, o impacto e a próxima ação segura. Não invente conclusão e não repita automaticamente ações externas que possam ter efeito colateral.",
		worker.Nickname, t.ID, t.RootID, strings.TrimSpace(outcome), strings.TrimSpace(errorCode), truncateUTF8Prefix(strings.TrimSpace(summary), 1600),
	)
	if handled, reviewErr := a.deliverCoordinationReview(ctx, t, worker, target, payload); handled || reviewErr != nil {
		return reviewErr
	}
	_, err = a.enqueue(ctx, who, t.Channel, payload, worker.ID, []Bot{target}, t.ID+":failure:"+targetID, t.RootID, t.Depth+1, true)
	return err
}

func (a *application) persistCoordinationAcknowledgement(ctx context.Context, who actor, channel, requestKey string, coordinator Bot, targets []Bot, taskIDs []string) error {
	if coordinator.ID == "" || len(targets) == 0 || len(taskIDs) == 0 {
		return nil
	}
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		name := "@" + strings.TrimSpace(target.Nickname)
		if name == "@" {
			name = target.Name
		}
		names = append(names, name)
	}
	content := "Deleguei esta etapa para " + strings.Join(names, ", ") + ". Vou acompanhar o trabalho e te aviso quando houver resultado ou bloqueio."
	if len(names) == 1 {
		content = "Deleguei esta etapa para " + names[0] + ". Vou acompanhar e te aviso quando terminar ou se encontrar algum bloqueio."
	}
	idHash := digest("coordination-ack\x00" + who.workspace + "\x00" + requestKey)
	if len(idHash) > 40 {
		idHash = idHash[:40]
	}
	m := Message{
		ID:       "msg_coord_" + idHash,
		Channel:  channel,
		SenderID: coordinator.ID,
		Name:     coordinator.Name,
		Role:     "bot",
		Content:  content,
		Status:   "complete",
		TaskID:   "",
		At:       time.Now().UTC(),
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `
INSERT INTO bot_messages(id,workspace_id,channel_id,sender_id,sender_name,role,content,status,task_id,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
ON CONFLICT(workspace_id,id) DO NOTHING
RETURNING seq
`, m.ID, who.workspace, m.Channel, m.SenderID, m.Name, m.Role, m.Content, m.Status, m.TaskID, m.At).Scan(&m.Seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = emit(ctx, tx, who.workspace, channel, "message", m); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
