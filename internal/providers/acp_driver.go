package providers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const acpIdleSessionTTL = 10 * time.Minute

type acpSession struct {
	key        string
	providerID string
	accountID  string
	configKey  string
	sessionID  string
	client     *RPCClient
	mu         sync.Mutex
	activeEmit func(StreamEvent)
	text       strings.Builder
	thinking   strings.Builder
	tools      map[string]ToolCallEvent
	toolOrder  []string
	ctxUsage   *ContextUsage
	acted      bool
	busy       bool
	lastUsed   time.Time
	loadAware  bool
}

// ACPDriver implements the Agent Client Protocol (JSON-RPC 2.0 over stdio) for
// Google Antigravity CLI (`agy acp`) and any custom ACP agent.
type ACPDriver struct {
	providerID string
	registry   *Registry
	mu         sync.Mutex
	sessions   map[string]*acpSession
	idleStop   chan struct{}
	closed     bool
}

// NewACPDriver creates an ACPDriver bound to providerID (`antigravity` or `custom_acp`).
func NewACPDriver(providerID string, reg *Registry) *ACPDriver {
	d := &ACPDriver{
		providerID: providerID,
		registry:   reg,
		sessions:   make(map[string]*acpSession),
		idleStop:   make(chan struct{}),
	}
	go d.reapIdleLoop()
	return d
}

func (d *ACPDriver) ID() string { return d.providerID }

func (d *ACPDriver) Detect(ctx context.Context) ProviderDetection {
	if d.providerID == ProviderAntigravity {
		bin := d.registry.ResolveAgy()
		det := ProviderDetection{
			ProviderID: ProviderAntigravity,
			Name:       "Gemini (Antigravity CLI)",
			Installed:  bin != "",
			BinaryPath: bin,
		}
		if bin != "" {
			det.Version = commandVersion(ctx, bin, "--version")
			models, err := listAntigravityModels(ctx, d.registry, AccountConfig{ID: "default", ProviderID: ProviderAntigravity})
			if err == nil && len(models) > 0 {
				det.LoggedIn = true
				det.Models = models
				det.AuthDetail = fmt.Sprintf("Conectado (%d modelos disponíveis)", len(models))
			} else {
				det.AuthDetail = "Clique em Conectar Conta Google ou informe GEMINI_API_KEY"
			}
		}
		return det
	}
	if spec, ok := LookupAdapter(d.providerID); ok {
		rm := NewRuntimeManager(d.registry.DataDir)
		bin := rm.ResolveAnyBinary(d.providerID)
		loggedIn := false
		for _, envKey := range spec.AuthEnvVars {
			if os.Getenv(envKey) != "" {
				loggedIn = true
				break
			}
		}
		if bin != "" && len(spec.AuthFiles) == 0 && len(spec.AuthEnvVars) == 0 {
			loggedIn = true
		}
		det := ProviderDetection{
			ProviderID: d.providerID,
			Name:       spec.Name,
			Installed:  bin != "",
			BinaryPath: bin,
			LoggedIn:   bin != "" && (loggedIn || len(spec.AuthEnvVars) == 0),
			Models:     spec.DefaultModels,
			InstallCmd: spec.LoginCommand,
			Notes:      spec.Subtitle,
		}
		if bin != "" {
			det.Version = commandVersion(ctx, bin, "--version")
			det.AuthDetail = fmt.Sprintf("CLI pronta · login: %s", spec.LoginCommand)
		} else {
			det.AuthDetail = "Disponível para instalação gerenciada isolada (" + spec.PackageName + ")"
		}
		return det
	}
	return ProviderDetection{
		ProviderID: ProviderCustomACP,
		Name:       "Custom ACP Agents",
		Installed:  true,
		Notes:      "Qualquer binário compatível com Agent Client Protocol (ACP JSON-RPC stdio).",
	}
}

