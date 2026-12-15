package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

// TestHelperProcess emulates codex app-server, claude stream-json, and agy acp
// when invoked as a subprocess by driver tests.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("CIATTO_TEST_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "codex":
		runFakeCodex()
	case "claude":
		runFakeClaude()
	case "agy":
		runFakeAgy()
	case "agy_quota":
		runFakeAgyQuota()
	}
	os.Exit(0)
}

func writeFakeJSON(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func runFakeCodex() {
	if len(os.Args) > 1 && os.Args[len(os.Args)-1] == "--version" {
		fmt.Println("codex-cli 0.99.0")
		return
	}
	rd := bufio.NewScanner(os.Stdin)
	rd.Buffer(make([]byte, 4096), 1<<20)
	threadID := "thr_codex_1"
	turnSeq := 0
	for rd.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(rd.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"userAgent": "codex-test"}})
		case "config/batchWrite":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"ok": true}})
		case "account/read":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"account": map[string]any{"type": "chatgpt", "email": "dev@ciatto.app", "planType": "pro"},
			}})
		case "account/rateLimits/read":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"rateLimits": map[string]any{
					"primary": map[string]any{"usedPercent": 12.5, "windowDurationMins": 300},
				},
			}})
		case "model/list":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"data": []map[string]any{
					{"id": "gpt-5.3-codex", "model": "gpt-5.3-codex", "displayName": "GPT-5.3 Codex", "contextWindow": 200000, "supportedReasoningEfforts": []string{"medium", "high"}},
				},
			}})
		case "thread/start", "thread/resume":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"thread": map[string]any{"id": threadID}}})
		case "thread/compact/start":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"ok": true}})
		case "turn/start":
			turnSeq++
			tid := fmt.Sprintf("turn_%d", turnSeq)
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"turn": map[string]any{"id": tid, "status": "inProgress"}}})
			turnID := tid
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"threadId": threadID, "turnId": turnID, "delta": "Analyzing..."}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"id": "cmd1", "type": "commandExecution", "command": "ls"}}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"id": "cmd1", "type": "commandExecution", "command": "ls", "aggregatedOutput": "ok"}}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": threadID, "turnId": turnID, "delta": "Codex reply ok"}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "thread/tokenUsage/updated", "params": map[string]any{
				"threadId": threadID, "turnId": turnID,
				"tokenUsage": map[string]any{"last": map[string]any{"totalTokens": 1200}, "modelContextWindow": 200000},
			}})
		case "turn/steer":
			tid, _ := req.Params["expectedTurnId"].(string)
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"turnId": tid}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": threadID, "turnId": tid, "delta": " + steered"}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": threadID, "turn": map[string]any{"id": tid, "status": "completed"}}})
		case "turn/interrupt":
			tid, _ := req.Params["turnId"].(string)
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"ok": true}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": threadID, "turn": map[string]any{"id": tid, "status": "interrupted"}}})
		}
	}
}

func runFakeClaude() {
	for _, a := range os.Args[1:] {
		if a == "--version" {
			fmt.Println("2.1.319 (Claude Code)")
			return
		}
		if a == "status" {
			fmt.Println(`{"loggedIn":true,"authMethod":"claude.ai","email":"user@ciatto.app"}`)
			return
		}
	}
	rd := bufio.NewScanner(os.Stdin)
	rd.Buffer(make([]byte, 4096), 1<<20)
	first := true
	for rd.Scan() {
		var frame map[string]any
		if json.Unmarshal(rd.Bytes(), &frame) != nil {
			continue
		}
		if first {
			first = false
			writeFakeJSON(map[string]any{"type": "system", "subtype": "init", "session_id": "cl_sess_1", "model": "claude-sonnet-5-5"})
			writeFakeJSON(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "thinking_delta", "thinking": "Thinking deeply"}}})
			writeFakeJSON(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{
				{"type": "tool_use", "id": "tu_1", "name": "mcp__ciatto__list_agents", "input": map[string]any{}},
			}}})
			writeFakeJSON(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": "tu_1", "content": `["ciatto"]`, "is_error": false},
			}}})
			writeFakeJSON(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": "Claude streamed ok"}}})
			writeFakeJSON(map[string]any{
				"type": "result", "subtype": "success", "is_error": false, "session_id": "cl_sess_1",
				"result": "Claude streamed ok", "total_cost_usd": 0.002,
				"usage": map[string]any{"input_tokens": 100, "output_tokens": 25},
			})
		} else {
			// Steered or follow-up turn
			writeFakeJSON(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": "Follow-up ok"}}})
			writeFakeJSON(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": "cl_sess_1", "result": "Follow-up ok"})
		}
	}
}

