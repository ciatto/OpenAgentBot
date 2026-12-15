package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/jackc/pgx/v5"
)

var (
	mutatingIntentRe = regexp.MustCompile(`(?i)\b(execut|crie|criar|envie|enviar|publiqu|implant|deploy|corrij|alter|atualiz|delet|remov|rode|test|instal|agend|pare|conclua)`)
	claimCompleteRe  = regexp.MustCompile(`(?i)\b(concluíd|concluid|executad|enviad|publicad|aplicad|implantad|finalizad|feito|pronto|done|completed|deployed|fixed|created)\b`)
)

func classifyToolError(err error) string {
	if err == nil {
		return "succeeded"
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	switch {
	// A timeout or broken transport cannot prove that the remote service did
	// not execute the action. Classify uncertainty before any dial heuristics.
	case errors.Is(err, context.DeadlineExceeded) ||
		strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "dial tcp"):
		return "unknown"
	// Only a definitively refused connection or DNS failure may retry a
	// mutating action without risking duplicate side effects.
	case strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host"):
		return "not_executed"
	default:
		return "failed"
	}
}

func isTransientToolError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "temporary") ||
		strings.Contains(msg, "502") ||
		strings.Contains(msg, "503") ||
		strings.Contains(msg, "504") ||
		strings.Contains(msg, "429") ||
		strings.Contains(msg, "eof") ||
		strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "timeout")
}

