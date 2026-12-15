package providers

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const claudeIdleSessionTTL = 10 * time.Minute

type claudeSession struct {
	key        string
	accountID  string
	configHash string
	sessionID  string
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	mcpConfig  string
	writeMu    sync.Mutex
	mu         sync.Mutex
	activeEmit func(StreamEvent)
	activeDone chan claudeTurnOutcome
	text       strings.Builder
	thinking   strings.Builder
	tools      map[string]ToolCallEvent
	toolOrder  []string
	acted      bool
	lastUsage  TurnUsage
	ctxUsage   *ContextUsage
	lastUsed   time.Time
	done       chan struct{}
	stderrTail []string
}

type claudeTurnOutcome struct {
	err          error
	failureCause FailureCause
}

// ClaudeDriver drives Claude Code CLI using persistent `--input-format stream-json --output-format stream-json`.
type ClaudeDriver struct {
	registry *Registry
	mu       sync.Mutex
	sessions map[string]*claudeSession
	idleStop chan struct{}
	closed   bool
}

// NewClaudeDriver constructs a ClaudeDriver with idle session cleanup.
func NewClaudeDriver(reg *Registry) *ClaudeDriver {
	d := &ClaudeDriver{
		registry: reg,
		sessions: make(map[string]*claudeSession),
		idleStop: make(chan struct{}),
	}
	go d.reapIdleLoop()
	return d
}

func (d *ClaudeDriver) ID() string { return ProviderClaude }

func (d *ClaudeDriver) Detect(ctx context.Context) ProviderDetection {
	bin := d.registry.ResolveClaude()
	det := ProviderDetection{
		ProviderID: ProviderClaude,
		Name:       "Claude Code",
		Installed:  bin != "",
		BinaryPath: bin,
	}
	if bin != "" {
		det.Version = commandVersion(ctx, bin, "--version")
		st, err := d.AccountStatus(ctx, AccountConfig{ID: "default", ProviderID: ProviderClaude})
		if err == nil {
			det.LoggedIn = st.LoggedIn
			if st.LoggedIn {
				det.AuthDetail = fmt.Sprintf("Conectado (%s)", st.AuthMethod)
			} else {
				det.AuthDetail = "Aguardando login (`claude auth login` ou API key)"
			}
		}
	}
	return det
}

func (d *ClaudeDriver) claudeEnv(acct AccountConfig) ([]string, bool) {
	env := os.Environ()
	env = setEnvVar(env, "CLAUDE_CODE_TERMINAL_MCP_TOOLS", "mcp__ciatto__routine_no_update,mcp__ciatto__channel_result,mcp__ciatto__channel_reply")
	bare := false
	if acct.APIKey != "" {
		env = setEnvVar(env, "ANTHROPIC_API_KEY", acct.APIKey)
		bare = true
	} else if acct.StateDir != "" {
		env = setEnvVar(env, "CLAUDE_CONFIG_DIR", acct.StateDir)
	} else if acct.ID != "" && acct.ID != "default" {
		dir := filepath.Join(d.registry.DataDir, "accounts", "claude", acct.ID)
		_ = os.MkdirAll(dir, 0700)
		env = setEnvVar(env, "CLAUDE_CONFIG_DIR", dir)
	}
	for k, v := range acct.Env {
		env = setEnvVar(env, k, v)
	}
	return env, bare
}

func (d *ClaudeDriver) AccountStatus(ctx context.Context, acct AccountConfig) (AccountStatus, error) {
	out := AccountStatus{ProviderID: ProviderClaude, AccountID: acct.ID}
	if acct.APIKey != "" {
		out.LoggedIn = true
		out.AuthMethod = "api_key"
		return out, nil
	}
	bin := d.registry.ResolveClaude()
	if bin == "" {
		out.Error = "claude CLI not installed"
		out.NeedsSignIn = true
		return out, errors.New(out.Error)
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "auth", "status")
	cmd.Env, _ = d.claudeEnv(acct)
	raw, err := cmd.Output()
	if err != nil && len(raw) == 0 {
		out.NeedsSignIn = true
		out.Error = err.Error()
		return out, err
	}
	var parsed struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Email      string `json:"email"`
		OrgName    string `json:"orgName"`
	}
	if json.Unmarshal(raw, &parsed) == nil {
		out.LoggedIn = parsed.LoggedIn
		out.AuthMethod = parsed.AuthMethod
		out.Email = parsed.Email
		out.PlanType = parsed.OrgName
		out.NeedsSignIn = !parsed.LoggedIn
	}
	return out, nil
}

