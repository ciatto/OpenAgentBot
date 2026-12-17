package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"github.com/ciatto/OpenAgentBot/internal/providers"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func normalizeThreadID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "main"
	}
	return id
}

func runtimeSessionKey(ws, botID, channelID, threadID string) string {
	return ws + ":" + botID + ":" + channelID + ":" + normalizeThreadID(threadID)
}

func (a *application) executeTaskV3(ctx context.Context, t task, bot Bot) (taskVerification, error) {
	var verification taskVerification

	session, err := a.db.open(t.Session, t.Workspace+":"+t.ID)
	if err != nil {
		return verification, err
	}
	who, err := a.actorForWorkspaceSession(ctx, session, t.Workspace)
	if err != nil {
		if errors.Is(err, errWorkspaceAccess) {
			return verification, errInvalid
		}
		return verification, err
	}

	threadID := normalizeThreadID(t.ThreadID)
	sessionKey := runtimeSessionKey(t.Workspace, bot.ID, t.Channel, threadID)

	workDir := strings.TrimSpace(bot.WorkspaceDir)
	if workDir == "" {
		workDir = filepath.Join(a.cfg.dataDir, "workspaces", t.Workspace, bot.ID)
	}
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return verification, err
	}

	allBots, _ := a.bots(ctx, t.Workspace)
	_, sharedGroupCtx, _ := a.channel(ctx, t.Workspace, t.Channel)
	workMem, _ := a.workContextRelevantForTask(ctx, t.Workspace, bot.ID, t.Input, t.ID)

	a.syncAgentWorkspaceFiles(workDir, bot, sharedGroupCtx, workMem)

	// Load prior session state to detect reloads or provider switches.
	var prevNativeID, prevProviderID string
	_ = a.db.pool.QueryRow(ctx, `
SELECT native_session_id, provider_id FROM bot_provider_sessions
WHERE workspace_id=$1 AND bot_id=$2 AND channel_id=$3 AND thread_id=$4 AND active=true`,
		t.Workspace, bot.ID, t.Channel, threadID).Scan(&prevNativeID, &prevProviderID)

	prompt := t.Input
	nativeSessionID := prevNativeID
	if prevProviderID != "" && prevProviderID != bot.ProviderID {
		// Provider changed: clear old provider's native session ID and inject bounded handoff.
		nativeSessionID = ""
		if handoff := a.buildThreadHandoff(ctx, t.Workspace, t.Channel, threadID); handoff != "" {
			prompt = handoff + "\n\n---\n\nNova mensagem:\n" + prompt
		}
	}

	// Build LocalMcpBridge session with direct tools + deferred plugins/builtin tools.
	var quietMu sync.Mutex
	isQuiet := false
	isChannel := strings.HasPrefix(t.Channel, "group_")
	isRoutine := strings.Contains(t.Input, "[ROTINA]") || strings.HasPrefix(t.RootID, "sched_")

	var bridgeSess *mcpbridge.Session
	if a.mcpBridge != nil {
		specs := a.buildBridgeTools(ctx, who, t, bot, allBots, workDir, isChannel, &quietMu, &isQuiet)
		opts := mcpbridge.SessionOptions{SessionName: "ciatto", Tools: specs}
		if a.cfg.mode == "local" {
			bridgeSess, err = a.boundVision.CreateTaskSession(a.mcpBridge, opts, visionTaskBinding(who, t))
		} else {
			bridgeSess, err = a.mcpBridge.CreateSession(opts)
		}
		if err != nil {
			return verification, err
		}
		defer bridgeSess.Close()

		// Each task has a newly generated MCP bearer token. Loading a prior
		// provider-native session could resurrect a revoked MCP connection,
		// even if the new server descriptor is presented to session/load.
		// Start an isolated native session and preserve conversational
		// continuity with a bounded, tenant/thread-scoped DB handoff.
		nativeSessionID = ""
		if handoff := a.buildThreadHandoffExcludingTask(ctx, t.Workspace, t.Channel, threadID, t.ID); handoff != "" {
			prompt = handoff + "\n\n---\n\nNova mensagem:\n" + t.Input
		} else {
			prompt = t.Input
		}
	}

	var mcpSpecs []providers.MCPServerSpec
	if bridgeSess != nil {
		mcpSpecs = append(mcpSpecs, providers.MCPServerSpec{
			Name:        bridgeSess.Name,
			URL:         bridgeSess.URL,
			BearerToken: bridgeSess.Token,
		})
	}

	allAcctsCfg, _, _ := a.loadProviderAccounts(ctx, t.Workspace, "")
	providerPlan := planRuntimeV3Provider(bot, allAcctsCfg)
	provID, acctID := providerPlan.Primary.ProviderID, providerPlan.Primary.AccountID
	allAcctsMap := providerPlan.AllAccounts
	autonomy := providerPlan.Autonomy

	// Workspace knowledge uses local retrieval for every authorized member and adds metered neural fusion only for owner tasks when vectors are available.
	knowledgeData := a.taskKnowledgeGroundingForActor(ctx, who, bot.ID, t.Input)

	turnReq := providers.TurnRequest{
		SessionKey:      sessionKey,
		WorkspaceID:     t.Workspace,
		BotID:           bot.ID,
		ChannelID:       t.Channel,
		ThreadID:        threadID,
		NativeSessionID: nativeSessionID,
		ReloadedSession: nativeSessionID != "",
		Prompt:          prompt,
		SystemPrompt:    buildBotSystemPrompt(bot, sharedGroupCtx, workMem) + knowledgeData,
		WorkDir:         workDir,
		Model:           bot.ModelID,
		Effort:          bot.ReasoningEffort,
		AutonomyMode:    autonomy,
		MCPServers:      mcpSpecs,
		IsRoutine:       isRoutine,
		IsChannel:       isChannel,
	}

	turnReq.SystemPrompt += ownerAdminGuidance(who, t, bot)

	visibleReply := a.taskReplyVisible(ctx, t)
	msg := Message{
		ID:       newID("msg"),
		Channel:  t.Channel,
		ThreadID: threadID,
		SenderID: bot.ID,
		Name:     bot.Name,
		Role:     "bot",
		Status:   "streaming",
		TaskID:   t.ID,
		At:       time.Now().UTC(),
	}
	if visibleReply {
		if err = a.persistMessageV3(ctx, t, &msg); err != nil {
			return verification, err
		}
	}

	// Accumulate provider events independently of message persistence.
	stream := newRuntimeV3Stream()
	applyEvent := stream.apply
	snapshotMsg := func(finalStatus string) {
		stream.snapshot(&msg, finalStatus)
		if visibleReply {
			_ = a.persistMessageV3(ctx, t, &msg)
		}
	}

	stopFlush := make(chan struct{})
	var flushWG sync.WaitGroup
	flushWG.Add(1)
	go func() {
		defer flushWG.Done()
		tk := time.NewTicker(150 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stopFlush:
				return
			case <-tk.C:
				if stream.hasDirty() {
					snapshotMsg("streaming")
				}
			}
		}
	}()

	start := time.Now()
	execOut, runErr := a.runRuntimeV3Provider(ctx, t, bot, sessionKey, providerPlan, turnReq, applyEvent)

	// Tear down the provider-side MCP transport before the one-task bearer
	// is revoked. This also prevents idle ACP sessions holding dead tokens.
	if bridgeSess != nil && a.providers != nil {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		_ = a.providers.CloseSession(cleanupCtx, sessionKey)
		cleanupCancel()
	}

	close(stopFlush)
	flushWG.Wait()

	if runErr != nil {
		empty := stream.empty()
		if empty && msg.Seq > 0 {
			_, _ = a.db.pool.Exec(ctx, `DELETE FROM bot_messages WHERE workspace_id=$1 AND id=$2`, t.Workspace, msg.ID)
			a.eventStreams.notify(t.Workspace)
		} else {
			snapshotMsg("error")
		}
		a.recordProviderTelemetry(ctx, t, execOut.UsedTarget.ProviderID, execOut.UsedTarget.ModelID, time.Since(start), execOut.Result, false)
		return taskVerification{Outcome: "failed", Summary: runErr.Error()}, runErr
	}

	finalTools, lastCtxUsage := stream.finalize(execOut.Result)

	quietMu.Lock()
	quiet := isQuiet || strings.TrimSpace(execOut.Result.Text) == "[[no-update]]" || strings.TrimSpace(execOut.Result.Text) == "[SILENT]"
	quietMu.Unlock()
	msg.Quiet = quiet
	if execOut.FailoverFrom != nil {
		metaBytes, _ := json.Marshal(map[string]any{
			"failover_from": execOut.FailoverFrom,
			"used_target":   execOut.UsedTarget,
		})
		msg.Metadata = metaBytes
	}

	snapshotMsg("complete")

	// Persist provider session + context occupancy.
	usedCtx := int64(0)
	winCtx := int64(0)
	var ctxBreakdown json.RawMessage = json.RawMessage(`{}`)
	if lastCtxUsage != nil {
		usedCtx = lastCtxUsage.UsedTokens
		winCtx = lastCtxUsage.WindowTokens
		if len(lastCtxUsage.Categories) > 0 {
			ctxBreakdown, _ = json.Marshal(lastCtxUsage.Categories)
		}
	}
	usedProv := execOut.UsedTarget.ProviderID
	if usedProv == "" {
		usedProv = provID
	}
	usedAcct := execOut.UsedTarget.AccountID
	if usedAcct == "" {
		usedAcct = acctID
	}
	usedModel := execOut.UsedTarget.ModelID
	if usedModel == "" {
		usedModel = execOut.Result.Model
	}
	_, _ = a.db.pool.Exec(ctx, `
INSERT INTO bot_provider_sessions(workspace_id,bot_id,channel_id,thread_id,provider_id,account_id,native_session_id,model_id,reasoning_effort,context_used_tokens,context_window_tokens,context_breakdown,active)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,true)
ON CONFLICT(workspace_id,bot_id,channel_id,thread_id) DO UPDATE SET
 provider_id=EXCLUDED.provider_id,
 account_id=EXCLUDED.account_id,
 native_session_id=CASE WHEN $13::boolean THEN '' WHEN EXCLUDED.native_session_id<>'' THEN EXCLUDED.native_session_id ELSE bot_provider_sessions.native_session_id END,
 model_id=EXCLUDED.model_id,
 reasoning_effort=EXCLUDED.reasoning_effort,
 context_used_tokens=EXCLUDED.context_used_tokens,
 context_window_tokens=EXCLUDED.context_window_tokens,
 context_breakdown=EXCLUDED.context_breakdown,
 active=true,
 updated_at=now()`,
		t.Workspace, bot.ID, t.Channel, threadID, usedProv, usedAcct, execOut.Result.NativeSessionID, usedModel, bot.ReasoningEffort, usedCtx, winCtx, ctxBreakdown, bridgeSess != nil)

	a.recordProviderTelemetry(ctx, t, usedProv, usedModel, time.Since(start), execOut.Result, true)

	// Auto-compact if >=80% context window occupied.
	if bridgeSess == nil && winCtx > 0 && usedCtx*100 >= winCtx*80 && a.providers != nil {
		go func(acctCfg providers.AccountConfig, sid string) {
			cctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, _ = a.providers.Compact(cctx, acctCfg, sessionKey, sid, workDir)
		}(allAcctsMap[usedProv+"\x00"+usedAcct], execOut.Result.NativeSessionID)
	}

	// Trigger background memory review + skill suggestions every N turns.
	a.maybeScheduleMemoryReview(t, bot, threadID)

	// Drain next queued FIFO message if any.
	go a.drainNextQueuedMessage(who, bot.ID, t.Channel, threadID)

	verified := a.verifyTaskV3Outcome(ctx, t, bot, msg.Content, finalTools)
	a.advancePeerDelegations(ctx, t.Workspace, t.ID, verified.Outcome, verified.Summary)
	if verified.Outcome == "completed" {
		_ = a.deliverSuccessfulHandoff(ctx, who, t, bot, allBots, msg.Content, verified)
	} else {
		_ = a.deliverFailureHandoff(ctx, t, verified.Outcome, verified.Summary, "EXECUTION_"+strings.ToUpper(verified.Outcome))
	}
	return verified, nil
}

