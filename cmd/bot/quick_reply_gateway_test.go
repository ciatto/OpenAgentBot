package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

func TestQuickReplyUsesNativeAIWithTenantBoundHeader(t *testing.T) {
	const ws = "ws_quick_gateway_test"
	const input = "Qual é 17 vezes 23?"
	var gatewayCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayCalls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/generate" {
			t.Errorf("wrong quick-reply route: %s %s", r.Method, r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-service-bearer" {
			t.Errorf("service auth missing")
		}
		expected, _ := withAIWorkspace(context.Background(), ws).Value(aiWorkspaceContextKey{}).(string)
		if scope := r.Header.Get(aiWorkspaceHeader); scope != expected || !strings.HasPrefix(scope, "cbw_") || strings.Contains(scope, ws) {
			t.Errorf("tenant scope not opaque or missing")
		}
		if r.Header.Get("Idempotency-Key") == "" {
			t.Errorf("missing per-turn idempotency key")
		}
		var req struct {
			Model     string `json:"model"`
			Input     string `json:"input"`
			MaxTokens int    `json:"max_output_tokens"`
			Metadata  struct {
				Phase string `json:"phase"`
			} `json:"metadata"`
			CacheExplicitOnly bool `json:"prompt_cache_explicit_only"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("gateway request decode: %v", err)
		}
		if req.Model == "" || req.Metadata.Phase != "quick_reply" || req.MaxTokens != 320 ||
			!strings.Contains(req.Input, input) || !req.CacheExplicitOnly {
			t.Errorf("quick generation lost boundaries: model=%q phase=%q max=%d", req.Model, req.Metadata.Phase, req.MaxTokens)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "inference_lab", "output": "391"}})
	}))
	defer srv.Close()

	a := &application{cfg: config{gatewayURL: srv.URL}, ai: staticAIToken("test-service-bearer")}
	got, err := a.runQuickVoiceOrSideReply(context.Background(), actor{workspace: ws}, Bot{ID: "ciatto", ProviderID: providers.ProviderCiattoAI}, input, "pt-BR")
	if err != nil || got != "391" || gatewayCalls.Load() != 1 {
		t.Fatalf("native quick reply got=%q err=%v calls=%d", got, err, gatewayCalls.Load())
	}
}

func TestQuickReplyNeverCrossesExplicitProviderOrUnauthenticatedBot(t *testing.T) {
	var gatewayCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayCalls.Add(1)
		t.Error("unexpected gateway call for unauthorized or explicit provider")
	}))
	defer srv.Close()
	a := &application{cfg: config{gatewayURL: srv.URL}, ai: staticAIToken("test-service-bearer")}

	for _, tc := range []struct {
		name  string
		who   actor
		bot   Bot
		input string
	}{
		{"no workspace", actor{}, Bot{ID: "ciatto"}, "teste"},
		{"no bot", actor{workspace: "ws1"}, Bot{}, "teste"},
		{"empty prompt", actor{workspace: "ws1"}, Bot{ID: "ciatto"}, "  "},
		{"oversized prompt", actor{workspace: "ws1"}, Bot{ID: "ciatto"}, strings.Repeat("x", 4801)},
		{"configured explicit provider unavailable", actor{workspace: "ws1"}, Bot{ID: "bot_provider", ProviderID: "antigravity"}, "teste"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := a.runQuickVoiceOrSideReply(context.Background(), tc.who, tc.bot, tc.input, "pt-BR")
			if err == nil || out != "" || gatewayCalls.Load() != 0 {
				t.Fatalf("unauthorized quick reply produced output=%q err=%v calls=%d", out, err, gatewayCalls.Load())
			}
		})
	}
}

func TestQuickReplyFailsClosedOnGatewayErrorsAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"HTTP unavailable", http.StatusServiceUnavailable, `{"error":{"code":"UNAVAILABLE"}}`},
		{"empty provider output", http.StatusOK, `{"data":{"output":""}}`},
		{"invalid JSON", http.StatusOK, `{"data":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			a := &application{cfg: config{gatewayURL: srv.URL}, ai: staticAIToken("test-service-bearer")}
			out, err := a.runQuickVoiceOrSideReply(context.Background(), actor{workspace: "ws_qa"}, Bot{ID: "ciatto"}, "teste", "pt-BR")
			if err == nil || out != "" {
				t.Fatalf("gateway failure was fabricated into output=%q err=%v", out, err)
			}
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("cancelled quick reply reached gateway")
	}))
	defer srv.Close()
	a := &application{cfg: config{gatewayURL: srv.URL}, ai: staticAIToken("test-service-bearer")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out, err := a.runQuickVoiceOrSideReply(ctx, actor{workspace: "ws_qa"}, Bot{ID: "ciatto"}, "teste", "pt-BR"); err == nil || out != "" {
		t.Fatalf("cancelled generation was accepted out=%q err=%v", out, err)
	}
}

func TestQuickReplySideAskHTTPIsEphemeralOnRealPG19(t *testing.T) {
	f := newTenancyFixture(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"output": "391"}})
	}))
	defer srv.Close()
	f.a.ai = staticAIToken("test-service-bearer")
	f.a.cfg.gatewayURL = srv.URL
	var before, after int
	ctx := context.Background()
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1", f.ws).Scan(&before); err != nil {
		t.Fatal(err)
	}
	reqBody, _ := json.Marshal(map[string]any{
		"bot_id":          f.bot.ID,
		"question":        "Quanto é 17 vezes 23?",
		"context_excerpt": "Teste de laboratório sem efeito no chat principal.",
	})
	res := serve(f.a, f.owner, f.a.sideAskHTTP, http.MethodPost, "/api/side-ask", string(reqBody))
	if res.Code != http.StatusOK {
		t.Fatalf("side ask failed with native gateway: %d %s", res.Code, res.Body.String())
	}
	var body struct {
		Ephemeral bool   `json:"ephemeral"`
		Answer    string `json:"answer"`
		Model     string `json:"model"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || !body.Ephemeral || body.Answer != "391" || body.Model == "" {
		t.Fatalf("quick reply invalid %+v err=%v", body, err)
	}
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1", f.ws).Scan(&after); err != nil || after != before || calls.Load() != 1 {
		t.Fatalf("Side-Ask mutated durable chat or duplicated calls: before=%d after=%d calls=%d err=%v", before, after, calls.Load(), err)
	}
}