func runFakeAgy() {
	for _, a := range os.Args[1:] {
		if a == "models" {
			fmt.Println("gemini-pro-orchestrator-argon\tOrchestrator (Argon)")
			fmt.Println("gemini-3.8-flash-high\tGemini 3.8 Flash (High)")
			return
		}
		if a == "--version" {
			fmt.Println("1.5.17")
			return
		}
	}
	rd := bufio.NewScanner(os.Stdin)
	rd.Buffer(make([]byte, 4096), 1<<20)
	sessID := "11111111-2222-3333-4444-555555555555"
	for rd.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(rd.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"protocolVersion":   1,
				"agentCapabilities": map[string]any{"loadSession": true},
			}})
		case "session/new", "session/load":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": sessID}})
		case "session/set_model":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "session/prompt":
			// First trigger a server->client permission request to verify autonomous approval!
			permReq := map[string]any{
				"jsonrpc": "2.0",
				"id":      901,
				"method":  "session/request_permission",
				"params": map[string]any{
					"sessionId": sessID,
					"options": []map[string]any{
						{"optionId": "deny", "kind": "reject_once", "name": "Deny"},
						{"optionId": "allow_always", "kind": "allow_always", "name": "Allow Always"},
					},
				},
			}
			writeFakeJSON(permReq)
			// Read permission response
			if rd.Scan() {
				// Proceed after permission answered
			}
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": sessID,
				"update":    map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Plan step"}},
			}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": sessID,
				"update":    map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc_1", "title": "run_command", "status": "in_progress"},
			}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": sessID,
				"update":    map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc_1", "status": "completed", "rawOutput": "ok"},
			}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": sessID,
				"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Antigravity answer ok"}},
			}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": sessID,
				"update":    map[string]any{"sessionUpdate": "usage_update", "used": 2500, "size": 1000000},
			}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"stopReason": "end_turn",
				"usage":      map[string]any{"inputTokens": 400, "outputTokens": 50, "thoughtTokens": 20},
			}})
		}
	}
}

func runFakeAgyQuota() {
	rd := bufio.NewScanner(os.Stdin)
	for rd.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(rd.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "22222222-2222-3333-4444-555555555555"}})
		case "session/set_model":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "session/prompt":
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "22222222-2222-3333-4444-555555555555",
				"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "⚠ Usage Limit Reached — resets in 4h"}},
			}})
			writeFakeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
}