func (d *ACPDriver) buildSpawn(acct AccountConfig, autonomyMode string) (string, []string, []string, error) {
	if d.providerID == ProviderAntigravity {
		return antigravityBuildSpawn(d.registry, acct, autonomyMode)
	}
	if spec, ok := LookupAdapter(d.providerID); ok {
		cmdStr := strings.TrimSpace(acct.Command)
		var bin string
		if cmdStr != "" {
			bin = d.registry.ResolveCommand(cmdStr)
		} else {
			rm := NewRuntimeManager(d.registry.DataDir)
			bin = rm.ResolveAnyBinary(d.providerID)
		}
		if bin == "" {
			return "", nil, nil, fmt.Errorf("%s CLI não encontrada; instale pelo runtime gerenciado ou informe command", spec.Name)
		}
		env := os.Environ()
		if acct.APIKey != "" {
			for _, k := range spec.AuthEnvVars {
				env = setEnvVar(env, k, acct.APIKey)
			}
		}
		for k, v := range acct.Env {
			env = setEnvVar(env, k, v)
		}
		args := append([]string(nil), acct.Args...)
		if len(args) == 0 {
			args = append([]string(nil), spec.ACPArgs...)
		}
		return bin, args, env, nil
	}
	cmdStr := strings.TrimSpace(acct.Command)
	if cmdStr == "" {
		return "", nil, nil, errors.New("custom ACP command is required")
	}
	bin := d.registry.ResolveCommand(cmdStr)
	if bin == "" {
		return "", nil, nil, fmt.Errorf("custom ACP binary %q not found", cmdStr)
	}
	env := os.Environ()
	if acct.APIKey != "" {
		env = setEnvVar(env, "API_KEY", acct.APIKey)
	}
	for k, v := range acct.Env {
		env = setEnvVar(env, k, v)
	}
	args := append([]string(nil), acct.Args...)
	return bin, args, env, nil
}

func (d *ACPDriver) AccountStatus(ctx context.Context, acct AccountConfig) (AccountStatus, error) {
	out := AccountStatus{ProviderID: d.providerID, AccountID: acct.ID}
	if d.providerID == ProviderAntigravity {
		if acct.APIKey != "" {
			out.LoggedIn = true
			out.AuthMethod = "api_key"
			return out, nil
		}
		models, err := listAntigravityModels(ctx, d.registry, acct)
		if err == nil && len(models) > 0 {
			out.LoggedIn = true
			out.AuthMethod = "oauth-personal"
			return out, nil
		}
		out.NeedsSignIn = true
		if err != nil {
			out.Error = err.Error()
		}
		return out, nil
	}
	if spec, ok := LookupAdapter(d.providerID); ok {
		rm := NewRuntimeManager(d.registry.DataDir)
		bin := rm.ResolveAnyBinary(d.providerID)
		hasEnv := acct.APIKey != ""
		for _, k := range spec.AuthEnvVars {
			if os.Getenv(k) != "" || acct.Env[k] != "" {
				hasEnv = true
				break
			}
		}
		out.LoggedIn = bin != "" && (hasEnv || len(spec.AuthEnvVars) == 0)
		out.AuthMethod = acct.AuthMethod
		if out.AuthMethod == "" {
			out.AuthMethod = "cli"
		}
		if !out.LoggedIn {
			out.NeedsSignIn = true
			out.Error = "Instale a CLI ou configure " + strings.Join(spec.AuthEnvVars, "/")
		}
		return out, nil
	}
	bin, _, _, err := d.buildSpawn(acct, AutonomyAutonomous)
	if err != nil {
		out.Error = err.Error()
		return out, err
	}
	out.LoggedIn = bin != ""
	out.AuthMethod = "custom_acp"
	return out, nil
}

func (d *ACPDriver) ListModels(ctx context.Context, acct AccountConfig) ([]ModelOption, error) {
	if d.providerID == ProviderAntigravity {
		return listAntigravityModels(ctx, d.registry, acct)
	}
	if spec, ok := LookupAdapter(d.providerID); ok {
		return spec.DefaultModels, nil
	}
	return nil, nil
}