// executeGuardedTool enforces explicit workspace/bot policies, approval gates, durable write-intent reservation,
// crash-safe replay protection, and bounded transient retries (only for read-only or proven pre-dispatch failures).
func (a *application) executeGuardedTool(
	ctx context.Context,
	who actor,
	t task,
	bot Bot,
	act action,
	readOnly bool,
	execFn func(context.Context) (string, error),
) (string, string, error) {
	// Always honor explicit policy decisions (deny/confirm), even when bot.AutonomyMode == "autonomous".
	mode, err := a.actionPolicy(ctx, who.workspace, bot.ID, act)
	if err != nil {
		return "", "failed", err
	}
	if mode == "deny" {
		_ = a.recordActionReceipt(ctx, t, bot.ID, 0, act, "denied", "Ação bloqueada por política explícita de segurança.", 0, "")
		return "", "denied", errActionDenied
	}

	var approvalID string
	if mode == "confirm" || (!readOnly && bot.AutonomyMode == providers.AutonomyEnterprise) {
		approvalID, err = a.ensureApproval(ctx, who, t, bot, act, !readOnly && bot.AutonomyMode == providers.AutonomyEnterprise)
		if err != nil {
			return "", "approval_required", err
		}
	}

	if readOnly {
		var lastErr error
		started := time.Now()
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					_ = a.recordActionReceipt(ctx, t, bot.ID, 0, act, "failed", ctx.Err().Error(), time.Since(started), approvalID)
					return "", "failed", ctx.Err()
				case <-time.After(time.Duration(attempt*80) * time.Millisecond):
				}
			}
			out, callErr := execFn(ctx)
			if callErr == nil {
				_ = a.recordActionReceipt(ctx, t, bot.ID, 0, act, "succeeded", truncateUTF8Prefix(out, 1500), time.Since(started), approvalID)
				return out, "succeeded", nil
			}
			lastErr = callErr
			if !isTransientToolError(callErr) {
				break
			}
		}
		_ = a.recordActionReceipt(ctx, t, bot.ID, 0, act, "failed", truncateUTF8Prefix(lastErr.Error(), 1500), time.Since(started), approvalID)
		return "", "failed", lastErr
	}

	guard, err := a.actionReplayGuard(ctx, t, act)
	if err != nil {
		return "", "failed", err
	}
	switch guard {
	case "already_succeeded":
		return `{"idempotent_skip":true,"message":"Ação externa idêntica já confirmada com sucesso anteriormente; repetição bloqueada."}`, "succeeded", nil
	case "outcome_unknown":
		return "", "unknown", errExternalOutcomeUnknown
	case "retry_budget_exhausted":
		return "", "failed", errors.New("orçamento de tentativas excedido para ação externa com falha")
	}

	// Mutating external call: reserve durable intent BEFORE dispatching so any crash blocks speculative replay.
	started := time.Now()
	maxPreDispatchAttempts := 2
	for attempt := 0; attempt < maxPreDispatchAttempts; attempt++ {
		intentID, rErr := a.reservePluginIntent(ctx, t, bot.ID, 0, act, approvalID)
		if rErr != nil {
			if errors.Is(rErr, errExternalOutcomeUnknown) {
				return "", "unknown", rErr
			}
			return "", "failed", rErr
		}
		out, callErr := execFn(ctx)
		if callErr == nil {
			_ = a.finishPluginIntent(ctx, t, intentID, "succeeded", out, time.Since(started))
			a.consumeApproval(ctx, who.workspace, approvalID)
			return out, "succeeded", nil
		}
		classified := classifyToolError(callErr)
		_ = a.finishPluginIntent(ctx, t, intentID, classified, callErr.Error(), time.Since(started))
		// Only retry automatically when proven NOT executed remotely (e.g. dial/connection refused before dispatch).
		if classified == "not_executed" && attempt+1 < maxPreDispatchAttempts {
			select {
			case <-ctx.Done():
				return "", "not_executed", ctx.Err()
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		if classified == "unknown" {
			return "", "unknown", fmt.Errorf("%w: %v", errExternalOutcomeUnknown, callErr)
		}
		return "", classified, callErr
	}
	return "", "failed", errors.New("execução não concluída")
}

func (a *application) reconcileReceiptHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	receiptID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Outcome string `json:"outcome"` // succeeded | not_executed | failed
		Note    string `json:"note"`
	}
	if err := readBody(w, r, &in); err != nil || receiptID == "" {
		apiError(w, errInvalid)
		return
	}
	outcome := strings.ToLower(strings.TrimSpace(in.Outcome))
	switch outcome {
	case "succeeded", "not_executed", "failed":
	default:
		writeError(w, http.StatusBadRequest, "INVALID_OUTCOME", "outcome deve ser succeeded, not_executed ou failed.")
		return
	}

	var curStatus, taskID string
	err := a.db.pool.QueryRow(r.Context(), `
SELECT status,task_id FROM bot_action_receipts WHERE workspace_id=$1 AND id=$2`,
		who.workspace, receiptID).Scan(&curStatus, &taskID)
	if err != nil {
		writeError(w, http.StatusNotFound, "RECEIPT_NOT_FOUND", "Receipt não encontrado.")
		return
	}
	if curStatus != "executing" && curStatus != "unknown" && curStatus != "failed" {
		writeError(w, http.StatusConflict, "RECEIPT_ALREADY_RESOLVED", "Receipt já finalizado como "+curStatus)
		return
	}

	summary := strings.TrimSpace(in.Note)
	if summary == "" {
		summary = "Reconciliação explícita pelo operador: " + outcome
	}
	evidence, _ := json.Marshal(map[string]any{
		"reconciled_by":     who.subject,
		"previous_status":   curStatus,
		"reconciled_at":     time.Now().UTC().Format(time.RFC3339),
		"reconcile_outcome": outcome,
	})
	_, err = a.db.pool.Exec(r.Context(), `
UPDATE bot_action_receipts
SET status=$3,summary=$4,evidence=COALESCE(evidence,'{}'::jsonb)||$5::jsonb
WHERE workspace_id=$1 AND id=$2`, who.workspace, receiptID, outcome, truncateUTF8Prefix(summary, 1600), evidence)
	if err != nil {
		apiError(w, err)
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'receipt.reconciled',$3)`,
		who.workspace, who.subject, receiptID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"receipt_id":      receiptID,
		"task_id":         taskID,
		"previous_status": curStatus,
		"status":          outcome,
	})
}

func (a *application) verifyTaskV3Outcome(ctx context.Context, t task, _ Bot, replyText string, toolCalls []providers.ToolCallEvent) taskVerification {
	rows, err := a.db.pool.Query(ctx, `
