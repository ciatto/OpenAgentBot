package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type staticAIToken string

func (s staticAIToken) Token(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s == "" {
		return "", errAICredentialsUnavailable
	}
	return string(s), nil
}

func TestOpenAIBearerContract(t *testing.T) {
	ctx := context.Background()
	for _, a := range []*application{nil, {}, {ai: staticAIToken("")}, {ai: staticAIToken("bad token")}} {
		if v, e := a.aiBearer(ctx); v != "" || !errors.Is(e, errAICredentialsUnavailable) {
			t.Fatal("missing credential was accepted")
		}
	}
	a := &application{ai: staticAIToken("synthetic-service")}
	if v, e := a.aiBearer(ctx); e != nil || v != "synthetic-service" {
		t.Fatal("fixture source rejected")
	}
	if newClientCredentialsAIToken(config{}) != nil {
		t.Fatal("unconfigured source enabled")
	}
}

// Existing catalog fixtures use this synthetic source only in tests.
func (s staticAIToken) CatalogToken(ctx context.Context) (string, error) { return s.Token(ctx) }

type inferenceOnlyFixture struct{}

func (inferenceOnlyFixture) Token(context.Context) (string, error) { return "synthetic-inference", nil }

func TestOpenSeparateCatalogCredential(t *testing.T) {
	ctx := context.Background()
	a := &application{ai: inferenceOnlyFixture{}}
	if v, e := a.aiModelCatalogBearer(ctx); v != "" || !errors.Is(e, errAICredentialsUnavailable) {
		t.Fatal("inference fallback was accepted")
	}
	var issuer string
	var mu sync.Mutex
	counts := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "token_endpoint": issuer + "/token"})
			return
		}
		if r.URL.Path != "/token" || r.ParseForm() != nil {
			w.WriteHeader(400)
			return
		}
		scope := r.Form.Get("scope")
		mu.Lock()
		counts[scope]++
		mu.Unlock()
		if scope == "ai:models:read" {
			w.WriteHeader(403)
			return
		}
		if scope != "ai:generate" && scope != "ai:embeddings" {
			t.Error("unexpected scope")
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": "synthetic-" + scope, "token_type": "Bearer", "expires_in": 600, "scope": scope})
	}))
	defer srv.Close()
	issuer = srv.URL
	cfg := config{coreIssuer: issuer, gatewayURL: issuer, aiClientID: "fixture", aiClientSecret: "fixture-secret", aiAudience: "fixture-audience", knowledgeEmbeddingModel: "fixture-model", knowledgeEmbeddingRevision: "fixture-v1"}
	a.ai = newClientCredentialsAIToken(cfg)
	if v, e := a.aiBearer(ctx); v != "synthetic-ai:generate" || e != nil {
		t.Fatal("inference failed")
	}
	if v, e := a.aiModelCatalogBearer(ctx); v != "" || !errors.Is(e, errAICredentialsUnavailable) {
		t.Fatal("catalog refusal was accepted")
	}
	if v, e := a.aiBearer(ctx); v != "synthetic-ai:generate" || e != nil {
		t.Fatal("catalog refusal affected inference")
	}
	source, ok := a.ai.(*clientCredentialsAIToken)
	if !ok || source.embeddings == nil {
		t.Fatal("embeddings missing")
	}
	if v, e := source.embeddings.Token(ctx); v != "synthetic-ai:embeddings" || e != nil {
		t.Fatal("embeddings failed")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(counts) != 3 || counts["ai:generate"] != 1 || counts["ai:models:read"] != 1 || counts["ai:embeddings"] != 1 {
		t.Fatal("credentials were not scoped and cached separately")
	}
}