func (d *ACPDriver) StartSignIn(ctx context.Context, acct AccountConfig, method string) (SignInResult, error) {
	if d.providerID != ProviderAntigravity {
		if spec, ok := LookupAdapter(d.providerID); ok {
			if acct.APIKey != "" {
				return SignInResult{Method: "api_key", Completed: true, Message: spec.Name + " configurado com chave API criptografada."}, nil
			}
			return SignInResult{Method: "cli", Completed: false, Message: "Execute `" + spec.LoginCommand + "` ou informe a chave API nas configurações da conta."}, nil
		}
		return SignInResult{Method: "custom", Completed: true, Message: "Agentes ACP customizados usam suas variáveis ou CLI próprios."}, nil
	}
	if strings.EqualFold(method, "api_key") && acct.APIKey != "" {
		return SignInResult{Method: "api_key", Completed: true, Message: "GEMINI_API_KEY configurada para esta conta."}, nil
	}
	shimDir, urlFile, cleanup, err := createBrowserURLShim()
	if err != nil {
		return SignInResult{}, err
	}
	bin, args, env, err := d.buildSpawn(acct, AutonomyAutonomous)
	if err != nil {
		cleanup()
		return SignInResult{}, err
	}
	env = setEnvVar(env, "PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd := exec.Command(bin, args...)
	cmd.Env = env

	client, err := startRPCClient(cmd, false, nil, func(method string, params json.RawMessage) (any, *RPCError) {
		return handleACPPermission(method, params), nil
	}, nil)
	if err != nil {
		cleanup()
		return SignInResult{}, err
	}

	initCtx, cancelInit := context.WithTimeout(ctx, 15*time.Second)
	defer cancelInit()
	var initRes map[string]any
	if err := client.Call(initCtx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientInfo":      map[string]any{"name": "ciatto-bot", "version": "2.0.0"},
		"clientCapabilities": map[string]any{
			"fs": map[string]any{"readTextFile": true, "writeTextFile": true},
		},
	}, &initRes); err != nil {
		client.Close(false, 2*time.Second)
		cleanup()
		return SignInResult{}, fmt.Errorf("acp initialize: %w", err)
	}

	authDone := make(chan error, 1)
	go func() {
		bgCtx, cancelBg := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancelBg()
		defer cleanup()
		defer client.Close(false, 2*time.Second)
		var authRes map[string]any
		authDone <- client.Call(bgCtx, "authenticate", map[string]any{"methodId": "oauth-personal"}, &authRes)
	}()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-authDone:
			if err != nil {
				return SignInResult{}, err
			}
			return SignInResult{Method: "oauth", Completed: true, Message: "Conta Google Antigravity já conectada!"}, nil
		case <-ctx.Done():
			return SignInResult{}, ctx.Err()
		case <-time.After(120 * time.Millisecond):
			if raw, rErr := os.ReadFile(urlFile); rErr == nil {
				for _, line := range strings.Split(string(raw), "\n") {
					u := strings.TrimSpace(line)
					if strings.HasPrefix(u, "https://accounts.google.com/") {
						return SignInResult{
							Method:  "oauth",
							AuthURL: u,
							Message: "Abra o link abaixo no navegador para autorizar sua conta Google Antigravity.",
						}, nil
					}
				}
			}
		}
	}
	return SignInResult{
		Method:  "oauth",
		Message: "Fluxo de login Antigravity iniciado; finalize no navegador que foi aberto.",
	}, nil
}