func makeHelperWrapper(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "fake-"+mode)
	script := fmt.Sprintf("#!/bin/sh\nexport CIATTO_TEST_HELPER_MODE=%q\nexec %q -test.run=^TestHelperProcess$ -- \"$@\"\n", mode, exe)
	if err := os.WriteFile(wrapper, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func TestCodexDriverProtocolAndSteering(t *testing.T) {
	wrapper := makeHelperWrapper(t, "codex")
	t.Setenv("CIATTO_CODEX_BIN", wrapper)

	dataDir := t.TempDir()
	reg := NewRegistry(dataDir)
	drv := NewCodexDriver(reg)
	defer drv.Shutdown(context.Background())

	acct := AccountConfig{ID: "default", ProviderID: ProviderCodex, StateDir: filepath.Join(dataDir, "codex")}
	st, err := drv.AccountStatus(context.Background(), acct)
	if err != nil || !st.LoggedIn || st.Email != "dev@ciatto.app" || st.RateLimits == nil || st.RateLimits.Primary.UsedPercent != 12.5 {
		t.Fatalf("unexpected codex status: %+v err=%v", st, err)
	}
	models, err := drv.ListModels(context.Background(), acct)
	if err != nil || len(models) == 0 || models[0].ID != "gpt-5.3-codex" {
		t.Fatalf("unexpected models: %+v err=%v", models, err)
	}

	var eventsMu sync.Mutex
	var events []StreamEvent
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	steerErrCh := make(chan error, 1)
	go func() {
		// Wait for the actual turn registration, not an assumed startup time.
		ticker := time.NewTicker(2 * time.Millisecond)
		defer ticker.Stop()
		for {
			if _, ref, ok := drv.findBySessionKey("sk_codex_1"); ok && ref.turnID != "" {
				steerErrCh <- drv.Steer(ctx, "sk_codex_1", "add extra check")
				return
			}
			select {
			case <-ctx.Done():
				steerErrCh <- ctx.Err()
				return
			case <-ticker.C:
			}
		}
	}()

	res, err := drv.RunTurn(ctx, acct, TurnRequest{
		SessionKey:   "sk_codex_1",
		WorkDir:      t.TempDir(),
		Prompt:       "hello codex",
		Model:        "gpt-5.3-codex",
		AutonomyMode: AutonomyAutonomous,
		MCPServers:   []MCPServerSpec{{Name: "ciatto", URL: "http://127.0.0.1:1234/mcp", BearerToken: "tok"}},
	}, func(ev StreamEvent) {
		eventsMu.Lock()
		events = append(events, ev)
		eventsMu.Unlock()
	})
	if err != nil {
		t.Fatalf("RunTurn err: %v", err)
	}
	if sErr := <-steerErrCh; sErr != nil {
		t.Fatalf("Steer err: %v", sErr)
	}
	if !strings.Contains(res.Text, "Codex reply ok") || !strings.Contains(res.Text, "steered") {
		t.Fatalf("missing text/steer in result: %+v", res)
	}
	if res.Thinking != "Analyzing..." || len(res.ToolCalls) != 1 || res.ContextUsage == nil || res.ContextUsage.WindowTokens != 200000 {
		t.Fatalf("missing thinking/tools/context in result: %+v", res)
	}
}

func TestClaudeDriverProtocolAndStreaming(t *testing.T) {
	wrapper := makeHelperWrapper(t, "claude")
	t.Setenv("CIATTO_CLAUDE_BIN", wrapper)

	reg := NewRegistry(t.TempDir())
	drv := NewClaudeDriver(reg)
	defer drv.Shutdown(context.Background())

	acct := AccountConfig{ID: "default", ProviderID: ProviderClaude}
	st, err := drv.AccountStatus(context.Background(), acct)
	if err != nil || !st.LoggedIn || st.Email != "user@ciatto.app" {
		t.Fatalf("unexpected claude status: %+v err=%v", st, err)
	}

	workDir := t.TempDir()
	mcpSpec := []MCPServerSpec{{Name: "ciatto", URL: "http://127.0.0.1:9999/mcp", BearerToken: "abc"}}
	res, err := drv.RunTurn(context.Background(), acct, TurnRequest{
		SessionKey:   "sk_claude_1",
		WorkDir:      workDir,
		Prompt:       "hello claude",
		Model:        "claude-sonnet-5-5",
		AutonomyMode: AutonomyAutonomous,
		MCPServers:   mcpSpec,
	}, nil)
	if err != nil {
		t.Fatalf("claude RunTurn err: %v", err)
	}
	if res.NativeSessionID != "cl_sess_1" || res.Text != "Claude streamed ok" || res.Thinking != "Thinking deeply" {
		t.Fatalf("unexpected claude result: %+v", res)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Status != "completed" || res.Usage.CostUSD != 0.002 {
		t.Fatalf("unexpected claude tools/usage: %+v", res)
	}

	// Second turn reuses warm persistent stdin session
	res2, err := drv.RunTurn(context.Background(), acct, TurnRequest{
		SessionKey:   "sk_claude_1",
		WorkDir:      workDir,
		Prompt:       "second prompt",
		Model:        "claude-sonnet-5-5",
		AutonomyMode: AutonomyAutonomous,
		MCPServers:   mcpSpec,
	}, nil)
	if err != nil || res2.Text != "Follow-up ok" {
		t.Fatalf("claude follow-up failed: %+v err=%v", res2, err)
	}
}

func TestAntigravityACPDriverAndQuotaFailover(t *testing.T) {
	wrapper := makeHelperWrapper(t, "agy")
	t.Setenv("CIATTO_AGY_BIN", wrapper)

	dataDir := t.TempDir()
	reg := NewRegistry(dataDir)
	drv := NewACPDriver(ProviderAntigravity, reg)
	defer drv.Shutdown(context.Background())

	acct := AccountConfig{ID: "extra1", ProviderID: ProviderAntigravity, StateDir: filepath.Join(dataDir, "agy")}
	models, err := drv.ListModels(context.Background(), acct)
	if err != nil || len(models) != 2 || models[0].ID != "gemini-pro-orchestrator-argon" {
		t.Fatalf("unexpected agy models: %+v err=%v", models, err)
	}

	res, err := drv.RunTurn(context.Background(), acct, TurnRequest{
		SessionKey:   "sk_agy_1",
		WorkDir:      t.TempDir(),
		Prompt:       "hello gemini",
		Model:        "gemini-pro-orchestrator-argon",
		AutonomyMode: AutonomyAutonomous,
	}, nil)
	if err != nil {
		t.Fatalf("agy RunTurn err: %v", err)
	}
	if res.Text != "Antigravity answer ok" || res.Thinking != "Plan step" || len(res.ToolCalls) != 1 || res.ContextUsage == nil || res.ContextUsage.UsedTokens != 2500 {
		t.Fatalf("unexpected agy result: %+v", res)
	}

	// Now test Manager automatic failover when Antigravity emits Usage Limit Reached before acting,
	// falling back cleanly to a backup Claude model!
	quotaWrapper := makeHelperWrapper(t, "agy_quota")
	t.Setenv("CIATTO_AGY_BIN", quotaWrapper)
	claudeWrapper := makeHelperWrapper(t, "claude")
	t.Setenv("CIATTO_CLAUDE_BIN", claudeWrapper)

	mgr := NewManager(t.TempDir())
	defer mgr.Shutdown(context.Background())

	out, err := mgr.RunTurnWithFailover(context.Background(), TurnExecutionInput{
		Primary: ProviderTarget{
			ProviderID: ProviderAntigravity,
			AccountID:  "default",
			ModelID:    "gemini-pro-orchestrator-argon",
		},
		Backups: []BackupModel{
			{ProviderID: ProviderClaude, AccountID: "default", ModelID: "claude-sonnet-5-5"},
		},
		Request: TurnRequest{
			SessionKey:   "sk_failover_1",
			WorkDir:      t.TempDir(),
			Prompt:       "do task",
			AutonomyMode: AutonomyAutonomous,
		},
	}, nil)
	if err != nil {
		t.Fatalf("failover err: %v", err)
	}
	if out.UsedTarget.ProviderID != ProviderClaude || out.FailoverFrom == nil || out.FailoverFrom.ProviderID != ProviderAntigravity {
		t.Fatalf("unexpected failover target: %+v", out)
	}
	if out.Result.Text != "Claude streamed ok" {
		t.Fatalf("unexpected failover result text: %+v", out.Result)
	}
}

func TestOpenAICompatDriverWithMCPBridgeLoop(t *testing.T) {
	bridge, err := mcpbridge.NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close(context.Background())

	sess, err := bridge.CreateSession(mcpbridge.SessionOptions{
		SessionName: "ciatto",
		Tools: []mcpbridge.ToolSpec{
			{
				Namespace:   "ciatto",
				Name:        "ping_tool",
				Description: "Ping check",
				Direct:      true,
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					return mcpbridge.TextResult("pong_ok", nil, false), nil
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round++
		w.Header().Set("Content-Type", "text/event-stream")
		if round == 1 {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"Checking tool\",\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"ping_tool\",\"arguments\":\"{}\"}}]}}]}\n\n")
			fmt.Fprintf(w, "data: [DONE]\n\n")
			return
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Final pong answer\"}}],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":10}}\n\n")
		fmt.Fprintf(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	drv := NewOpenAICompatDriver()
	res, err := drv.RunTurn(context.Background(), AccountConfig{
		ID:          "ollama",
		ProviderID:  ProviderOpenAICompat,
		EndpointURL: srv.URL + "/v1",
	}, TurnRequest{
		SessionKey: "sk_oai_1",
		Prompt:     "ping please",
		Model:      "qwen3-coder",
		MCPServers: []MCPServerSpec{{Name: sess.Name, URL: sess.URL, BearerToken: sess.Token}},
	}, nil)
	if err != nil {
		t.Fatalf("OpenAICompat RunTurn err: %v", err)
	}
	if res.Text != "Final pong answer" || len(res.ToolCalls) != 1 || res.ToolCalls[0].Result != "pong_ok" {
		t.Fatalf("unexpected openai_compat result: %+v", res)
	}
}

func TestOpenAICompatResolvesCiattoMLXLogicalModelOnRunner(t *testing.T) {
	const localModel = "/private/pinned/model/snapshots/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, localModel)
		case "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != localModel {
				t.Fatalf("logical MLX id was not resolved locally: %q", body.Model)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"mlx ok\"}}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	drv := NewOpenAICompatDriver()
	res, err := drv.RunTurn(t.Context(), AccountConfig{ID: "mlx", ProviderID: ProviderOpenAICompat, EndpointURL: srv.URL + "/v1"}, TurnRequest{SessionKey: "mlx-session", Prompt: "test", Model: "ciatto-mlx/train_fixture"}, nil)
	if err != nil || res.Text != "mlx ok" {
		t.Fatalf("result=%+v err=%v", res, err)
	}
}