func (d *ClaudeDriver) ListModels(_ context.Context, _ AccountConfig) ([]ModelOption, error) {
	eff := []string{"low", "medium", "high", "xhigh", "max"}
	return []ModelOption{
		{ID: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5", ProviderID: ProviderClaude, ContextWindow: 1000000, SupportsEffort: true, Efforts: eff},
		{ID: "claude-opus-5-5", Name: "Claude Opus 5.5", ProviderID: ProviderClaude, ContextWindow: 1000000, SupportsEffort: true, Efforts: eff},
		{ID: "claude-haiku-5-5", Name: "Claude Haiku 5.5", ProviderID: ProviderClaude, ContextWindow: 1000000, SupportsEffort: true, Efforts: eff},
		{ID: "sonnet", Name: "Sonnet (Alias Atual)", ProviderID: ProviderClaude, ContextWindow: 200000, SupportsEffort: true, Efforts: eff},
		{ID: "opus", Name: "Opus (Alias Atual)", ProviderID: ProviderClaude, ContextWindow: 200000, SupportsEffort: true, Efforts: eff},
	}, nil
}

func (d *ClaudeDriver) StartSignIn(ctx context.Context, acct AccountConfig, method string) (SignInResult, error) {
	if strings.EqualFold(method, "api_key") && acct.APIKey != "" {
		return SignInResult{Method: "api_key", Completed: true, Message: "Chave Anthropic salva para esta conta."}, nil
	}
	bin := d.registry.ResolveClaude()
	if bin == "" {
		return SignInResult{}, errors.New("claude CLI not installed")
	}
	// Run `claude auth login` asynchronously in a detached command capturing any URL if printed.
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "auth", "login")
	cmd.Env, _ = d.claudeEnv(acct)
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return SignInResult{}, err
	}
	urlCh := make(chan string, 1)
	scanForURL := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			line := sc.Text()
			if idx := strings.Index(line, "https://"); idx >= 0 {
				rest := strings.Fields(line[idx:])[0]
				select {
				case urlCh <- rest:
				default:
				}
			}
		}
	}
	go scanForURL(stdout)
	go scanForURL(stderr)

	var foundURL string
	select {
	case foundURL = <-urlCh:
	case <-time.After(4 * time.Second):
	}
	go func() {
		_ = cmd.Wait()
	}()
	if foundURL != "" {
		return SignInResult{Method: "oauth", AuthURL: foundURL, Message: "Conclua o login da sua conta Claude no navegador."}, nil
	}
	return SignInResult{
		Method:  "cli",
		Message: "Fluxo `claude auth login` iniciado. Se o navegador não abriu automaticamente, execute `claude auth login` no terminal.",
	}, nil
}