SELECT action,tool,status,summary,request_hash FROM bot_action_receipts
WHERE workspace_id=$1 AND task_id=$2 AND action<>'agent_report'
ORDER BY created_at ASC`, t.Workspace, t.ID)
	if err != nil {
		return taskVerification{Outcome: "unverified", Summary: "Não foi possível consultar os recibos de execução; conclusão não verificada."}
	}
	defer rows.Close()

	var totalReceipts, succeededReceipts, awaitingApproval, uncertainReceipts, failedReceipts, deniedReceipts int
	succeededHashes := map[string]bool{}
	var pendingHashes []struct{ status, hash, summary string }
	var failSummary string

	for rows.Next() {
		var actionName, tool, status, summary, reqHash string
		if rows.Scan(&actionName, &tool, &status, &summary, &reqHash) != nil {
			return taskVerification{Outcome: "unverified", Summary: "Recibos de execução inválidos; conclusão não verificada."}
		}
		totalReceipts++
		switch status {
		case "succeeded":
			succeededReceipts++
			if reqHash != "" {
				succeededHashes[reqHash] = true
			}
		case "approval_required":
			awaitingApproval++
		case "executing", "unknown":
			uncertainReceipts++
			pendingHashes = append(pendingHashes, struct{ status, hash, summary string }{status, reqHash, summary})
		case "denied":
			deniedReceipts++
			failSummary = summary
		case "failed":
			pendingHashes = append(pendingHashes, struct{ status, hash, summary string }{status, reqHash, summary})
		}
	}

	if err := rows.Err(); err != nil {
		return taskVerification{Outcome: "unverified", Summary: "Falha ao ler os recibos de execução; conclusão não verificada."}
	}

	for _, item := range pendingHashes {
		if item.hash != "" && succeededHashes[item.hash] {
			continue // Later attempt succeeded safely.
		}
		if item.status == "failed" {
			failedReceipts++
			if failSummary == "" {
				failSummary = item.summary
			}
		}
	}

	completedTools := 0
	for _, tc := range toolCalls {
		if tc.Status == "completed" {
			completedTools++
		}
	}

	if awaitingApproval > 0 {
		return taskVerification{Outcome: "waiting", Summary: "Aguardando aprovação humana para prosseguir."}
	}
	if uncertainReceipts > 0 {
		return taskVerification{Outcome: "unknown_outcome", Summary: "Ação externa em estado desconhecido; requer reconciliação antes de confirmar."}
	}
	if deniedReceipts > 0 {
		if succeededReceipts == 0 {
			return taskVerification{Outcome: "blocked", Summary: truncateUTF8Prefix("Ação bloqueada por política: "+failSummary, 500)}
		}
		return taskVerification{Outcome: "partial", Summary: truncateUTF8Prefix("Conclusão parcial: há ações bloqueadas por política ("+failSummary+").", 500)}
	}
	if failedReceipts > 0 && succeededReceipts == 0 && completedTools == 0 {
		return taskVerification{Outcome: "partial", Summary: truncateUTF8Prefix("Falha verificada na execução: "+failSummary, 500)}
	}
	if failedReceipts > 0 {
		return taskVerification{Outcome: "partial", Summary: truncateUTF8Prefix("Conclusão parcial: algumas ações falharam ("+failSummary+").", 500)}
	}

	// Unverified-claim check: if the task clearly asked for external/workspace action AND text claims completion
	// without a single verified action receipt or completed tool call, mark unverified instead of completed.
	if mutatingIntentRe.MatchString(t.Input) && claimCompleteRe.MatchString(replyText) && totalReceipts == 0 && completedTools == 0 {
		return taskVerification{
			Outcome: "unverified",
			Summary: "Conclusão declarada sem evidência verificável de execução (nenhum receipt ou ferramenta confirmada).",
		}
	}

	summary := truncateUTF8Prefix(strings.TrimSpace(replyText), 500)
	if summary == "" {
		summary = "Tarefa concluída com verificação."
	}
	return taskVerification{Outcome: "completed", Summary: summary}
}

// Decentralized Peer Delegation Engine (no mandatory global coordinator)

type peerDelegationView struct {
	ID             string   `json:"id"`
	RootID         string   `json:"root_id"`
	ChannelID      string   `json:"channel_id"`
	FromBotID      string   `json:"from_bot_id"`
	ToBotID        string   `json:"to_bot_id"`
	TaskID         string   `json:"task_id,omitempty"`
	Objective      string   `json:"objective"`
	IdempotencyKey string   `json:"idempotency_key"`
	DependsOn      []string `json:"depends_on"`
	Status         string   `json:"status"`
	ResultSummary  string   `json:"result_summary,omitempty"`
	ReviewStatus   string   `json:"review_status"`
}

func (a *application) createPeerDelegation(
	ctx context.Context,
	who actor,
	parentTask task,
	fromBot Bot,
	targetBot Bot,
	objective string,
	idempotencyKey string,
	dependsOn []string,
) (peerDelegationView, bool, error) {
	cleanObj := strings.TrimSpace(objective)
	if cleanObj == "" || targetBot.ID == "" {
		return peerDelegationView{}, false, errInvalid
	}
	rootID := strings.TrimSpace(parentTask.RootID)
	if rootID == "" {
		rootID = parentTask.ID
	}
	if rootID == "" {
		rootID = newID("root")
	}
	channelID := strings.TrimSpace(parentTask.Channel)
	if channelID == "" {
		channelID = targetBot.ID
	}
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		key = digest("peer-del\x00" + who.workspace + "\x00" + rootID + "\x00" + targetBot.ID + "\x00" + cleanObj)
	}

	// Idempotent deduplication check within the same root_id.
	var existing peerDelegationView
	var depsRaw []byte
	err := a.db.pool.QueryRow(ctx, `