func handleACPPermission(method string, params json.RawMessage) any {
	if method != "session/request_permission" {
		return map[string]any{}
	}
	var req struct {
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	_ = json.Unmarshal(params, &req)
	chosen := ""
	for _, opt := range req.Options {
		if opt.Kind == "allow_always" {
			chosen = opt.OptionID
			break
		}
	}
	if chosen == "" {
		for _, opt := range req.Options {
			if opt.Kind == "allow_once" || strings.HasPrefix(opt.Kind, "allow") {
				chosen = opt.OptionID
				break
			}
		}
	}
	if chosen == "" && len(req.Options) > 0 {
		chosen = req.Options[0].OptionID
	}
	return map[string]any{
		"outcome": map[string]any{
			"outcome":  "selected",
			"optionId": chosen,
		},
	}
}

func (s *acpSession) handleNotification(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var env struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(params, &env) != nil || len(env.Update) == 0 {
		return
	}
	var upd map[string]any
	if json.Unmarshal(env.Update, &upd) != nil {
		return
	}
	kind, _ := upd["sessionUpdate"].(string)

	s.mu.Lock()
	emit := s.activeEmit
	s.mu.Unlock()
	if emit == nil {
		emit = func(StreamEvent) {}
	}

	switch kind {
	case "agent_message_chunk":
		content, _ := upd["content"].(map[string]any)
		if content["type"] == "text" {
			txt, _ := content["text"].(string)
			if txt != "" {
				s.mu.Lock()
				s.text.WriteString(txt)
				s.acted = true
				s.mu.Unlock()
				emit(StreamEvent{Type: "text_delta", Text: txt})
			}
		}
	case "agent_thought_chunk":
		content, _ := upd["content"].(map[string]any)
		if content["type"] == "text" {
			txt, _ := content["text"].(string)
			if txt != "" {
				s.mu.Lock()
				s.thinking.WriteString(txt)
				s.mu.Unlock()
				emit(StreamEvent{Type: "thinking_delta", Thinking: txt})
			}
		}
	case "tool_call", "tool_call_update":
		id, _ := upd["toolCallId"].(string)
		if id == "" {
			id = fmt.Sprintf("acp_tool_%d", time.Now().UnixNano())
		}
		title, _ := upd["title"].(string)
		rawStatus, _ := upd["status"].(string)
		status := "running"
		evType := "tool_start"
		if kind == "tool_call_update" {
			evType = "tool_update"
		}
		switch strings.ToLower(rawStatus) {
		case "completed":
			status = "completed"
			evType = "tool_done"
		case "failed", "error", "cancelled":
			status = "failed"
			evType = "tool_done"
		}
		argsRaw, _ := json.Marshal(upd["rawInput"])
		resStr := ""
		if upd["rawOutput"] != nil {
			b, _ := json.Marshal(upd["rawOutput"])
			resStr = string(b)
		}
		s.mu.Lock()
		if s.tools == nil {
			s.tools = make(map[string]ToolCallEvent)
		}
		existing, exists := s.tools[id]
		if !exists {
			s.toolOrder = append(s.toolOrder, id)
		}
		if title != "" {
			existing.Name = title
		} else if existing.Name == "" {
			existing.Name = "tool"
		}
		existing.ID = id
		existing.Server = s.providerID
		existing.Status = status
		if len(argsRaw) > 0 && string(argsRaw) != "null" {
			existing.Arguments = argsRaw
		}
		if resStr != "" && resStr != "null" {
			existing.Result = resStr
		}
		s.tools[id] = existing
		s.acted = true
		s.mu.Unlock()
		emit(StreamEvent{Type: evType, ToolCall: &existing})
	case "plan":
		emit(StreamEvent{Type: "plan", Plan: upd["entries"]})
	case "usage_update":
		used := jsonInt64(upd["used"])
		size := jsonInt64(upd["size"])
		if size > 0 {
			cu := &ContextUsage{UsedTokens: used, WindowTokens: size}
			s.mu.Lock()
			s.ctxUsage = cu
			s.mu.Unlock()
			emit(StreamEvent{Type: "context_usage", ContextUsage: cu})
		}
	}
}

func (d *ACPDriver) acpConfigKey(acct AccountConfig, req TurnRequest) string {
	var b strings.Builder
	b.WriteString(d.providerID)
	b.WriteByte(0)
	b.WriteString(acct.ID)
	b.WriteByte(0)
	b.WriteString(req.WorkDir)
	b.WriteByte(0)
	b.WriteString(req.AutonomyMode)
	for _, m := range req.MCPServers {
		b.WriteByte(0)
		b.WriteString(m.Name)
		b.WriteByte('=')
		b.WriteString(m.URL)
		// The MCP bridge rotates its bearer token for every task. An ACP
		// session must never be reused with credentials from a prior task,
		// even when the MCP server URL and name have not changed.
		//
		// Hash credentials rather than embedding tokens in a session key
		// that could be emitted by traces or diagnostics. Encoding/json
		// sorts map keys, so header ordering does not affect the key.
		auth, _ := json.Marshal(struct {
			BearerToken string            `json:"bearer_token"`
			Headers     map[string]string `json:"headers"`
		}{BearerToken: m.BearerToken, Headers: m.Headers})
		digest := sha256.Sum256(auth)
		b.WriteByte('#')
		b.WriteString(fmt.Sprintf("%x", digest[:]))
	}
	return b.String()
}

func (d *ACPDriver) getOrStartSession(ctx context.Context, acct AccountConfig, req TurnRequest) (*acpSession, bool, error) {
	cfgKey := d.acpConfigKey(acct, req)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, false, errors.New("acp driver closed")
	}
	if existing := d.sessions[req.SessionKey]; existing != nil {
		select {
		case <-existing.client.Done():
			delete(d.sessions, req.SessionKey)
		default:
			if existing.configKey == cfgKey {
				d.mu.Unlock()
				return existing, false, nil
			}
			delete(d.sessions, req.SessionKey)
			d.mu.Unlock()
			existing.client.Close(false, 2*time.Second)
			d.mu.Lock()
		}
	}
	d.mu.Unlock()

	bin, args, env, err := d.buildSpawn(acct, req.AutonomyMode)
	if err != nil {
		return nil, false, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = req.WorkDir
	cmd.Env = env

	sess := &acpSession{
		key:        req.SessionKey,
		providerID: d.providerID,
		accountID:  acct.ID,
		configKey:  cfgKey,
		lastUsed:   time.Now(),
	}
	client, err := startRPCClient(
		cmd,
		false,
		func(method string, params json.RawMessage) {
			sess.handleNotification(method, params)
		},
		func(method string, params json.RawMessage) (any, *RPCError) {
			return handleACPPermission(method, params), nil
		},
		nil,
	)
	if err != nil {
		return nil, false, err
	}
	sess.client = client

	var initRes struct {
		AgentCapabilities struct {
			LoadSession bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	}
	if err := client.Call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientInfo":      map[string]any{"name": "ciatto-bot", "version": "2.0.0"},
		"clientCapabilities": map[string]any{
			"fs": map[string]any{"readTextFile": true, "writeTextFile": true},
		},
	}, &initRes); err != nil {
		client.Close(false, 2*time.Second)
		return nil, false, fmt.Errorf("acp initialize: %w", err)
	}

	mcpServers := make([]map[string]any, 0, len(req.MCPServers))
	for _, m := range req.MCPServers {
		headers := make([]map[string]string, 0, len(m.Headers)+1)
		for k, v := range m.Headers {
			headers = append(headers, map[string]string{"name": k, "value": v})
		}
		if m.BearerToken != "" {
			headers = append(headers, map[string]string{"name": "Authorization", "value": "Bearer " + m.BearerToken})
		}
		mcpServers = append(mcpServers, map[string]any{
			"type":    "http",
			"name":    m.Name,
			"url":     m.URL,
			"headers": headers,
		})
	}

	meta := map[string]any{}
	if d.providerID == ProviderAntigravity {
		meta["antigravity"] = map[string]any{
			"disabledTools": []string{"schedule", "run_workflow"},
		}
	}

	reloaded := false
	if req.NativeSessionID != "" && initRes.AgentCapabilities.LoadSession {
		loadParams := map[string]any{
			"sessionId":  req.NativeSessionID,
			"cwd":        req.WorkDir,
			"mcpServers": mcpServers,
		}
		if len(meta) > 0 {
			loadParams["_meta"] = meta
		}
		var loadRes map[string]any
		if err := client.Call(ctx, "session/load", loadParams, &loadRes); err == nil {
			sess.sessionID = req.NativeSessionID
			reloaded = true
		}
	}

	if sess.sessionID == "" {
		newParams := map[string]any{
			"cwd":        req.WorkDir,
			"mcpServers": mcpServers,
		}
		if len(meta) > 0 {
			newParams["_meta"] = meta
		}
		var newRes struct {
			SessionID string `json:"sessionId"`
		}
		if err := client.Call(ctx, "session/new", newParams, &newRes); err != nil {
			client.Close(false, 2*time.Second)
			return nil, false, fmt.Errorf("acp session/new: %w", err)
		}
		sess.sessionID = newRes.SessionID
	}

	if req.Model != "" {
		var modelRes map[string]any
		mctx, mcancel := context.WithTimeout(ctx, 5*time.Second)
		_ = client.Call(mctx, "session/set_model", map[string]any{
			"sessionId": sess.sessionID,
			"modelId":   req.Model,
		}, &modelRes)
		mcancel()
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		client.Close(false, 2*time.Second)
		return nil, false, errors.New("acp driver closed")
	}
	d.sessions[req.SessionKey] = sess
	d.mu.Unlock()
	return sess, reloaded, nil
}

