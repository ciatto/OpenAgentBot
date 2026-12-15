package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestOpenEmbeddingProviderNamespace(t *testing.T) {
	cfg := config{gatewayURL: "https://gateway.example.invalid/", aiIssuer: "https://issuer.example.invalid/", aiAudience: "fixture-aud", aiClientID: "fixture-client", knowledgeEmbeddingRevision: "v1"}
	base := cfg.embeddingStorageKey("fixture-model")
	if base == "fixture-model" || base == cfg.embeddingStorageKey("other-model") {
		t.Fatal("model not namespaced")
	}
	for _, change := range []func(*config){
		func(c *config) { c.gatewayURL = "https://other.example.invalid" },
		func(c *config) { c.aiIssuer = "https://other-issuer.example.invalid" },
		func(c *config) { c.aiAudience = "other" },
		func(c *config) { c.aiClientID = "other" },
		func(c *config) { c.knowledgeEmbeddingRevision = "v2" },
	} {
		copy := cfg
		change(&copy)
		if copy.embeddingStorageKey("fixture-model") == base {
			t.Fatal("provider change reused vectors")
		}
	}
	cfg.aiClientSecret = "rotated-fixture"
	cfg.gatewayURL = "https://gateway.example.invalid"
	cfg.coreIssuer = "https://human.example.invalid"
	if cfg.embeddingStorageKey("fixture-model") != base {
		t.Fatal("secret rotation or unrelated human issuer changed namespace")
	}
}
func TestOpenEmbeddingUsesExplicitGateway(t *testing.T) {
	var tokenCalls, embedCalls, foreignCalls atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreignCalls.Add(1); w.WriteHeader(200) }))
	defer sink.Close()
	var issuer string
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "token_endpoint": issuer + "/token"})
		case "/token":
			tokenCalls.Add(1)
			if r.ParseForm() != nil || r.Form.Get("scope") != "ai:embeddings" {
				t.Error("wrong credential scope")
				w.WriteHeader(400)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "fixture-embedding", "token_type": "Bearer", "expires_in": 600, "scope": "ai:embeddings"})
		default:
			w.WriteHeader(404)
		}
	}))
	defer auth.Close()
	issuer = auth.URL
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := embedCalls.Add(1)
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer fixture-embedding" {
			t.Error("wrong endpoint or credential")
			w.WriteHeader(400)
			return
		}
		if n == 2 {
			http.Redirect(w, r, sink.URL, 307)
			return
		}
		w.Write([]byte(`{"data":{"model":"fixture-model","data":[{"index":0,"embedding":[3,4]}]}}`))
	}))
	defer gateway.Close()
	cfg := config{coreIssuer: sink.URL, aiIssuer: issuer, gatewayURL: gateway.URL, aiClientID: "fixture-client", aiClientSecret: "fixture-secret", aiAudience: "fixture-aud", knowledgeEmbeddingModel: "fixture-model", knowledgeEmbeddingRevision: "v1"}
	a := &application{cfg: cfg, ai: newClientCredentialsAIToken(cfg)}
	if out, err := a.callKnowledgeEmbeddings(context.Background(), "fixture-model", "query", []string{"fixture"}); err != nil || len(out) != 1 || len(out[0]) != 2 {
		t.Fatal("configured gateway failed", err)
	}
	if _, err := a.callKnowledgeEmbeddings(context.Background(), "fixture-model", "query", []string{"fixture"}); !errors.Is(err, errKnowledgeNeuralProvider) {
		t.Fatal("redirect was accepted")
	}
	if tokenCalls.Load() != 1 || embedCalls.Load() != 2 || foreignCalls.Load() != 0 {
		t.Fatal("unexpected credential or external destination")
	}
	cfg.knowledgeEmbeddingRevision = ""
	a = &application{cfg: cfg, ai: newClientCredentialsAIToken(cfg)}
	if _, err := a.callKnowledgeEmbeddings(context.Background(), "fixture-model", "query", []string{"fixture"}); !errors.Is(err, errKnowledgeNeuralDisabled) {
		t.Fatal("missing revision accepted")
	}
	rec := httptest.NewRecorder()
	a.knowledgeNeuralIndexHTTP(rec, httptest.NewRequest("POST", "/fixture", nil), actor{})
	if rec.Code != 503 || tokenCalls.Load() != 1 {
		t.Fatal("disabled feature reached provider or database")
	}
}