func claudeConfigFingerprint(acct AccountConfig, req TurnRequest) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s",
		acct.ID, acct.APIKey, req.Model, req.Effort, req.AutonomyMode, req.WorkDir, req.SystemPrompt)
	for _, m := range req.MCPServers {
		_, _ = fmt.Fprintf(h, "\x00%s=%s", m.Name, m.URL)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (d *ClaudeDriver) getOrStartSession(acct AccountConfig, req TurnRequest) (*claudeSession, error) {
	fp := claudeConfigFingerprint(acct, req)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, errors.New("claude driver closed")
	}
	if existing := d.sessions[req.SessionKey]; existing != nil {
		select {
		case <-existing.done:
			delete(d.sessions, req.SessionKey)
		default:
			if existing.configHash == fp {
				d.mu.Unlock()
				return existing, nil
			}
			delete(d.sessions, req.SessionKey)
			d.mu.Unlock()
			existing.closeProcess()
			d.mu.Lock()
		}
	}
	d.mu.Unlock()

	bin := d.registry.ResolveClaude()
	if bin == "" {
		return nil, errors.New("claude CLI not installed")
	}
	var mcpPath string
	if len(req.MCPServers) > 0 {
		servers := make(map[string]any, len(req.MCPServers))
		for _, m := range req.MCPServers {
			headers := make(map[string]string, len(m.Headers)+1)
			for k, v := range m.Headers {
				headers[k] = v
			}
			if m.BearerToken != "" {
				headers["Authorization"] = "Bearer " + m.BearerToken
			}
			servers[m.Name] = map[string]any{
				"type":    "http",
				"url":     m.URL,
				"headers": headers,
			}
		}
		tmpFile, err := os.CreateTemp("", "ciatto-claude-mcp-*.json")
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(map[string]any{"mcpServers": servers})
		_, _ = tmpFile.Write(raw)
		_ = tmpFile.Close()
		mcpPath = tmpFile.Name()
	}

	env, bare := d.claudeEnv(acct)
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--forward-subagent-text",
		"--autocompact", "auto",
	}
	if bare {
		args = append(args, "--bare")
	}
	if req.AutonomyMode != AutonomyEnterprise {
		args = append(args, "--dangerously-skip-permissions", "--permission-mode", "bypassPermissions")
	}
	if mcpPath != "" {
		args = append(args, "--mcp-config", mcpPath)
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	if req.NativeSessionID != "" {
		args = append(args, "--resume", req.NativeSessionID)
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		args = append(args, "--append-system-prompt", req.SystemPrompt)
	}

	cmd := exec.Command(bin, args...)
	cmd.Dir = req.WorkDir
	cmd.Env = env
	setProcessGroup(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		if mcpPath != "" {
			_ = os.Remove(mcpPath)
		}
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if mcpPath != "" {
			_ = os.Remove(mcpPath)
		}
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		if mcpPath != "" {
			_ = os.Remove(mcpPath)
		}
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if mcpPath != "" {
			_ = os.Remove(mcpPath)
		}
		return nil, err
	}

	sess := &claudeSession{
		key:        req.SessionKey,
		accountID:  acct.ID,
		configHash: fp,
		sessionID:  req.NativeSessionID,
		cmd:        cmd,
		stdin:      stdin,
		mcpConfig:  mcpPath,
		lastUsed:   time.Now(),
		done:       make(chan struct{}),
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sess.readStdout(stdout)
	}()
	go func() {
		defer wg.Done()
		sess.readStderr(stderr)
	}()
	go func() {
		wg.Wait()
		err := cmd.Wait()
		if sess.mcpConfig != "" {
			_ = os.Remove(sess.mcpConfig)
		}
		sess.mu.Lock()
		tail := strings.Join(sess.stderrTail, " | ")
		tailFull := strings.Join(sess.stderrTail, "\n")
		sess.mu.Unlock()
		sess.finishTurn(claudeTurnOutcome{
			err:          fmt.Errorf("claude exited: %v (%s)", err, tail),
			failureCause: ClassifyFailure("", tailFull),
		})
		close(sess.done)
	}()

	d.mu.Lock()
	d.sessions[req.SessionKey] = sess
	d.mu.Unlock()
	return sess, nil
}

func (s *claudeSession) readStderr(r io.Reader) {
	rd := bufio.NewReaderSize(r, 16*1024)
	for {
		line, err := rd.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			s.mu.Lock()
			if len(s.stderrTail) >= 20 {
				s.stderrTail = append(s.stderrTail[1:], trimmed)
			} else {
				s.stderrTail = append(s.stderrTail, trimmed)
			}
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *claudeSession) readStdout(r io.Reader) {
	rd := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := rd.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			s.handleFrame(trimmed)
		}
		if err != nil {
			return
		}
	}
}