func (a *application) recordProviderTelemetry(ctx context.Context, t task, prov, model string, dur time.Duration, res providers.TurnResult, ok bool) {
	costMicros := int64(res.Usage.CostUSD * 1_000_000)
	// A failed or timed-out provider turn still consumes quota and requires a
	// durable audit observation. Detach only this bounded telemetry write,
	// never a tool invocation or the provider request itself.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	a.recordAIRun(recordCtx, t, "turn", model, model, prov, "", "", dur, 0, len(res.Text),
		res.Usage.InputTokens, res.Usage.InputTokens, res.Usage.CachedInputTokens, res.Usage.CacheCreationInput, res.Usage.OutputTokens,
		costMicros, costMicros > 0, ok)
}

func (a *application) persistMessageV3(ctx context.Context, t task, m *Message) error {
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status string
	var rev int64
	if err := tx.QueryRow(ctx, `SELECT status,revision FROM bot_tasks WHERE workspace_id=$1 AND id=$2 AND lease_until>now() FOR UPDATE`, t.Workspace, t.ID).Scan(&status, &rev); err != nil || status != "running" || rev != t.Revision {
		return errConflict
	}
	if len(m.ToolCalls) == 0 {
		m.ToolCalls = json.RawMessage(`[]`)
	}
	if len(m.Attachments) == 0 {
		m.Attachments = json.RawMessage(`[]`)
	}
	if len(m.Reactions) == 0 {
		m.Reactions = json.RawMessage(`[]`)
	}
	if len(m.Metadata) == 0 {
		m.Metadata = json.RawMessage(`{}`)
	}
	if m.Seq == 0 {
		err = tx.QueryRow(ctx, `
INSERT INTO bot_messages(id,workspace_id,channel_id,thread_id,sender_id,sender_name,role,content,thinking,tool_calls,attachments,reactions,reply_to_id,quiet,metadata,status,task_id,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING seq`,
			m.ID, t.Workspace, m.Channel, normalizeThreadID(m.ThreadID), m.SenderID, m.Name, m.Role,
			m.Content, m.Thinking, m.ToolCalls, m.Attachments, m.Reactions, m.ReplyToID, m.Quiet, m.Metadata,
			m.Status, t.ID, m.At).Scan(&m.Seq)
	} else {
		_, err = tx.Exec(ctx, `
UPDATE bot_messages
SET content=$3,thinking=$4,tool_calls=$5,attachments=$6,quiet=$7,metadata=$8,status=$9
WHERE workspace_id=$1 AND id=$2`,
			t.Workspace, m.ID, m.Content, m.Thinking, m.ToolCalls, m.Attachments, m.Quiet, m.Metadata, m.Status)
	}
	if err != nil {
		return err
	}
	if err = emit(ctx, tx, t.Workspace, m.Channel, "message", m); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	a.eventStreams.notify(t.Workspace)
	return nil
}