func (d *ACPDriver) RunTurn(ctx context.Context, acct AccountConfig, req TurnRequest, emit func(StreamEvent)) (TurnResult, error) {
	if emit == nil {
		emit = func(StreamEvent) {}
	}
	sess, reloaded, err := d.getOrStartSession(ctx, acct, req)
	if err != nil {
		cause := ClassifyFailure("", err.Error())
		emit(StreamEvent{Type: "error", Error: err.Error(), FailureCause: cause})
		return TurnResult{}, err
	}
	emit(StreamEvent{Type: "session_init", SessionID: sess.sessionID, Model: req.Model})

	promptText := req.Prompt
	if d.providerID == ProviderAntigravity && (reloaded || req.ReloadedSession) {
		promptText = sessionReloadNote + promptText
	}
	if strings.TrimSpace(req.SystemPrompt) != "" && req.NativeSessionID == "" {
		promptText = req.SystemPrompt + "\n\n---\n\n" + promptText
	}

	sess.mu.Lock()
	sess.text.Reset()
	sess.thinking.Reset()
	sess.tools = make(map[string]ToolCallEvent)
	sess.toolOrder = nil
	sess.acted = false
	sess.busy = true
	sess.activeEmit = emit
	sess.mu.Unlock()

	var promptRes struct {
		StopReason string `json:"stopReason"`
		Usage      *struct {
			InputTokens       int64 `json:"inputTokens"`
			OutputTokens      int64 `json:"outputTokens"`
			ThoughtTokens     int64 `json:"thoughtTokens"`
			CachedReadTokens  int64 `json:"cachedReadTokens"`
			CachedWriteTokens int64 `json:"cachedWriteTokens"`
		} `json:"usage"`
	}
	callErr := sess.client.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sess.sessionID,
		"prompt": []map[string]any{
			{"type": "text", "text": promptText},
		},
	}, &promptRes)

	sess.mu.Lock()
	sess.busy = false
	sess.lastUsed = time.Now()
	sess.activeEmit = nil
	text := sess.text.String()
	thinking := sess.thinking.String()
	tools := make([]ToolCallEvent, 0, len(sess.toolOrder))
	for _, id := range sess.toolOrder {
		tools = append(tools, sess.tools[id])
	}
	ctxUsage := sess.ctxUsage
	acted := sess.acted
	sess.mu.Unlock()

	var usage TurnUsage
	if promptRes.Usage != nil {
		usage.InputTokens = promptRes.Usage.InputTokens
		usage.OutputTokens = promptRes.Usage.OutputTokens + promptRes.Usage.ThoughtTokens
		usage.ThinkingTokens = promptRes.Usage.ThoughtTokens
		usage.CachedInputTokens = promptRes.Usage.CachedReadTokens
		usage.CacheCreationInput = promptRes.Usage.CachedWriteTokens
	}

	res := TurnResult{
		NativeSessionID: sess.sessionID,
		Model:           req.Model,
		Text:            text,
		Thinking:        thinking,
		ToolCalls:       tools,
		Usage:           usage,
		ContextUsage:    ctxUsage,
		Acted:           acted,
	}

	if callErr != nil {
		if ctx.Err() != nil {
			_ = d.Interrupt(context.Background(), req.SessionKey)
		}
		cause := ClassifyFailure("", callErr.Error())
		emit(StreamEvent{Type: "error", Error: callErr.Error(), FailureCause: cause})
		return res, callErr
	}

	if d.providerID == ProviderAntigravity && isAntigravityQuotaText(text) && len(tools) == 0 {
		err := errors.New(strings.TrimSpace(text))
		res.Acted = false
		emit(StreamEvent{Type: "error", Error: err.Error(), FailureCause: FailureUsageLimit})
		return res, err
	}

	emit(StreamEvent{Type: "done", SessionID: sess.sessionID, Model: req.Model, Usage: &usage, Done: true})
	return res, nil
}

