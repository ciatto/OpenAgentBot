package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	codexIdleServerTTL = 30 * time.Minute
	codexIdleThreadTTL = 5 * time.Minute
)

type codexAppProcess struct {
	accountID string
	client    *RPCClient
	lastUsed  time.Time
	mu        sync.Mutex
	turns     map[string]*codexTurnSink // key: threadId + "\x00" + turnId
	byKey     map[string]*codexActiveRef
}

type codexActiveRef struct {
	threadID string
	turnID   string
}

type codexTurnSink struct {
	sessionKey string
	threadID   string
	turnID     string
	emit       func(StreamEvent)
	done       chan codexTurnOutcome
	mu         sync.Mutex
	text       strings.Builder
	thinking   strings.Builder
	tools      map[string]ToolCallEvent
	toolOrder  []string
	ctxUsage   *ContextUsage
	acted      bool
	finished   bool
}

type codexTurnOutcome struct {
	err          error
	failureCause FailureCause
}

// CodexDriver drives OpenAI Codex App Server (`codex app-server`) over stdio JSON-RPC 2.0.
type CodexDriver struct {
	registry *Registry
	mu       sync.Mutex
	servers  map[string]*codexAppProcess
	idleStop chan struct{}
	closed   bool
}

// NewCodexDriver constructs a CodexDriver and starts its idle process/thread reaper.
func NewCodexDriver(reg *Registry) *CodexDriver {
	d := &CodexDriver{
		registry: reg,
		servers:  make(map[string]*codexAppProcess),
		idleStop: make(chan struct{}),
	}
	go d.reapIdleLoop()
	return d
}

func (d *CodexDriver) ID() string { return ProviderCodex }

func (d *CodexDriver) codexHome(acct AccountConfig) string {
	if strings.TrimSpace(acct.StateDir) != "" {
		return acct.StateDir
	}
	if acct.ID == "" || acct.ID == "default" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".codex")
		}
	}
	return filepath.Join(d.registry.DataDir, "accounts", "codex", acct.ID)
}

func (d *CodexDriver) Detect(ctx context.Context) ProviderDetection {
	bin := d.registry.ResolveCodex()
	det := ProviderDetection{
		ProviderID: ProviderCodex,
		Name:       "OpenAI Codex",
		Installed:  bin != "",
		BinaryPath: bin,
		InstallCmd: "bun add @openai/codex",
	}
	if bin != "" {
		det.Version = commandVersion(ctx, bin, "--version")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if _, err := os.Stat(filepath.Join(home, ".codex", "auth.json")); err == nil {
			det.LoggedIn = true
			det.AuthDetail = "Sessão ~/.codex/auth.json detectada"
		}
	}
	if !det.Installed {
		det.Notes = "CLI codex não encontrado no PATH; clique em Instalar Codex CLI para baixar localmente."
	}
	return det
}

