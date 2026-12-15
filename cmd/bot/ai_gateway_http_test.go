package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenAIGatewayNeverFollowsRedirects(t *testing.T) {
	var foreign, local atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreign.Add(1); w.WriteHeader(200) }))
	defer sink.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic-service" {
			t.Error("fixture token missing")
		}
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer gateway.Close()
	a := &application{cfg: config{gatewayURL: gateway.URL, encryptionKey: "synthetic-key"}, ai: staticAIToken("synthetic-service")}
	ctx := context.Background()
	if _, err := a.gatewayCapability(ctx, map[string]any{"input": "synthetic-prompt"}, "fixture"); err == nil {
		t.Fatal("redirect accepted for capability")
	}
	if _, err := a.generateDetailedV2(ctx, "synthetic-prompt", "fixture", "fixture", "fixture-model", "", 64); err == nil {
		t.Fatal("redirect accepted for generation")
	}
	r := httptest.NewRequest("GET", "/api/assets/fixture?sig="+a.assetSignature("fixture-workspace", "fixture"), nil)
	r.SetPathValue("id", "fixture")
	w := httptest.NewRecorder()
	a.assetHTTP(w, r, actor{workspace: "fixture-workspace"})
	if w.Code == http.StatusOK {
		t.Fatal("redirect accepted for asset")
	}
	if local.Load() != 3 || foreign.Load() != 0 {
		t.Fatalf("unexpected destinations: gateway=%d other=%d", local.Load(), foreign.Load())
	}
	// Same-origin redirects are also rejected.
	same := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			foreign.Add(1)
			w.WriteHeader(200)
			return
		}
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer same.Close()
	resp, err := newAIGatewayClient(time.Second).Get(same.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 302 || foreign.Load() != 0 {
		t.Fatal("same-origin redirect followed")
	}
}