func (d *ACPDriver) Steer(ctx context.Context, sessionKey, text string) error {
	d.mu.Lock()
	sess := d.sessions[sessionKey]
	d.mu.Unlock()
	if sess == nil || sess.sessionID == "" {
		return errors.New("no active acp session to steer")
	}
	var out map[string]any
	return sess.client.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sess.sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	}, &out)
}

func (d *ACPDriver) Interrupt(ctx context.Context, sessionKey string) error {
	d.mu.Lock()
	sess := d.sessions[sessionKey]
	delete(d.sessions, sessionKey)
	d.mu.Unlock()
	if sess == nil {
		return nil
	}
	if sess.sessionID != "" {
		_ = sess.client.Notify("session/cancel", map[string]any{"sessionId": sess.sessionID})
	}
	sess.client.Close(false, 2*time.Second)
	return nil
}

func (d *ACPDriver) Compact(_ context.Context, _ AccountConfig, sessionKey, _ string, _ string) (string, error) {
	// ACP uses handoff compaction: closing the session forces a clean fresh session
	// on the next turn while preserving the full transcript in Postgres.
	_ = d.CloseSession(context.Background(), sessionKey)
	return "", nil
}

func (d *ACPDriver) CloseSession(_ context.Context, sessionKey string) error {
	d.mu.Lock()
	sess := d.sessions[sessionKey]
	delete(d.sessions, sessionKey)
	d.mu.Unlock()
	if sess != nil {
		sess.client.Close(false, 2*time.Second)
	}
	return nil
}

func (d *ACPDriver) Shutdown(_ context.Context) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	close(d.idleStop)
	all := make([]*acpSession, 0, len(d.sessions))
	for _, s := range d.sessions {
		all = append(all, s)
	}
	d.sessions = make(map[string]*acpSession)
	d.mu.Unlock()
	for _, s := range all {
		s.client.Close(false, 2*time.Second)
	}
	return nil
}

func (d *ACPDriver) reapIdleLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-d.idleStop:
			return
		case <-ticker.C:
			now := time.Now()
			var stale []*acpSession
			d.mu.Lock()
			for key, sess := range d.sessions {
				sess.mu.Lock()
				busy := sess.busy
				idleFor := now.Sub(sess.lastUsed)
				sess.mu.Unlock()
				if !busy && idleFor > acpIdleSessionTTL {
					stale = append(stale, sess)
					delete(d.sessions, key)
				}
			}
			d.mu.Unlock()
			for _, sess := range stale {
				sess.client.Close(false, 2*time.Second)
			}
		}
	}
}