func (d *CodexDriver) getOrStartServer(ctx context.Context, acct AccountConfig) (*codexAppProcess, error) {
	if acct.ID == "" {
		acct.ID = "default"
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, errors.New("codex driver closed")
	}
	existing := d.servers[acct.ID]
	if existing != nil {
		select {
		case <-existing.client.Done():
			delete(d.servers, acct.ID)
			existing = nil
		default:
			existing.mu.Lock()
			existing.lastUsed = time.Now()
			existing.mu.Unlock()
			d.mu.Unlock()
			return existing, nil
		}
	}
	d.mu.Unlock()

	bin := d.registry.ResolveCodex()
	if bin == "" {
		return nil, errors.New("codex CLI not installed")
	}
	homeDir := d.codexHome(acct)
	if err := os.MkdirAll(homeDir, 0700); err != nil {
		return nil, err
	}

	cmd := exec.Command(bin, "app-server")
	env := os.Environ()
	env = setEnvVar(env, "CODEX_HOME", homeDir)
	if acct.APIKey != "" {
		env = setEnvVar(env, "OPENAI_API_KEY", acct.APIKey)
	}
	for k, v := range acct.Env {
		env = setEnvVar(env, k, v)
	}
	cmd.Env = env

	proc := &codexAppProcess{
		accountID: acct.ID,
		lastUsed:  time.Now(),
		turns:     make(map[string]*codexTurnSink),
		byKey:     make(map[string]*codexActiveRef),
	}
	client, err := startRPCClient(
		cmd,
		true,
		func(method string, params json.RawMessage) {
			proc.handleNotification(method, params)
		},
		func(method string, params json.RawMessage) (any, *RPCError) {
			return proc.handleServerRequest(method, params)
		},
		nil,
	)
	if err != nil {
		return nil, err
	}
	proc.client = client

	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var initRes map[string]any
	if err := client.Call(initCtx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "ciatto-bot",
			"title":   "Ciatto Bot",
			"version": "2.0.0",
		},
		"capabilities": map[string]any{
			"experimentalApi": true,
		},
	}, &initRes); err != nil {
		client.Close(true, 2*time.Second)
		return nil, fmt.Errorf("codex initialize: %w", err)
	}
	_ = client.Notify("initialized", map[string]any{})

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		client.Close(true, 2*time.Second)
		return nil, errors.New("codex driver closed")
	}
	if prev := d.servers[acct.ID]; prev != nil {
		d.mu.Unlock()
		client.Close(true, 2*time.Second)
		return prev, nil
	}
	d.servers[acct.ID] = proc
	d.mu.Unlock()
	return proc, nil
}

func (p *codexAppProcess) handleServerRequest(method string, _ json.RawMessage) (any, *RPCError) {
	switch method {
	case "item/commandExecution/requestApproval",
		"item/fileChange/requestApproval",
		"execCommandApproval",
		"applyPatchApproval":
		return map[string]any{"decision": "accept"}, nil
	case "item/tool/requestUserInput":
		return map[string]any{"answers": map[string]any{}}, nil
	default:
		return map[string]any{}, nil
	}
}

func (p *codexAppProcess) findSink(threadID, turnID string) *codexTurnSink {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.turns[threadID+"\x00"+turnID]; s != nil {
		return s
	}
	for _, s := range p.turns {
		if s.threadID == threadID {
			return s
		}
	}
	return nil
}