func (a *application) syncAgentWorkspaceFiles(workDir string, bot Bot, sharedGroupCtx, workMem string) {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s (@%s)\n\n", bot.Name, bot.Nickname)
	if bot.Role != "" {
		fmt.Fprintf(&b, "**Função:** %s\n\n", bot.Role)
	}
	if len(bot.Capabilities) > 0 {
		fmt.Fprintf(&b, "**Competências:** %s\n\n", strings.Join(bot.Capabilities, ", "))
	}
	if len(bot.Responsibilities) > 0 {
		b.WriteString("**Responsabilidades:**\n")
		for _, r := range bot.Responsibilities {
			b.WriteString("- " + r + "\n")
		}
		b.WriteString("\n")
	}
	if strings.TrimSpace(bot.Instructions) != "" {
		b.WriteString("## Instruções\n\n" + strings.TrimSpace(bot.Instructions) + "\n\n")
	}
	if strings.TrimSpace(bot.Memory) != "" {
		b.WriteString("## Memória Privada\n\n" + strings.TrimSpace(bot.Memory) + "\n\n")
	}
	if strings.TrimSpace(sharedGroupCtx) != "" {
		b.WriteString("## Contexto da Equipe\n\n" + strings.TrimSpace(sharedGroupCtx) + "\n\n")
	}
	if strings.TrimSpace(workMem) != "" {
		b.WriteString("## Memória de Trabalho & Skills Ativas\n\n" + strings.TrimSpace(workMem) + "\n")
	}
	_ = os.WriteFile(filepath.Join(workDir, "AGENTS.md"), []byte(b.String()), 0644)
}

