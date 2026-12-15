package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// OpenAICompatDriver speaks OpenAI-compatible `/v1/chat/completions` (streaming SSE)
// and bridges tool calls directly to LocalMcpBridge HTTP endpoints.
type OpenAICompatDriver struct {
	mu     sync.Mutex
	active map[string]context.CancelFunc
}

func NewOpenAICompatDriver() *OpenAICompatDriver {
	return &OpenAICompatDriver{
		active: make(map[string]context.CancelFunc),
	}
}

func (d *OpenAICompatDriver) ID() string { return ProviderOpenAICompat }

func (d *OpenAICompatDriver) Detect(ctx context.Context) ProviderDetection {
	found := ProbeLocalEndpoints(ctx)
	if len(found) > 0 {
		models := make([]ModelOption, 0)
		names := make([]string, 0, len(found))
		for _, f := range found {
			names = append(names, f.Name)
			models = append(models, f.Models...)
		}
		return ProviderDetection{
			ProviderID: ProviderOpenAICompat,
			Name:       "OpenAI-Compat / Local (Ollama, LM Studio)",
			Installed:  true,
			Endpoint:   found[0].Endpoint,
			LoggedIn:   true,
			AuthDetail: strings.Join(names, ", "),
			Models:     models,
		}
	}
	return ProviderDetection{
		ProviderID: ProviderOpenAICompat,
		Name:       "OpenAI-Compat / Local (Ollama, LM Studio)",
		Installed:  false,
		Notes:      "Configure um endpoint OpenAI-compatível (Ollama, LM Studio, OpenRouter, DeepSeek).",
	}
}

func (d *OpenAICompatDriver) AccountStatus(ctx context.Context, acct AccountConfig) (AccountStatus, error) {
	out := AccountStatus{ProviderID: ProviderOpenAICompat, AccountID: acct.ID}
	models, err := d.ListModels(ctx, acct)
	if err != nil {
		out.Error = err.Error()
		return out, err
	}
	out.LoggedIn = len(models) > 0 || acct.EndpointURL != ""
	out.AuthMethod = "endpoint"
	return out, nil
}

func (d *OpenAICompatDriver) ListModels(ctx context.Context, acct AccountConfig) ([]ModelOption, error) {
	ep := strings.TrimRight(strings.TrimSpace(acct.EndpointURL), "/")
	if ep == "" {
		found := ProbeLocalEndpoints(ctx)
		var all []ModelOption
		for _, f := range found {
			all = append(all, f.Models...)
		}
		return all, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep+"/models", nil)
	if err != nil {
		return nil, err
	}
	if acct.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+acct.APIKey)
	}
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d from %s/models", resp.StatusCode, ep)
	}
	var wire struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&wire); err != nil {
		return nil, err
	}
	out := make([]ModelOption, 0, len(wire.Data))
	for _, m := range wire.Data {
		if m.ID != "" {
			out = append(out, ModelOption{ID: m.ID, Name: m.ID, ProviderID: ProviderOpenAICompat})
		}
	}
	return out, nil
}

func (d *OpenAICompatDriver) StartSignIn(_ context.Context, acct AccountConfig, _ string) (SignInResult, error) {
	return SignInResult{
		Method:    "endpoint",
		Completed: acct.EndpointURL != "",
		Message:   "Endpoint OpenAI-compatível configurado.",
	}, nil
}

type openAIToolBinding struct {
	spec     MCPServerSpec
	toolName string
}