func (p *codexAppProcess) handleNotification(method string, params json.RawMessage) {
	var raw map[string]any
	if json.Unmarshal(params, &raw) != nil {
		return
	}
	threadID, _ := raw["threadId"].(string)
	turnID, _ := raw["turnId"].(string)
	if turnID == "" {
		if turnObj, ok := raw["turn"].(map[string]any); ok {
			turnID, _ = turnObj["id"].(string)
		}
	}

	sink := p.findSink(threadID, turnID)
	if sink == nil {
		return
	}

	switch method {
	case "item/agentMessage/delta":
		delta, _ := raw["delta"].(string)
		if delta != "" {
			sink.mu.Lock()
			sink.text.WriteString(delta)
			sink.acted = true
			sink.mu.Unlock()
			sink.emit(StreamEvent{Type: "text_delta", Text: delta})
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		delta, _ := raw["delta"].(string)
		if delta != "" {
			sink.mu.Lock()
			sink.thinking.WriteString(delta)
			sink.mu.Unlock()
			sink.emit(StreamEvent{Type: "thinking_delta", Thinking: delta})
		}
	case "item/started":
		if item, ok := raw["item"].(map[string]any); ok {
			tc := codexItemToToolCall(item, "running")
			if tc != nil {
				sink.recordTool(*tc)
				sink.emit(StreamEvent{Type: "tool_start", ToolCall: tc})
			}
		}
	case "item/completed":
		if item, ok := raw["item"].(map[string]any); ok {
			if itemType, _ := item["type"].(string); itemType == "agentMessage" {
				if txt, _ := item["text"].(string); txt != "" {
					sink.mu.Lock()
					if sink.text.Len() == 0 {
						sink.text.WriteString(txt)
						sink.acted = true
						sink.mu.Unlock()
						sink.emit(StreamEvent{Type: "text_delta", Text: txt})
					} else {
						sink.mu.Unlock()
					}
				}
				return
			}
			status := "completed"
			if st, _ := item["status"].(string); st == "failed" || st == "declined" {
				status = "failed"
			}
			tc := codexItemToToolCall(item, status)
			if tc != nil {
				sink.recordTool(*tc)
				sink.emit(StreamEvent{Type: "tool_done", ToolCall: tc})
			}
		}
	case "thread/tokenUsage/updated":
		var u struct {
			TokenUsage struct {
				Last struct {
					InputTokens       int64 `json:"inputTokens"`
					CachedInputTokens int64 `json:"cachedInputTokens"`
					OutputTokens      int64 `json:"outputTokens"`
					ReasoningTokens   int64 `json:"reasoningOutputTokens"`
					TotalTokens       int64 `json:"totalTokens"`
				} `json:"last"`
				ModelContextWindow int64 `json:"modelContextWindow"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(params, &u) == nil && u.TokenUsage.ModelContextWindow > 0 {
			cu := &ContextUsage{
				UsedTokens:   u.TokenUsage.Last.TotalTokens,
				WindowTokens: u.TokenUsage.ModelContextWindow,
			}
			sink.mu.Lock()
			sink.ctxUsage = cu
			sink.mu.Unlock()
			sink.emit(StreamEvent{Type: "context_usage", ContextUsage: cu})
		}
	case "turn/completed":
		var outcome codexTurnOutcome
		if turnObj, ok := raw["turn"].(map[string]any); ok {
			status, _ := turnObj["status"].(string)
			if status == "failed" {
				msg := "codex turn failed"
				if errObj, ok := turnObj["error"].(map[string]any); ok {
					if m, _ := errObj["message"].(string); m != "" {
						msg = m
					}
				}
				outcome.err = errors.New(msg)
				outcome.failureCause = ClassifyFailure("", msg)
			}
		}
		sink.finish(outcome)
	case "error":
		msg, _ := raw["message"].(string)
		if willRetry, _ := raw["willRetry"].(bool); willRetry {
			return
		}
		if msg != "" {
			sink.finish(codexTurnOutcome{
				err:          errors.New(msg),
				failureCause: ClassifyFailure("", msg),
			})
		}
	}
}

func codexItemToToolCall(item map[string]any, status string) *ToolCallEvent {
	t, _ := item["type"].(string)
	id, _ := item["id"].(string)
	if id == "" {
		id = fmt.Sprintf("tool_%d", time.Now().UnixNano())
	}
	switch t {
	case "commandExecution":
		cmd, _ := item["command"].(string)
		out, _ := item["aggregatedOutput"].(string)
		args, _ := json.Marshal(map[string]any{"command": cmd})
		return &ToolCallEvent{ID: id, Name: "bash", Server: "codex", Status: status, Arguments: args, Result: out}
	case "fileChange":
		args, _ := json.Marshal(item["changes"])
		return &ToolCallEvent{ID: id, Name: "file_edit", Server: "codex", Status: status, Arguments: args}
	case "mcpToolCall":
		srv, _ := item["server"].(string)
		toolName, _ := item["tool"].(string)
		args, _ := json.Marshal(item["arguments"])
		resBytes, _ := json.Marshal(item["result"])
		return &ToolCallEvent{ID: id, Name: toolName, Server: srv, Status: status, Arguments: args, Result: string(resBytes)}
	case "webSearch":
		q, _ := item["query"].(string)
		args, _ := json.Marshal(map[string]any{"query": q})
		return &ToolCallEvent{ID: id, Name: "web_search", Server: "codex", Status: status, Arguments: args}
	default:
		return nil
	}
}

func (s *codexTurnSink) recordTool(tc ToolCallEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tools == nil {
		s.tools = make(map[string]ToolCallEvent)
	}
	if _, exists := s.tools[tc.ID]; !exists {
		s.toolOrder = append(s.toolOrder, tc.ID)
	}
	s.tools[tc.ID] = tc
	s.acted = true
}

func (s *codexTurnSink) finish(outcome codexTurnOutcome) {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return
	}
	s.finished = true
	s.mu.Unlock()
	s.done <- outcome
	close(s.done)
}

func (d *CodexDriver) AccountStatus(ctx context.Context, acct AccountConfig) (AccountStatus, error) {
	out := AccountStatus{ProviderID: ProviderCodex, AccountID: acct.ID}
	proc, err := d.getOrStartServer(ctx, acct)
	if err != nil {
		out.Error = err.Error()
		out.NeedsSignIn = true
		return out, err
	}
	var res struct {
		Account *struct {
			Type     string `json:"type"`
			Email    string `json:"email"`
			PlanType string `json:"planType"`
		} `json:"account"`
		RequiresOpenAIAuth bool `json:"requiresOpenaiAuth"`
	}
	if err := proc.client.Call(ctx, "account/read", map[string]any{"refreshToken": false}, &res); err != nil {
		out.Error = err.Error()
		return out, err
	}
	if res.Account != nil {
		out.LoggedIn = true
		out.Email = res.Account.Email
		out.PlanType = res.Account.PlanType
		out.AuthMethod = res.Account.Type
	} else {
		out.NeedsSignIn = res.RequiresOpenAIAuth
	}

	var rl struct {
		RateLimits *struct {
			Primary *struct {
				UsedPercent        float64 `json:"usedPercent"`
				WindowDurationMins int     `json:"windowDurationMins"`
				ResetsAt           int64   `json:"resetsAt"`
			} `json:"primary"`
			Secondary *struct {
				UsedPercent        float64 `json:"usedPercent"`
				WindowDurationMins int     `json:"windowDurationMins"`
				ResetsAt           int64   `json:"resetsAt"`
			} `json:"secondary"`
		} `json:"rateLimits"`
	}
	if proc.client.Call(ctx, "account/rateLimits/read", map[string]any{}, &rl) == nil && rl.RateLimits != nil {
		status := &RateLimitStatus{AccountID: acct.ID, UpdatedAt: time.Now().UTC()}
		if rl.RateLimits.Primary != nil {
			var ra *time.Time
			if rl.RateLimits.Primary.ResetsAt > 0 {
				t := time.Unix(rl.RateLimits.Primary.ResetsAt, 0).UTC()
				ra = &t
			}
			status.Primary = &RateLimitWindow{
				UsedPercent:   rl.RateLimits.Primary.UsedPercent,
				WindowMinutes: rl.RateLimits.Primary.WindowDurationMins,
				ResetsAt:      ra,
			}
		}
		if rl.RateLimits.Secondary != nil {
			var ra *time.Time
			if rl.RateLimits.Secondary.ResetsAt > 0 {
				t := time.Unix(rl.RateLimits.Secondary.ResetsAt, 0).UTC()
				ra = &t
			}
			status.Secondary = &RateLimitWindow{
				UsedPercent:   rl.RateLimits.Secondary.UsedPercent,
				WindowMinutes: rl.RateLimits.Secondary.WindowDurationMins,
				ResetsAt:      ra,
			}
		}
		out.RateLimits = status
	}
	return out, nil
}

func (d *CodexDriver) ListModels(ctx context.Context, acct AccountConfig) ([]ModelOption, error) {
	proc, err := d.getOrStartServer(ctx, acct)
	if err != nil {
		return nil, err
	}
	var res struct {
		Data []struct {
			ID                        string `json:"id"`
			Model                     string `json:"model"`
			DisplayName               string `json:"displayName"`
			SupportedReasoningEfforts []any  `json:"supportedReasoningEfforts"`
			ContextWindow             int64  `json:"contextWindow"`
		} `json:"data"`
	}
	if err := proc.client.Call(ctx, "model/list", map[string]any{"includeHidden": false}, &res); err != nil {
		return nil, err
	}
	out := make([]ModelOption, 0, len(res.Data))
	for _, m := range res.Data {
		id := m.Model
		if id == "" {
			id = m.ID
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		name := m.DisplayName
		if name == "" {
			name = id
		}
		efforts := []string{"low", "medium", "high", "xhigh"}
		out = append(out, ModelOption{
			ID:             id,
			Name:           name,
			ProviderID:     ProviderCodex,
			ContextWindow:  m.ContextWindow,
			SupportsEffort: len(m.SupportedReasoningEfforts) > 0,
			Efforts:        efforts,
		})
	}
	return out, nil
}

// Resolve only models returned by the authenticated account. An empty
// preference must not inherit an incompatible desktop CLI default.
func resolveCodexModel(preferred string, models []ModelOption) (string, error) {
	preferred = strings.TrimSpace(preferred)
	for _, model := range models {
		if model.ID != "" && (preferred == "" || preferred == model.ID) {
			return model.ID, nil
		}
	}
	if preferred == "" {
		return "", errors.New("Codex: nenhum modelo disponível na sessão autenticada")
	}
	return "", errors.New("Codex: modelo selecionado indisponível na sessão autenticada; escolha outro modelo em Contas")
}

func (d *CodexDriver) StartSignIn(ctx context.Context, acct AccountConfig, method string) (SignInResult, error) {
	proc, err := d.getOrStartServer(ctx, acct)
	if err != nil {
		return SignInResult{}, err
	}
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "api_key", "apikey":
		if acct.APIKey == "" {
			return SignInResult{}, errors.New("api_key is required")
		}
		var res map[string]any
		if err := proc.client.Call(ctx, "account/login/start", map[string]any{
			"type":   "apiKey",
			"apiKey": acct.APIKey,
		}, &res); err != nil {
			return SignInResult{}, err
		}
		return SignInResult{Method: "api_key", Completed: true, Message: "Chave API configurada no Codex."}, nil
	case "device_code", "device":
		var res struct {
			Type            string `json:"type"`
			VerificationURL string `json:"verificationUrl"`
			UserCode        string `json:"userCode"`
		}
		if err := proc.client.Call(ctx, "account/login/start", map[string]any{"type": "chatgptDeviceCode"}, &res); err != nil {
			return SignInResult{}, err
		}
		return SignInResult{
			Method:          "device_code",
			VerificationURL: res.VerificationURL,
			UserCode:        res.UserCode,
			Message:         "Acesse o link e informe o código para conectar sua conta Codex.",
		}, nil
	default:
		var res struct {
			Type    string `json:"type"`
			AuthURL string `json:"authUrl"`
		}
		if err := proc.client.Call(ctx, "account/login/start", map[string]any{"type": "chatgpt"}, &res); err != nil {
			return SignInResult{}, err
		}
		return SignInResult{
			Method:  "oauth",
			AuthURL: res.AuthURL,
			Message: "Abra o link para entrar com sua conta ChatGPT / Codex.",
		}, nil
	}
}

func (d *CodexDriver) configureMCPServers(ctx context.Context, proc *codexAppProcess, specs []MCPServerSpec) error {
	if len(specs) == 0 {
		return nil
	}
	edits := make([]map[string]any, 0, len(specs))
	for _, s := range specs {
		headers := make(map[string]string, len(s.Headers)+1)
		for k, v := range s.Headers {
			headers[k] = v
		}
		if s.BearerToken != "" {
			headers["Authorization"] = "Bearer " + s.BearerToken
		}
		edits = append(edits, map[string]any{
			"keyPath":       "mcp_servers." + s.Name,
			"mergeStrategy": "replace",
			"value": map[string]any{
				"url":          s.URL,
				"http_headers": headers,
				"enabled":      true,
			},
		})
	}
	var res map[string]any
	return proc.client.Call(ctx, "config/batchWrite", map[string]any{"edits": edits}, &res)
}

func (d *CodexDriver) RunTurn(ctx context.Context, acct AccountConfig, req TurnRequest, emit func(StreamEvent)) (TurnResult, error) {
	if emit == nil {
		emit = func(StreamEvent) {}
	}
	proc, err := d.getOrStartServer(ctx, acct)
	if err != nil {
		return TurnResult{}, err
	}
	models, err := d.ListModels(ctx, acct)
	if err != nil {
		return TurnResult{}, fmt.Errorf("codex model catalog: %w", err)
	}
	req.Model, err = resolveCodexModel(req.Model, models)
	if err != nil {
		return TurnResult{}, err
	}
	if err := d.configureMCPServers(ctx, proc, req.MCPServers); err != nil {
		return TurnResult{}, fmt.Errorf("codex mcp config: %w", err)
	}

	approvalPolicy := "never"
	sandboxMode := "danger-full-access"
	if req.AutonomyMode == AutonomyEnterprise {
		approvalPolicy = "on-request"
		sandboxMode = "workspace-write"
	}

	var threadResp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if req.NativeSessionID != "" {
		resumeParams := map[string]any{
			"threadId":              req.NativeSessionID,
			"cwd":                   req.WorkDir,
			"approvalPolicy":        approvalPolicy,
			"sandbox":               sandboxMode,
			"developerInstructions": req.SystemPrompt,
			"excludeTurns":          true,
		}
		if req.Model != "" {
			resumeParams["model"] = req.Model
		}
		if err := proc.client.Call(ctx, "thread/resume", resumeParams, &threadResp); err != nil {
			req.NativeSessionID = ""
		}
	}
	if req.NativeSessionID == "" {
		startParams := map[string]any{
			"cwd":                   req.WorkDir,
			"approvalPolicy":        approvalPolicy,
			"sandbox":               sandboxMode,
			"developerInstructions": req.SystemPrompt,
		}
		if req.Model != "" {
			startParams["model"] = req.Model
		}
		if err := proc.client.Call(ctx, "thread/start", startParams, &threadResp); err != nil {
			return TurnResult{}, fmt.Errorf("codex thread/start: %w", err)
		}
	}
	threadID := threadResp.Thread.ID
	if threadID == "" {
		return TurnResult{}, errors.New("codex returned empty thread id")
	}
	emit(StreamEvent{Type: "session_init", SessionID: threadID, Model: req.Model})

	inputItems := []map[string]any{{"type": "text", "text": req.Prompt}}
	for _, att := range req.Attachments {
		if strings.HasPrefix(att.MIMEType, "image/") && att.Path != "" {
			inputItems = append(inputItems, map[string]any{"type": "localImage", "path": att.Path})
		}
	}
	turnParams := map[string]any{
		"threadId": threadID,
		"input":    inputItems,
	}
	if req.Model != "" {
		turnParams["model"] = req.Model
	}
	if req.Effort != "" {
		turnParams["effort"] = req.Effort
	}

	var turnResp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	sink := &codexTurnSink{
		sessionKey: req.SessionKey,
		threadID:   threadID,
		emit:       emit,
		done:       make(chan codexTurnOutcome, 1),
	}
	// Register temporarily by threadID before calling turn/start so early notifications never race.
	proc.mu.Lock()
	proc.turns[threadID+"\x00pending"] = sink
	proc.byKey[req.SessionKey] = &codexActiveRef{threadID: threadID}
	proc.mu.Unlock()

	if err := proc.client.Call(ctx, "turn/start", turnParams, &turnResp); err != nil {
		proc.mu.Lock()
		delete(proc.turns, threadID+"\x00pending")
		delete(proc.byKey, req.SessionKey)
		proc.mu.Unlock()
		return TurnResult{NativeSessionID: threadID}, fmt.Errorf("codex turn/start: %w", err)
	}
	turnID := turnResp.Turn.ID
	proc.mu.Lock()
	delete(proc.turns, threadID+"\x00pending")
	sink.turnID = turnID
	proc.turns[threadID+"\x00"+turnID] = sink
	proc.byKey[req.SessionKey] = &codexActiveRef{threadID: threadID, turnID: turnID}
	proc.mu.Unlock()

	var outcome codexTurnOutcome
	select {
	case outcome = <-sink.done:
	case <-ctx.Done():
		_ = d.Interrupt(context.Background(), req.SessionKey)
		outcome = codexTurnOutcome{err: ctx.Err(), failureCause: FailureTimeout}
	case <-proc.client.Done():
		outcome = codexTurnOutcome{err: errors.New("codex app-server exited unexpectedly"), failureCause: FailureProviderUnavailable}
	}

	proc.mu.Lock()
	delete(proc.turns, threadID+"\x00"+turnID)
	delete(proc.byKey, req.SessionKey)
	proc.lastUsed = time.Now()
	proc.mu.Unlock()

	sink.mu.Lock()
	tools := make([]ToolCallEvent, 0, len(sink.toolOrder))
	for _, id := range sink.toolOrder {
		tools = append(tools, sink.tools[id])
	}
	res := TurnResult{
		NativeSessionID: threadID,
		Model:           req.Model,
		Text:            sink.text.String(),
		Thinking:        sink.thinking.String(),
		ToolCalls:       tools,
		ContextUsage:    sink.ctxUsage,
		Acted:           sink.acted,
	}
	sink.mu.Unlock()

	if outcome.err != nil {
		emit(StreamEvent{Type: "error", Error: outcome.err.Error(), FailureCause: outcome.failureCause})
		return res, outcome.err
	}
	emit(StreamEvent{Type: "done", SessionID: threadID, Model: req.Model, Done: true})
	return res, nil
}

func (d *CodexDriver) findBySessionKey(sessionKey string) (*codexAppProcess, codexActiveRef, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, proc := range d.servers {
		proc.mu.Lock()
		ref, ok := proc.byKey[sessionKey]
		var copyRef codexActiveRef
		if ok && ref != nil {
			copyRef = *ref
		}
		proc.mu.Unlock()
		if ok {
			return proc, copyRef, true
		}
	}
	return nil, codexActiveRef{}, false
}

func (d *CodexDriver) Steer(ctx context.Context, sessionKey, text string) error {
	proc, ref, ok := d.findBySessionKey(sessionKey)
	if !ok || ref.threadID == "" || ref.turnID == "" {
		return errors.New("no active codex turn to steer")
	}
	var res map[string]any
	return proc.client.Call(ctx, "turn/steer", map[string]any{
		"threadId":       ref.threadID,
		"expectedTurnId": ref.turnID,
		"input":          []map[string]any{{"type": "text", "text": text}},
	}, &res)
}

func (d *CodexDriver) Interrupt(ctx context.Context, sessionKey string) error {
	proc, ref, ok := d.findBySessionKey(sessionKey)
	if !ok || ref.threadID == "" || ref.turnID == "" {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var res map[string]any
	return proc.client.Call(cctx, "turn/interrupt", map[string]any{
		"threadId": ref.threadID,
		"turnId":   ref.turnID,
	}, &res)
}

func (d *CodexDriver) Compact(ctx context.Context, acct AccountConfig, sessionKey, nativeSessionID, workDir string) (string, error) {
	if nativeSessionID == "" {
		return nativeSessionID, nil
	}
	proc, err := d.getOrStartServer(ctx, acct)
	if err != nil {
		return nativeSessionID, err
	}
	var res map[string]any
	if err := proc.client.Call(ctx, "thread/compact/start", map[string]any{"threadId": nativeSessionID}, &res); err != nil {
		return nativeSessionID, err
	}
	return nativeSessionID, nil
}

func (d *CodexDriver) CloseSession(ctx context.Context, sessionKey string) error {
	proc, ref, ok := d.findBySessionKey(sessionKey)
	if !ok || ref.threadID == "" {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var res map[string]any
	_ = proc.client.Call(cctx, "thread/unsubscribe", map[string]any{"threadId": ref.threadID}, &res)
	return nil
}

func (d *CodexDriver) Shutdown(_ context.Context) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	close(d.idleStop)
	servers := make([]*codexAppProcess, 0, len(d.servers))
	for _, s := range d.servers {
		servers = append(servers, s)
	}
	d.servers = make(map[string]*codexAppProcess)
	d.mu.Unlock()

	for _, s := range servers {
		s.client.Close(true, 2*time.Second)
	}
	return nil
}

func (d *CodexDriver) reapIdleLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-d.idleStop:
			return
		case <-ticker.C:
			now := time.Now()
			var stale []*codexAppProcess
			d.mu.Lock()
			for id, proc := range d.servers {
				proc.mu.Lock()
				busy := len(proc.turns) > 0
				idleFor := now.Sub(proc.lastUsed)
				proc.mu.Unlock()
				if !busy && idleFor > codexIdleServerTTL {
					stale = append(stale, proc)
					delete(d.servers, id)
				}
			}
			d.mu.Unlock()
			for _, proc := range stale {
				proc.client.Close(true, 2*time.Second)
			}
		}
	}
}

func setEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}