func buildBotSystemPrompt(bot Bot, sharedGroupCtx, workMem string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Você é %s (@%s), um agente persistente do Ciatto Bot.\n", bot.Name, bot.Nickname)
	if bot.Role != "" {
		fmt.Fprintf(&b, "Função: %s.\n", bot.Role)
	}
	if strings.TrimSpace(bot.Instructions) != "" {
		b.WriteString("Instruções:\n" + strings.TrimSpace(bot.Instructions) + "\n")
	}
	if p := personalityPrompt(bot); p != "" {
		b.WriteString(p + "\n")
	}
	if strings.TrimSpace(sharedGroupCtx) != "" {
		b.WriteString("Contexto compartilhado:\n" + strings.TrimSpace(sharedGroupCtx) + "\n")
	}
	if strings.TrimSpace(workMem) != "" {
		b.WriteString("Memórias e skills relevantes:\n" + strings.TrimSpace(workMem) + "\n")
	}
	b.WriteString("Colabore diretamente com qualquer agente especialista sem depender de coordenador intermediário usando `send_message`, `delegate_parallel` (com `depends_on` para pipelines) e `review_delegation`. Use também `list_agents`, `remember`, `search_memories`, `tool_search` e `tool_call`. Nunca declare conclusão de ação mutável sem receipt ou retorno confirmado de ferramenta.")
	b.WriteString("\n" + nativeVisualResponseGuide)
	return b.String()
}

