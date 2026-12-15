package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

func (a *application) streamReplyV2(ctx context.Context, who actor, t task, m *Message, input string, maxOutputTokens int) (err error) {
	start := time.Now()
	modelAlias := modelAliasForTaskPhaseV2(t, "final", input)
	modelResolved, provider, requestID, inferenceID := "", "", "", ""
	var inputTokens, promptTokensRaw, cachedInputTokens, cacheCreationInputTokens, outputTokens, costMicros int64
	costKnown := false
	success := false
	defer func() {
		recordCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		a.recordAIRun(recordCtx, t, "final", modelAlias, modelResolved, provider, requestID, inferenceID, time.Since(start), len(input), len(m.Content), inputTokens, promptTokensRaw, cachedInputTokens, cacheCreationInputTokens, outputTokens, costMicros, costKnown, success)
	}()

	if maxOutputTokens <= 0 || maxOutputTokens > 3600 {
		maxOutputTokens = 3600
	}
	body, _ := json.Marshal(map[string]any{
		"model": modelAlias, "input": input, "max_output_tokens": maxOutputTokens,
		"metadata":                   map[string]string{"surface": "ciatto-bot", "bot_id": t.BotID, "phase": "final"},
		"prompt_cache_key":           promptCacheKeyV2(t, "final", modelAlias),
		"prompt_cache_prefix_bytes":  promptCachePrefixBytesV2(input, "final"),
		"prompt_cache_explicit_only": true,
	})
	aiToken, e := a.aiBearer(ctx)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", a.cfg.gatewayURL+"/v1/generate/stream", bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+aiToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Idempotency-Key", t.ID+":reply")
	applyAIWorkspaceHeader(withAIWorkspace(ctx, t.Workspace), req)

	resp, e := newAIGatewayClient(150 * time.Second).Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	modelResolved = strings.TrimSpace(resp.Header.Get("X-Ciatto-Model"))
	provider = strings.TrimSpace(resp.Header.Get("X-Ciatto-Provider"))
	requestID = strings.TrimSpace(resp.Header.Get("X-Request-ID"))
	if resp.StatusCode != 200 {
		return a.enrichAIQuotaError(ctx, readAIResponseError(resp))
	}

	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 2<<20))
	scanner.Buffer(make([]byte, 4096), 256<<10)
	lastSave := time.Now()
	done := false

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var event map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &event) != nil {
			return errors.New("invalid stream")
		}
		eventType, _ := event["type"].(string)
		switch eventType {
		case "delta":
			delta, _ := event["delta"].(string)
			m.Content += delta
		case "done":
			done = true
			response, _ := event["response"].(map[string]any)
			if m.Content == "" {
				m.Content, _ = response["output"].(string)
			}
			inferenceID, _ = response["id"].(string)
			if resolved, _ := response["provider_model"].(string); strings.TrimSpace(resolved) != "" {
				modelResolved = strings.TrimSpace(resolved)
			} else if modelResolved == "" {
				modelResolved, _ = response["model"].(string)
			}
			if provider == "" {
				provider, _ = response["provider"].(string)
			}
			inputTokens = numberInt64(response["input_tokens"])
			promptTokensRaw = numberInt64(response["prompt_tokens_raw"])
			cachedInputTokens = numberInt64(response["cached_input_tokens"])
			cacheCreationInputTokens = numberInt64(response["cache_creation_input_tokens"])
			outputTokens = numberInt64(response["output_tokens"])
			if usage, ok := response["usage"].(map[string]any); ok {
				if inputTokens == 0 {
					inputTokens = numberInt64(usage["input_tokens"])
				}
				if promptTokensRaw == 0 {
					promptTokensRaw = numberInt64(usage["prompt_tokens_raw"])
				}
				if cachedInputTokens == 0 {
					cachedInputTokens = numberInt64(usage["cached_input_tokens"])
				}
				if cacheCreationInputTokens == 0 {
					cacheCreationInputTokens = numberInt64(usage["cache_creation_input_tokens"])
				}
				if outputTokens == 0 {
					outputTokens = numberInt64(usage["output_tokens"])
				}
			}
			costMicros, costKnown = costTelemetry(response)
		case "error":
			return errors.New("AI stream failed")
		}

		if len(m.Content) > 64000 {
			return errors.New("response exceeds limit")
		}
		// Enterprise presentation firewall: buffer model output until it is complete and validated.
		// Planner/control JSON must never be emitted incrementally to the user.
		_ = lastSave
	}

	if e = scanner.Err(); e != nil {
		return e
	}
	if !done || m.Content == "" {
		return errors.New("incomplete stream")
	}
	if safe, ok := presentationSafe(m.Content); ok {
		m.Content = safe
	} else {
		unsafe := m.Content
		repairPrompt := input + "\n\nA resposta interna abaixo foi bloqueada por conter formato de control-plane. Converta o resultado para uma resposta natural ao usuário, sem JSON de ação, sem tool call e sem mencionar este reparo.\nRESPOSTA_INTERNA_BLOQUEADA:\n" + unsafe
		repaired, repairErr := a.generateForTaskV2(ctx, t, repairPrompt, t.ID+":presentation-repair", "presentation_repair", 1800)
		if repairErr == nil {
			if safeRepair, ok := presentationSafe(repaired); ok {
				m.Content = safeRepair
			} else {
				m.Content = "Não consegui apresentar o resultado desta execução com segurança. Nenhuma nova ação foi executada."
			}
		} else {
			m.Content = "Não consegui apresentar o resultado desta execução com segurança. Nenhuma nova ação foi executada."
		}
	}
	success = true
	return nil
}