func fetchMCPBridgeTools(ctx context.Context, specs []MCPServerSpec) ([]map[string]any, map[string]openAIToolBinding) {
	var tools []map[string]any
	bindings := make(map[string]openAIToolBinding)
	client := &http.Client{Timeout: 10 * time.Second}
	for _, s := range specs {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/list",
			"params":  map[string]any{},
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, bytes.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if s.BearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+s.BearerToken)
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var wire struct {
			Result struct {
				Tools []struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					InputSchema json.RawMessage `json:"inputSchema"`
				} `json:"tools"`
			} `json:"result"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&wire)
		resp.Body.Close()
		for _, t := range wire.Result.Tools {
			var params any
			if json.Unmarshal(t.InputSchema, &params) != nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  params,
				},
			})
			bindings[t.Name] = openAIToolBinding{spec: s, toolName: t.Name}
		}
	}
	return tools, bindings
}

func callMCPBridgeTool(ctx context.Context, binding openAIToolBinding, argsJSON string) string {
	var argsObj any = map[string]any{}
	if strings.TrimSpace(argsJSON) != "" {
		_ = json.Unmarshal([]byte(argsJSON), &argsObj)
	}
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      binding.toolName,
			"arguments": argsObj,
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, binding.spec.URL, bytes.NewReader(body))
	if err != nil {
		return "error: " + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	if binding.spec.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+binding.spec.BearerToken)
	}
	resp, err := (&http.Client{Timeout: 180 * time.Second}).Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	var wire struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&wire); err != nil {
		return "error decoding tool result"
	}
	var out strings.Builder
	for _, c := range wire.Result.Content {
		out.WriteString(c.Text)
	}
	return out.String()
}

func (d *OpenAICompatDriver) RunTurn(ctx context.Context, acct AccountConfig, req TurnRequest, emit func(StreamEvent)) (TurnResult, error) {
	if emit == nil {
		emit = func(StreamEvent) {}
	}
	ep := strings.TrimRight(strings.TrimSpace(acct.EndpointURL), "/")
	if ep == "" {
		detected := ProbeLocalEndpoints(ctx)
		if len(detected) > 0 {
			ep = detected[0].Endpoint
		}
	}
	if ep == "" {
		return TurnResult{}, errors.New("openai_compat endpoint_url is required")
	}

	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.mu.Lock()
	d.active[req.SessionKey] = cancel
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.active, req.SessionKey)
		d.mu.Unlock()
	}()

	model := strings.TrimSpace(req.Model)
	// Ciatto-managed MLX bindings use a stable logical ID in the Bot database.
	// The loopback server advertises the exact pinned local model path; resolve
	// that path only on the paired runner so host filesystem details never need
	// to become the product-level model identifier.
	if strings.HasPrefix(model, "ciatto-mlx/") {
		models, err := d.ListModels(turnCtx, acct)
		if err != nil || len(models) == 0 {
			return TurnResult{}, errors.New("ciatto MLX model is not ready on the paired runner")
		}
		model = models[0].ID
	}
	if model == "" {
		models, err := d.ListModels(turnCtx, acct)
		if err == nil && len(models) > 0 {
			model = models[0].ID
		}
	}
	if model == "" {
		return TurnResult{}, errors.New("no model selected or discovered on endpoint")
	}

	tools, bindings := fetchMCPBridgeTools(turnCtx, req.MCPServers)
	messages := make([]map[string]any, 0, 8)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": req.SystemPrompt})
	}
	messages = append(messages, map[string]any{"role": "user", "content": req.Prompt})

	var totalText, totalThinking strings.Builder
	var allTools []ToolCallEvent
	var totalUsage TurnUsage
	acted := false
	client := &http.Client{Timeout: 4 * time.Minute}

	for round := 0; round < 10; round++ {
		payload := map[string]any{
			"model":          model,
			"messages":       messages,
			"stream":         true,
			"stream_options": map[string]any{"include_usage": true},
		}
		if len(tools) > 0 {
			payload["tools"] = tools
		}
		b, _ := json.Marshal(payload)
		httpReq, err := http.NewRequestWithContext(turnCtx, http.MethodPost, ep+"/chat/completions", bytes.NewReader(b))
		if err != nil {
			return TurnResult{Text: totalText.String(), Acted: acted}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if acct.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+acct.APIKey)
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			cause := ClassifyFailure("", err.Error())
			emit(StreamEvent{Type: "error", Error: err.Error(), FailureCause: cause})
			return TurnResult{Text: totalText.String(), Acted: acted}, err
		}
		if resp.StatusCode >= 400 {
			rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
			resp.Body.Close()
			errMsg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
			cause := ClassifyFailure("", errMsg)
			emit(StreamEvent{Type: "error", Error: errMsg, FailureCause: cause})
			return TurnResult{Text: totalText.String(), Acted: acted}, errors.New(errMsg)
		}

		type pendingTool struct {
			id   string
			name string
			args strings.Builder
		}
		pendingTools := make(map[int]*pendingTool)
		var roundText strings.Builder

		rd := bufio.NewReaderSize(resp.Body, 64*1024)
		for {
			line, readErr := rd.ReadString('\n')
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "data:") {
				data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if data == "[DONE]" {
					break
				}
				var chunk struct {
					Choices []struct {
						Delta struct {
							Content          string `json:"content"`
							Reasoning        string `json:"reasoning"`
							ReasoningContent string `json:"reasoning_content"`
							ToolCalls        []struct {
								Index    int    `json:"index"`
								ID       string `json:"id"`
								Function struct {
									Name      string `json:"name"`
									Arguments string `json:"arguments"`
								} `json:"function"`
							} `json:"tool_calls"`
						} `json:"delta"`
					} `json:"choices"`
					Usage *struct {
						PromptTokens     int64 `json:"prompt_tokens"`
						CompletionTokens int64 `json:"completion_tokens"`
					} `json:"usage"`
				}
				if json.Unmarshal([]byte(data), &chunk) == nil {
					if chunk.Usage != nil {
						totalUsage.InputTokens += chunk.Usage.PromptTokens
						totalUsage.OutputTokens += chunk.Usage.CompletionTokens
					}
					for _, ch := range chunk.Choices {
						if th := ch.Delta.ReasoningContent; th != "" {
							totalThinking.WriteString(th)
							emit(StreamEvent{Type: "thinking_delta", Thinking: th})
						} else if th := ch.Delta.Reasoning; th != "" {
							totalThinking.WriteString(th)
							emit(StreamEvent{Type: "thinking_delta", Thinking: th})
						}
						if ch.Delta.Content != "" {
							roundText.WriteString(ch.Delta.Content)
							totalText.WriteString(ch.Delta.Content)
							acted = true
							emit(StreamEvent{Type: "text_delta", Text: ch.Delta.Content})
						}
						for _, tc := range ch.Delta.ToolCalls {
							pt := pendingTools[tc.Index]
							if pt == nil {
								pt = &pendingTool{id: tc.ID, name: tc.Function.Name}
								pendingTools[tc.Index] = pt
							}
							if tc.ID != "" {
								pt.id = tc.ID
							}
							if tc.Function.Name != "" {
								pt.name = tc.Function.Name
							}
							pt.args.WriteString(tc.Function.Arguments)
						}
					}
				}
			}
			if readErr != nil {
				break
			}
		}
		resp.Body.Close()

		if len(pendingTools) == 0 {
			break
		}
		acted = true
		assistantToolCalls := make([]map[string]any, 0, len(pendingTools))
		toolMsgs := make([]map[string]any, 0, len(pendingTools))
		for idx := 0; idx < len(pendingTools); idx++ {
			pt := pendingTools[idx]
			if pt == nil {
				continue
			}
			if pt.id == "" {
				pt.id = fmt.Sprintf("call_%d_%d", round, idx)
			}
			argsStr := pt.args.String()
			ev := ToolCallEvent{
				ID:        pt.id,
				Name:      pt.name,
				Server:    ProviderOpenAICompat,
				Status:    "running",
				Arguments: json.RawMessage(argsStr),
			}
			emit(StreamEvent{Type: "tool_start", ToolCall: &ev})
			resultText := "Tool not found"
			if b, ok := bindings[pt.name]; ok {
				resultText = callMCPBridgeTool(turnCtx, b, argsStr)
			}
			ev.Status = "completed"
			ev.Result = resultText
			allTools = append(allTools, ev)
			emit(StreamEvent{Type: "tool_done", ToolCall: &ev})

			assistantToolCalls = append(assistantToolCalls, map[string]any{
				"id":   pt.id,
				"type": "function",
				"function": map[string]any{
					"name":      pt.name,
					"arguments": argsStr,
				},
			})
			toolMsgs = append(toolMsgs, map[string]any{
				"role":         "tool",
				"tool_call_id": pt.id,
				"content":      resultText,
			})
		}
		messages = append(messages, map[string]any{
			"role":       "assistant",
			"content":    roundText.String(),
			"tool_calls": assistantToolCalls,
		})
		messages = append(messages, toolMsgs...)
	}

	emit(StreamEvent{Type: "done", Model: model, Usage: &totalUsage, Done: true})
	return TurnResult{
		Model:     model,
		Text:      totalText.String(),
		Thinking:  totalThinking.String(),
		ToolCalls: allTools,
		Usage:     totalUsage,
		Acted:     acted,
	}, nil
}

func (d *OpenAICompatDriver) Steer(_ context.Context, _ string, _ string) error {
	return errors.New("openai_compat does not support mid-turn steer")
}

func (d *OpenAICompatDriver) Interrupt(_ context.Context, sessionKey string) error {
	d.mu.Lock()
	cancel := d.active[sessionKey]
	delete(d.active, sessionKey)
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (d *OpenAICompatDriver) Compact(_ context.Context, _ AccountConfig, _ string, nativeSessionID, _ string) (string, error) {
	return nativeSessionID, nil
}

func (d *OpenAICompatDriver) CloseSession(_ context.Context, sessionKey string) error {
	return d.Interrupt(context.Background(), sessionKey)
}

func (d *OpenAICompatDriver) Shutdown(_ context.Context) error {
	d.mu.Lock()
	all := make([]context.CancelFunc, 0, len(d.active))
	for _, fn := range d.active {
		all = append(all, fn)
	}
	d.active = make(map[string]context.CancelFunc)
	d.mu.Unlock()
	for _, fn := range all {
		fn()
	}
	return nil
}