func (s *claudeSession) handleFrame(line string) {
	var msg map[string]any
	if json.Unmarshal([]byte(line), &msg) != nil {
		return
	}
	msgType, _ := msg["type"].(string)
	s.mu.Lock()
	emit := s.activeEmit
	s.mu.Unlock()
	if emit == nil {
		emit = func(StreamEvent) {}
	}

	switch msgType {
	case "system":
		subtype, _ := msg["subtype"].(string)
		if sid, _ := msg["session_id"].(string); sid != "" {
			s.mu.Lock()
			s.sessionID = sid
			s.mu.Unlock()
		}
		if subtype == "init" {
			model, _ := msg["model"].(string)
			emit(StreamEvent{Type: "session_init", SessionID: s.sessionID, Model: model})
		} else if subtype == "compact_boundary" {
			emit(StreamEvent{Type: "compaction", Text: "Contexto compactado pelo Claude."})
		}
	case "stream_event":
		ev, _ := msg["event"].(map[string]any)
		evType, _ := ev["type"].(string)
		if evType == "content_block_delta" {
			delta, _ := ev["delta"].(map[string]any)
			dt, _ := delta["type"].(string)
			switch dt {
			case "text_delta":
				txt, _ := delta["text"].(string)
				if txt != "" {
					s.mu.Lock()
					s.text.WriteString(txt)
					s.acted = true
					s.mu.Unlock()
					emit(StreamEvent{Type: "text_delta", Text: txt})
				}
			case "thinking_delta":
				th, _ := delta["thinking"].(string)
				if th != "" {
					s.mu.Lock()
					s.thinking.WriteString(th)
					s.mu.Unlock()
					emit(StreamEvent{Type: "thinking_delta", Thinking: th})
				}
			}
		}
	case "assistant":
		message, _ := msg["message"].(map[string]any)
		content, _ := message["content"].([]any)
		for _, rawBlock := range content {
			block, ok := rawBlock.(map[string]any)
			if !ok {
				continue
			}
			switch block["type"] {
			case "tool_use":
				id, _ := block["id"].(string)
				name, _ := block["name"].(string)
				args, _ := json.Marshal(block["input"])
				tc := ToolCallEvent{ID: id, Name: name, Server: "claude", Status: "running", Arguments: args}
				s.recordTool(tc)
				emit(StreamEvent{Type: "tool_start", ToolCall: &tc})
			case "text":
				if txt, _ := block["text"].(string); txt != "" {
					s.mu.Lock()
					if s.text.Len() == 0 {
						s.text.WriteString(txt)
						s.acted = true
						s.mu.Unlock()
						emit(StreamEvent{Type: "text_delta", Text: txt})
					} else {
						s.mu.Unlock()
					}
				}
			}
		}
	case "user":
		message, _ := msg["message"].(map[string]any)
		content, _ := message["content"].([]any)
		for _, rawBlock := range content {
			block, ok := rawBlock.(map[string]any)
			if !ok || block["type"] != "tool_result" {
				continue
			}
			id, _ := block["tool_use_id"].(string)
			isErr, _ := block["is_error"].(bool)
			status := "completed"
			if isErr {
				status = "failed"
			}
			resStr, _ := block["content"].(string)
			if resStr == "" {
				b, _ := json.Marshal(block["content"])
				resStr = string(b)
			}
			s.mu.Lock()
			existing := s.tools[id]
			existing.ID = id
			existing.Status = status
			existing.Result = resStr
			s.tools[id] = existing
			s.acted = true
			s.mu.Unlock()
			emit(StreamEvent{Type: "tool_done", ToolCall: &existing})
		}
	case "result":
		if sid, _ := msg["session_id"].(string); sid != "" {
			s.mu.Lock()
			s.sessionID = sid
			s.mu.Unlock()
		}
		var usage TurnUsage
		if u, ok := msg["usage"].(map[string]any); ok {
			usage.InputTokens = jsonInt64(u["input_tokens"])
			usage.OutputTokens = jsonInt64(u["output_tokens"])
			usage.CachedInputTokens = jsonInt64(u["cache_read_input_tokens"])
			usage.CacheCreationInput = jsonInt64(u["cache_creation_input_tokens"])
		}
		if cost, ok := msg["total_cost_usd"].(float64); ok {
			usage.CostUSD = cost
		}
		isErr, _ := msg["is_error"].(bool)
		resultText, _ := msg["result"].(string)
		s.mu.Lock()
		s.lastUsage = usage
		if !isErr && resultText != "" && s.text.Len() == 0 {
			s.text.WriteString(resultText)
			s.acted = true
			s.mu.Unlock()
			emit(StreamEvent{Type: "text_delta", Text: resultText})
		} else {
			s.mu.Unlock()
		}
		if isErr {
			errMsg := resultText
			if errMsg == "" {
				errMsg = "claude returned an error"
			}
			s.finishTurn(claudeTurnOutcome{
				err:          errors.New(errMsg),
				failureCause: ClassifyFailure("", errMsg),
			})
			return
		}
		s.finishTurn(claudeTurnOutcome{})
	}
}

func (s *claudeSession) recordTool(tc ToolCallEvent) {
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

func (s *claudeSession) finishTurn(outcome claudeTurnOutcome) {
	s.mu.Lock()
	ch := s.activeDone
	s.activeDone = nil
	s.activeEmit = nil
	s.lastUsed = time.Now()
	s.mu.Unlock()
	if ch != nil {
		ch <- outcome
		close(ch)
	}
}

func (s *claudeSession) sendUserFrame(text string) error {
	payload := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
		},
	}
	b, _ := json.Marshal(payload)
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.stdin.Write(b)
	return err
}

func (s *claudeSession) closeProcess() {
	_ = s.stdin.Close()
	select {
	case <-s.done:
		return
	case <-time.After(300 * time.Millisecond):
	}
	terminateProcessGroup(s.cmd, s.done, 2*time.Second)
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
	}
}

