package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestModernMCPNegotiationAndPerRequestEnvelope(t *testing.T) {
	var mu sync.Mutex
	methods := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     int            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("invalid request body")
		}
		mu.Lock()
		methods = append(methods, body.Method)
		mu.Unlock()

		if got := r.Header.Get("MCP-Protocol-Version"); got != "2026-07-28" {
			t.Fatalf("modern protocol header = %q", got)
		}
		if got := r.Header.Get("Mcp-Method"); got != body.Method {
			t.Fatalf("method header = %q body=%q", got, body.Method)
		}
		meta, ok := body.Params["_meta"].(map[string]any)
		if !ok || meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" {
			t.Fatalf("missing modern _meta envelope: %#v", body.Params)
		}
		switch body.Method {
		case "server/discover":
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"supportedVersions": []string{"2026-07-28"}}})
		case "tools/list":
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": []any{}}})
		default:
			t.Fatalf("unexpected method %s", body.Method)
		}
	}))
	defer server.Close()

	client := &mcpClient{endpoint: server.URL, http: server.Client()}
	if err := client.initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !client.modern || client.protocol != "2026-07-28" || client.session != "" {
		t.Fatalf("modern negotiation lost: %+v", client)
	}
	if _, err := client.request(context.Background(), "tools/list", map[string]any{}, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(methods, ",") != "server/discover,tools/list" {
		t.Fatalf("unexpected sequence: %v", methods)
	}
}

func TestMCPNegotiationFallsBackToLegacyHandshake(t *testing.T) {
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     *int           `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("invalid request body")
		}
		methods = append(methods, body.Method)
		switch body.Method {
		case "server/discover":
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32601, "message": "method not found"}})
		case "initialize":
			if r.Header.Get("Mcp-Method") != "" {
				t.Fatal("legacy initialize kept modern headers")
			}
			w.Header().Set("Mcp-Session-Id", "legacy-session")
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"protocolVersion": "2025-11-25"}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusNoContent)
		case "tools/list":
			if got := r.Header.Get("MCP-Protocol-Version"); got != "2025-11-25" {
				t.Fatalf("legacy protocol header=%q", got)
			}
			if got := r.Header.Get("Mcp-Session-Id"); got != "legacy-session" {
				t.Fatalf("legacy session=%q", got)
			}
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": []any{}}})
		}
	}))
	defer server.Close()

	client := &mcpClient{endpoint: server.URL, http: server.Client()}
	if err := client.initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client.modern || client.protocol != "2025-11-25" || client.session != "legacy-session" {
		t.Fatalf("legacy fallback lost: %+v", client)
	}
	if _, err := client.request(context.Background(), "tools/list", map[string]any{}, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(methods, ","); got != "server/discover,initialize,notifications/initialized,tools/list" {
		t.Fatalf("unexpected sequence: %s", got)
	}
}

func TestOAuthMetadataOriginAndPKCEHelpers(t *testing.T) {
	if !sameOriginURL("https://example.com/mcp", "https://example.com/.well-known/oauth-protected-resource/mcp") {
		t.Fatal("same-origin metadata rejected")
	}
	if sameOriginURL("https://example.com/mcp", "https://evil.example/.well-known/oauth-protected-resource") {
		t.Fatal("cross-origin metadata accepted")
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	challenge := pkceChallenge(verifier)
	if challenge == "" || strings.Contains(challenge, "=") {
		t.Fatalf("invalid S256 challenge %q", challenge)
	}
	if got := pluginClientMetadataURL(config{coreRedirectURL: "https://bot.ciatto.app/api/auth/callback"}); got != "https://bot.ciatto.app/oauth/client-metadata.json" {
		t.Fatalf("unexpected metadata URL %q", got)
	}
}

func TestMCPTransportAcceptsLargeToolCatalog(t *testing.T) {
	largeTools := make([]map[string]any, 0, 320)
	for i := 0; i < 320; i++ {
		largeTools = append(largeTools, map[string]any{
			"name":        fmt.Sprintf("tool_%03d", i),
			"description": strings.Repeat("x", 4000),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("invalid request")
		}
		switch body.Method {
		case "server/discover":
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"supportedVersions": []string{"2026-07-28"}}})
		case "tools/list":
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": largeTools}})
		default:
			t.Fatalf("unexpected method %s", body.Method)
		}
	}))
	defer server.Close()
	client := &mcpClient{endpoint: server.URL, http: server.Client()}
	if err := client.initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := client.request(context.Background(), "tools/list", map[string]any{}, false)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parsePluginToolCatalog(raw)
	if err != nil || len(parsed) != 320 {
		t.Fatalf("large transport/catalog failed: %d %v", len(parsed), err)
	}
}