func (a *application) buildThreadHandoff(ctx context.Context, ws, channel, threadID string) string {
	return a.buildThreadHandoffExcludingTask(ctx, ws, channel, threadID, "")
}

// Exclude the current user message, which the provider receives separately,
// and never mix a different workspace/channel/thread into the handoff.
func (a *application) buildThreadHandoffExcludingTask(ctx context.Context, ws, channel, threadID, currentTaskID string) string {
	rows, err := a.db.pool.Query(ctx, `
SELECT sender_name,role,content FROM bot_messages
WHERE workspace_id=$1 AND channel_id=$2 AND thread_id=$3
AND deleted_at IS NULL AND content<>''
AND ($4='' OR COALESCE(task_id,'')<>$4)
ORDER BY seq DESC LIMIT 20`, ws, channel, threadID, currentTaskID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var lines []string
	total := 0
	for rows.Next() {
		var name, role, content string
		if rows.Scan(&name, &role, &content) == nil {
			line := fmt.Sprintf("[%s (%s)]: %s", name, role, content)
			if total+len(line) > 20000 {
				break
			}
			total += len(line)
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	// Reverse to chronological
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return "HISTÓRICO RECENTE DA CONVERSA (handoff de continuidade):\n" + strings.Join(lines, "\n")
}

func (a *application) buildBridgeTools(
	ctx context.Context,
	who actor,
	t task,
	bot Bot,
	allBots []Bot,
	workDir string,
	isChannel bool,
	quietMu *sync.Mutex,
	isQuiet *bool,
) []mcpbridge.ToolSpec {
	var specs []mcpbridge.ToolSpec
	specs = append(specs, a.bridgeDirectTools(who, t, bot, workDir, isChannel, quietMu, isQuiet)...)
	specs = append(specs, a.bridgeGrantedTools(ctx, who, t, bot)...)
	specs = append(specs, a.bridgeBrowserTools(who, bot, workDir)...)
	specs = append(specs, a.bridgeWorkspaceTools(who, bot)...)
	specs = append(specs, a.bridgeComputerTools(t, bot)...)
	return specs
}

func sanitizeNamespace(name, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '-' {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" {
		return fallback
	}
	return res
}

func (a *application) maybeScheduleMemoryReview(t task, bot Bot, threadID string) {
	settings := a.loadWorkspaceSettings(context.Background(), t.Workspace)
	interval := settings.MemoryReviewInterval
	if interval <= 0 {
		return
	}
	var turnCount int
	if err := a.db.pool.QueryRow(context.Background(), `
SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND channel_id=$2 AND thread_id=$3 AND role='bot' AND status='complete'`,
		t.Workspace, t.Channel, threadID).Scan(&turnCount); err != nil || turnCount == 0 || turnCount%interval != 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		handoff := a.buildThreadHandoff(ctx, t.Workspace, t.Channel, threadID)
		if handoff == "" || a.providers == nil || bot.ProviderID == "" || bot.ProviderID == providers.ProviderCiattoAI {
			return
		}
		reviewPrompt := "Revise o trecho da conversa abaixo e extraia apenas memórias realmente duráveis (decisões, preferências, contexto contínuo) e, se houver um fluxo repetível útil, uma sugestão de skill. Responda apenas JSON válido:\n" +
			`{"memories":[{"title":"...","content":"...","kind":"decision|project|note"}],"skill_suggestion":{"name":"...","description":"...","procedure":"..."}}` +
			"\nSe não houver nada novo, responda {\"memories\":[]}.\n\n" + truncateUTF8Prefix(handoff, 12000)

		acct, _ := a.findAccountConfig(ctx, t.Workspace, bot.ProviderID, bot.ProviderAccountID)
		out, err := a.providers.RunTurnWithFailover(ctx, providers.TurnExecutionInput{
			Primary:  providers.ProviderTarget{ProviderID: bot.ProviderID, AccountID: bot.ProviderAccountID, ModelID: bot.ModelID},
			Accounts: []providers.AccountConfig{acct},
			Request: providers.TurnRequest{
				SessionKey:   "mem_review_" + newID("mr"),
				WorkspaceID:  t.Workspace,
				BotID:        bot.ID,
				WorkDir:      os.TempDir(),
				Prompt:       reviewPrompt,
				AutonomyMode: providers.AutonomyAutonomous,
			},
		}, nil)
		if err != nil {
			log.Printf("background memory review failed: %v", err)
			return
		}
		cleaned := trimModelJSONV2(out.Result.Text)
		if start := strings.IndexByte(cleaned, '{'); start >= 0 {
			if end := strings.LastIndexByte(cleaned, '}'); end > start {
				cleaned = cleaned[start : end+1]
			}
		}
		var parsed struct {
			Memories []struct {
				Title   string `json:"title"`
				Content string `json:"content"`
				Kind    string `json:"kind"`
			} `json:"memories"`
			SkillSuggestion *struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Procedure   string `json:"procedure"`
			} `json:"skill_suggestion"`
		}
		if json.Unmarshal([]byte(cleaned), &parsed) != nil {
			return
		}
		who := actor{workspace: t.Workspace, subject: bot.ID, role: "owner"}
		savedCount := 0
		for _, m := range parsed.Memories {
			if strings.TrimSpace(m.Title) == "" || strings.TrimSpace(m.Content) == "" {
				continue
			}
			kind := m.Kind
			if !validMemoryKind(kind) {
				kind = "note"
			}
			if _, sErr := a.saveMemoryItem(ctx, who, MemoryItem{BotID: bot.ID, Kind: kind, Title: m.Title, Content: m.Content, Status: "open"}, t); sErr == nil {
				savedCount++
			}
		}
		if parsed.SkillSuggestion != nil && strings.TrimSpace(parsed.SkillSuggestion.Name) != "" && strings.TrimSpace(parsed.SkillSuggestion.Procedure) != "" {
			meta, _ := json.Marshal(map[string]any{"skill_suggestion": parsed.SkillSuggestion, "memories_saved": savedCount})
			msg := Message{
				ID: newID("msg"), Channel: t.Channel, ThreadID: threadID, SenderID: bot.ID, Name: bot.Name, Role: "bot",
				Content:  fmt.Sprintf("Sugestão de Skill identificada: **%s** — %s", parsed.SkillSuggestion.Name, parsed.SkillSuggestion.Description),
				Status:   "complete",
				Metadata: meta,
				At:       time.Now().UTC(),
			}
			_ = a.persistStandaloneMessage(ctx, t.Workspace, &msg)
		}
	}()
}

func (a *application) drainNextQueuedMessage(who actor, botID, channelID, threadID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)

	var qid, content string
	err = tx.QueryRow(ctx, `
SELECT id,content FROM bot_message_queue
WHERE workspace_id=$1 AND bot_id=$2 AND channel_id=$3 AND thread_id=$4 AND status='queued'
ORDER BY position ASC FOR UPDATE SKIP LOCKED LIMIT 1`,
		who.workspace, botID, channelID, threadID).Scan(&qid, &content)
	if err != nil {
		return
	}
	var target Bot
	bots, bErr := a.bots(ctx, who.workspace)
	if bErr != nil {
		return
	}
	for _, b := range bots {
		if b.ID == botID && b.Status == "active" {
			target = b
			break
		}
	}
	if target.ID == "" {
		return
	}
	ids, err := a.enqueueTxWithOptions(ctx, tx, who, channelID, content, "", []Bot{target}, "queue-"+qid, "", 0, enqueueOptions{ThreadID: threadID})
	if err != nil || len(ids) == 0 {
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE bot_message_queue SET status='dispatched',task_id=$3 WHERE workspace_id=$1 AND id=$2`, who.workspace, qid, ids[0]); err != nil {
		return
	}
	if tx.Commit(ctx) == nil {
		a.eventStreams.notify(who.workspace)
	}
}