func (d *ClaudeDriver) RunTurn(ctx context.Context, acct AccountConfig, req TurnRequest, emit func(StreamEvent)) (TurnResult, error) {
	if emit == nil {
		emit = func(StreamEvent) {}
	}
	sess, err := d.getOrStartSession(acct, req)
	if err != nil {
		return TurnResult{}, err
	}

	doneCh := make(chan claudeTurnOutcome, 1)
	sess.mu.Lock()
	sess.text.Reset()
	sess.thinking.Reset()
	sess.tools = make(map[string]ToolCallEvent)
	sess.toolOrder = nil
	sess.acted = false
	sess.lastUsage = TurnUsage{}
	sess.activeEmit = emit
	sess.activeDone = doneCh
	sess.mu.Unlock()

	if err := sess.sendUserFrame(req.Prompt); err != nil {
		sess.finishTurn(claudeTurnOutcome{err: err, failureCause: FailureProviderUnavailable})
		return TurnResult{}, err
	}

	var outcome claudeTurnOutcome
	select {
	case outcome = <-doneCh:
	case <-ctx.Done():
		_ = d.Interrupt(context.Background(), req.SessionKey)
		outcome = claudeTurnOutcome{err: ctx.Err(), failureCause: FailureTimeout}
	}

	sess.mu.Lock()
	tools := make([]ToolCallEvent, 0, len(sess.toolOrder))
	for _, id := range sess.toolOrder {
		tools = append(tools, sess.tools[id])
	}
	res := TurnResult{
		NativeSessionID: sess.sessionID,
		Model:           req.Model,
		Text:            sess.text.String(),
		Thinking:        sess.thinking.String(),
		ToolCalls:       tools,
		Usage:           sess.lastUsage,
		ContextUsage:    sess.ctxUsage,
		Acted:           sess.acted,
	}
	sess.mu.Unlock()

	if outcome.err != nil {
		emit(StreamEvent{Type: "error", Error: outcome.err.Error(), FailureCause: outcome.failureCause})
		return res, outcome.err
	}
	emit(StreamEvent{Type: "done", SessionID: res.NativeSessionID, Model: req.Model, Usage: &res.Usage, Done: true})
	return res, nil
}

func (d *ClaudeDriver) Steer(_ context.Context, sessionKey, text string) error {
	d.mu.Lock()
	sess := d.sessions[sessionKey]
	d.mu.Unlock()
	if sess == nil {
		return errors.New("no active claude session to steer")
	}
	return sess.sendUserFrame(text)
}

func (d *ClaudeDriver) Interrupt(_ context.Context, sessionKey string) error {
	d.mu.Lock()
	sess := d.sessions[sessionKey]
	delete(d.sessions, sessionKey)
	d.mu.Unlock()
	if sess != nil {
		sess.closeProcess()
	}
	return nil
}

func (d *ClaudeDriver) Compact(_ context.Context, _ AccountConfig, sessionKey, nativeSessionID, _ string) (string, error) {
	// Send /compact slash prompt or rotate cleanly on next turn.
	d.mu.Lock()
	sess := d.sessions[sessionKey]
	d.mu.Unlock()
	if sess != nil {
		_ = sess.sendUserFrame("/compact")
	}
	return nativeSessionID, nil
}

func (d *ClaudeDriver) CloseSession(_ context.Context, sessionKey string) error {
	return d.Interrupt(context.Background(), sessionKey)
}

func (d *ClaudeDriver) Shutdown(_ context.Context) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	close(d.idleStop)
	all := make([]*claudeSession, 0, len(d.sessions))
	for _, s := range d.sessions {
		all = append(all, s)
	}
	d.sessions = make(map[string]*claudeSession)
	d.mu.Unlock()
	for _, s := range all {
		s.closeProcess()
	}
	return nil
}

func (d *ClaudeDriver) reapIdleLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-d.idleStop:
			return
		case <-ticker.C:
			now := time.Now()
			var stale []*claudeSession
			d.mu.Lock()
			for key, sess := range d.sessions {
				sess.mu.Lock()
				busy := sess.activeDone != nil
				idleFor := now.Sub(sess.lastUsed)
				sess.mu.Unlock()
				if !busy && idleFor > claudeIdleSessionTTL {
					stale = append(stale, sess)
					delete(d.sessions, key)
				}
			}
			d.mu.Unlock()
			for _, sess := range stale {
				sess.closeProcess()
			}
		}
	}
}

func jsonInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		x, _ := n.Int64()
		return x
	}
	return 0
}