SELECT id,root_id,channel_id,from_bot_id,to_bot_id,task_id,objective,idempotency_key,depends_on,status,result_summary,review_status
FROM bot_peer_delegations
WHERE workspace_id=$1 AND root_id=$2 AND idempotency_key=$3`, who.workspace, rootID, key).
		Scan(&existing.ID, &existing.RootID, &existing.ChannelID, &existing.FromBotID, &existing.ToBotID,
			&existing.TaskID, &existing.Objective, &existing.IdempotencyKey, &depsRaw, &existing.Status, &existing.ResultSummary, &existing.ReviewStatus)
	if err == nil {
		_ = json.Unmarshal(depsRaw, &existing.DependsOn)
		return existing, true, nil
	}

	depsReady := true
	var unmet []string
	var depSummaries []string
	for _, depID := range dependsOn {
		cleanDep := strings.TrimSpace(depID)
		if cleanDep == "" {
			continue
		}
		var depStatus, depSummary string
		dErr := a.db.pool.QueryRow(ctx, `
SELECT status,result_summary FROM bot_peer_delegations WHERE workspace_id=$1 AND (id=$2 OR (root_id=$3 AND idempotency_key=$2))`,
			who.workspace, cleanDep, rootID).Scan(&depStatus, &depSummary)
		if dErr != nil || depStatus != "completed" {
			depsReady = false
			unmet = append(unmet, cleanDep)
		} else if depSummary != "" {
			depSummaries = append(depSummaries, fmt.Sprintf("[%s]: %s", cleanDep, depSummary))
		}
	}

	id := newID("pdel")
	status := "waiting_deps"
	taskID := ""
	depsBytes, _ := json.Marshal(dependsOn)
	if len(depsBytes) == 0 || string(depsBytes) == "null" {
		depsBytes = []byte(`[]`)
	}

	if depsReady {
		prompt := cleanObj
		if len(depSummaries) > 0 {
			prompt = "Resultados das dependências anteriores:\n" + strings.Join(depSummaries, "\n") + "\n\nObjetivo:\n" + cleanObj
		}
		var opts enqueueOptions
		if parentTask.ID != "" {
			budget, _ := a.executionBudgetForTask(ctx, parentTask)
			opts = enqueueOptions{Delegation: &parentTask, Budget: &budget, ThreadID: parentTask.ThreadID}
		} else {
			opts = enqueueOptions{UserMessage: true}
		}
		ids, eErr := a.enqueueWithOptions(ctx, who, channelID, prompt, fromBot.ID, []Bot{targetBot}, rootID+":pdel:"+key, rootID, parentTask.Depth+1, opts)
		if eErr != nil {
			return peerDelegationView{}, false, eErr
		}
		if len(ids) > 0 {
			taskID = ids[0]
		}
		status = "queued"
	}

	_, err = a.db.pool.Exec(ctx, `
INSERT INTO bot_peer_delegations(workspace_id,id,root_id,channel_id,from_bot_id,to_bot_id,task_id,objective,idempotency_key,depends_on,status,review_status)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'pending')`,
		who.workspace, id, rootID, channelID, fromBot.ID, targetBot.ID, taskID, cleanObj, key, depsBytes, status)
	if err != nil {
		return peerDelegationView{}, false, err
	}
	_ = unmet
	return peerDelegationView{
		ID:             id,
		RootID:         rootID,
		ChannelID:      channelID,
		FromBotID:      fromBot.ID,
		ToBotID:        targetBot.ID,
		TaskID:         taskID,
		Objective:      cleanObj,
		IdempotencyKey: key,
		DependsOn:      dependsOn,
		Status:         status,
		ReviewStatus:   "pending",
	}, false, nil
}

func (a *application) advancePeerDelegations(ctx context.Context, ws, completedTaskID, outcome, summary string) {
	if completedTaskID == "" {
		return
	}
	nextStatus := "failed"
	if outcome == "completed" {
		nextStatus = "completed"
	}
	var rootID string
	err := a.db.pool.QueryRow(ctx, `
UPDATE bot_peer_delegations
SET status=$3,result_summary=$4,updated_at=now()
WHERE workspace_id=$1 AND task_id=$2
RETURNING root_id`, ws, completedTaskID, nextStatus, truncateUTF8Prefix(summary, 1500)).Scan(&rootID)
	if err != nil || rootID == "" || nextStatus != "completed" {
		return
	}

	// Collect all completed delegation statuses/summaries in rootID
	rows, err := a.db.pool.Query(ctx, `
SELECT id,idempotency_key,status,result_summary,channel_id,from_bot_id,to_bot_id,objective,depends_on
FROM bot_peer_delegations
WHERE workspace_id=$1 AND root_id=$2`, ws, rootID)
	if err != nil {
		return
	}
	type rowItem struct {
		id, key, status, summary, ch, from, to, obj string
		deps                                        []string
	}
	var all []rowItem
	completedSet := map[string]string{}
	for rows.Next() {
		var r rowItem
		var depsRaw []byte
		if rows.Scan(&r.id, &r.key, &r.status, &r.summary, &r.ch, &r.from, &r.to, &r.obj, &depsRaw) == nil {
			_ = json.Unmarshal(depsRaw, &r.deps)
			all = append(all, r)
			if r.status == "completed" {
				completedSet[r.id] = r.summary
				completedSet[r.key] = r.summary
			}
		}
	}
	rows.Close()

	bots, err := a.bots(ctx, ws)
	if err != nil {
		return
	}
	botByID := map[string]Bot{}
	for _, b := range bots {
		botByID[b.ID] = b
	}
	who := actor{workspace: ws, subject: localOperatorSubject, role: "owner"}

	for _, item := range all {
		if item.status != "waiting_deps" {
			continue
		}
		ready := true
		var depCtx []string
		for _, dep := range item.deps {
			sum, ok := completedSet[dep]
			if !ok {
				ready = false
				break
			}
			if sum != "" {
				depCtx = append(depCtx, fmt.Sprintf("[%s]: %s", dep, sum))
			}
		}
		if !ready {
			continue
		}
		targetBot, ok := botByID[item.to]
		if !ok || targetBot.Status != "active" {
			continue
		}
		prompt := item.obj
		if len(depCtx) > 0 {
			prompt = "Dependências concluídas:\n" + strings.Join(depCtx, "\n") + "\n\nObjetivo:\n" + item.obj
		}
		ids, eErr := a.enqueueWithOptions(ctx, who, item.ch, prompt, item.from, []Bot{targetBot}, rootID+":pdel:"+item.key, rootID, 1, enqueueOptions{UserMessage: false})
		if eErr == nil && len(ids) > 0 {
			_, _ = a.db.pool.Exec(ctx, `
UPDATE bot_peer_delegations SET status='queued',task_id=$3,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND status='waiting_deps'`, ws, item.id, ids[0])
		}
	}
}

func (a *application) listPeerDelegationsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rootID := strings.TrimSpace(r.URL.Query().Get("root_id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,root_id,channel_id,from_bot_id,to_bot_id,task_id,objective,idempotency_key,depends_on,status,result_summary,review_status
FROM bot_peer_delegations
WHERE workspace_id=$1 AND ($2='' OR root_id=$2)
ORDER BY created_at DESC LIMIT 100`, who.workspace, rootID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []peerDelegationView{}
	for rows.Next() {
		var d peerDelegationView
		var depsRaw []byte
		if rows.Scan(&d.ID, &d.RootID, &d.ChannelID, &d.FromBotID, &d.ToBotID, &d.TaskID, &d.Objective, &d.IdempotencyKey, &depsRaw, &d.Status, &d.ResultSummary, &d.ReviewStatus) == nil {
			_ = json.Unmarshal(depsRaw, &d.DependsOn)
			out = append(out, d)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"delegations": out})
}

func (a *application) planPeerDelegationsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		RootID    string `json:"root_id"`
		ChannelID string `json:"channel_id"`
		FromBotID string `json:"from_bot_id"`
		Steps     []struct {
			Key       string   `json:"key"`
			ToBot     string   `json:"to_bot"`
			Objective string   `json:"objective"`
			DependsOn []string `json:"depends_on"`
		} `json:"steps"`
	}
	if err := readBody(w, r, &in); err != nil || len(in.Steps) == 0 {
		apiError(w, errInvalid)
		return
	}
	bots, err := a.bots(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	rootID := strings.TrimSpace(in.RootID)
	if rootID == "" {
		rootID = newID("root")
	}
	ch := strings.TrimSpace(in.ChannelID)
	if ch == "" && len(bots) > 0 {
		ch = bots[0].ID
	}
	var fromBot Bot
	for _, b := range bots {
		if b.ID == strings.TrimSpace(in.FromBotID) {
			fromBot = b
			break
		}
	}
	if fromBot.ID == "" && len(bots) > 0 {
		fromBot = bots[0]
	}

	parent := task{Workspace: who.workspace, Channel: ch, RootID: rootID, Depth: 0}
	created := []peerDelegationView{}
	for idx, st := range in.Steps {
		target, rErr := resolveBotTargetV2(st.ToBot, bots, "")
		if rErr != nil {
			writeError(w, http.StatusBadRequest, "TARGET_BOT_NOT_FOUND", "Agente não encontrado: "+st.ToBot)
			return
		}
		key := strings.TrimSpace(st.Key)
		if key == "" {
			key = fmt.Sprintf("step_%d_%s", idx+1, target.ID)
		}
		del, _, dErr := a.createPeerDelegation(r.Context(), who, parent, fromBot, target, st.Objective, key, st.DependsOn)
		if dErr != nil {
			apiError(w, dErr)
			return
		}
		created = append(created, del)
	}
	writeJSON(w, http.StatusOK, map[string]any{"root_id": rootID, "delegations": created})
}

func (a *application) reviewPeerDelegationHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Status string `json:"status"` // approved | changes_requested
		Note   string `json:"note"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.Status != "approved" && in.Status != "changes_requested" {
		writeError(w, http.StatusBadRequest, "INVALID_REVIEW_STATUS", "status deve ser approved ou changes_requested.")
		return
	}
	tag, err := a.db.pool.Exec(r.Context(), `
UPDATE bot_peer_delegations
SET review_status=$3,result_summary=CASE WHEN $4<>'' THEN result_summary||E'\n[Review]: '||$4 ELSE result_summary END,updated_at=now()
WHERE workspace_id=$1 AND id=$2`, who.workspace, id, in.Status, strings.TrimSpace(in.Note))
	if err != nil {
		apiError(w, err)
		return
	}
	if tag.RowsAffected() == 0 && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "DELEGATION_NOT_FOUND", "Delegação não encontrada.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "review_status": in.Status})
}
