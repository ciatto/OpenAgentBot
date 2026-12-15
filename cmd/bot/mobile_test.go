package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMobileBearerSessionID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/mobile/v1/session", nil)
	if got := mobileBearerSessionID(req); got != "" {
		t.Fatalf("missing bearer returned %q", got)
	}

	req.Header.Set("Authorization", "Bearer mobile-session-token-123456")
	if got := mobileBearerSessionID(req); got != "mobile-session-token-123456" {
		t.Fatalf("bearer = %q", got)
	}

	req.Header.Set("Authorization", "Basic nope")
	if got := mobileBearerSessionID(req); got != "" {
		t.Fatalf("basic auth accepted: %q", got)
	}
}

func TestCSRFAllowsMobileBearerNamespaceButStillBlocksWebMutation(t *testing.T) {
	next := csrfProtection(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	mobile := httptest.NewRequest(http.MethodPost, "/api/mobile/v1/messages", strings.NewReader("{}"))
	mobileRecorder := httptest.NewRecorder()
	next.ServeHTTP(mobileRecorder, mobile)
	if mobileRecorder.Code != http.StatusNoContent {
		t.Fatalf("mobile status = %d, want %d", mobileRecorder.Code, http.StatusNoContent)
	}

	web := httptest.NewRequest(http.MethodPost, "/api/messages", strings.NewReader("{}"))
	webRecorder := httptest.NewRecorder()
	next.ServeHTTP(webRecorder, web)
	if webRecorder.Code != http.StatusForbidden {
		t.Fatalf("web status = %d, want %d", webRecorder.Code, http.StatusForbidden)
	}
}

func TestMobileAuthExchangeRequiresMatchingPKCEVerifier(t *testing.T) {
	core, _ := newFakeCoreServer(t)

	cfg := config{
		coreIssuer:   core.URL,
		coreClientID: "ciatto-bot-test",
	}
	store := newMemorySessionStore()
	sessions := &managedSessionStore{base: store, cfg: cfg}

	claims, _ := json.Marshal(map[string]any{
		"iss":       cfg.coreIssuer,
		"client_id": cfg.coreClientID,
		"aud":       cfg.coreClientID,
		"sub":       "user-test",
		"typ":       "access",
		"name":      "Test User",
	})
	token := "x." + base64.RawURLEncoding.EncodeToString(claims) + ".x"
	sessionID := "session-mobile-pkce-1234567890"
	session := consoleSession{
		AccessToken:          token,
		AccessTokenExpiresAt: time.Now().Add(time.Hour),
		CreatedAt:            time.Now(),
		ExpiresAt:            time.Now().Add(7 * 24 * time.Hour),
	}
	rawSession, _ := json.Marshal(session)
	if err := store.Set(context.Background(), sessionKey(sessionID), string(rawSession), 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}

	verifier := "verifier-abcdefghijklmnopqrstuvwxyz-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	makeHandoff := func(code string) {
		raw, _ := json.Marshal(mobileHandoff{SessionID: sessionID, Challenge: challenge})
		if err := store.Set(context.Background(), mobileHandoffKey(code), string(raw), mobileHandoffTTL); err != nil {
			t.Fatal(err)
		}
	}

	const handoffCode = "shared-code-123456789012345"
	makeHandoff(handoffCode)
	badRaw, _ := json.Marshal(map[string]string{
		"code":          handoffCode,
		"code_verifier": "wrong-verifier",
	})
	badReq := httptest.NewRequest(http.MethodPost, "/api/mobile/v1/auth/exchange", bytes.NewReader(badRaw))
	badRec := httptest.NewRecorder()
	mobileAuthExchangeHandler(cfg, sessions)(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad verifier status = %d, body=%s", badRec.Code, badRec.Body.String())
	}
	if _, err := store.Get(context.Background(), mobileHandoffKey(handoffCode)); err != nil {
		t.Fatalf("invalid verifier consumed the legitimate handoff: %v", err)
	}

	goodRaw, _ := json.Marshal(map[string]string{
		"code":          handoffCode,
		"code_verifier": verifier,
	})
	goodReq := httptest.NewRequest(http.MethodPost, "/api/mobile/v1/auth/exchange", bytes.NewReader(goodRaw))
	goodRec := httptest.NewRecorder()
	mobileAuthExchangeHandler(cfg, sessions)(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("good verifier status = %d, body=%s", goodRec.Code, goodRec.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(goodRec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["session_token"] != sessionID {
		t.Fatalf("session token = %v, want %q", response["session_token"], sessionID)
	}
	if _, err := store.Get(context.Background(), mobileHandoffKey(handoffCode)); !errors.Is(err, errSessionNotFound) {
		t.Fatalf("success did not consume handoff exactly once: %v", err)
	}

	replayReq := httptest.NewRequest(http.MethodPost, "/api/mobile/v1/auth/exchange", bytes.NewReader(goodRaw))
	replayRec := httptest.NewRecorder()
	mobileAuthExchangeHandler(cfg, sessions)(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed handoff status = %d, want unauthorized: %s", replayRec.Code, replayRec.Body.String())
	}
}


func TestMobileAuthExchangePreservesSessionAndHandoffWhenCoreIsUnavailable(t *testing.T) {
	var unavailable atomic.Bool
	unavailable.Store(true)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/userinfo" {
			http.NotFound(w, r)
			return
		}
		if unavailable.Load() {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sub": "user-test", "name": "Test User"})
	}))
	defer core.Close()

	cfg := config{coreIssuer: core.URL, coreClientID: "ciatto-bot-test"}
	store := newMemorySessionStore()
	sessions := &managedSessionStore{base: store, cfg: cfg}
	claims, _ := json.Marshal(map[string]any{
		"iss": cfg.coreIssuer, "client_id": cfg.coreClientID, "aud": cfg.coreClientID,
		"sub": "user-test", "typ": "access", "name": "Test User",
	})
	token := "x." + base64.RawURLEncoding.EncodeToString(claims) + ".x"
	const sessionID = "session-mobile-core-outage-123456"
	session := consoleSession{AccessToken: token, AccessTokenExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(), ExpiresAt: time.Now().Add(7 * 24 * time.Hour)}
	if err := saveConsoleSession(context.Background(), store, sessionID, session, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}

	verifier := "verifier-abcdefghijklmnopqrstuvwxyz-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	const handoffCode = "core-outage-code-1234567890"
	handoff, _ := json.Marshal(mobileHandoff{SessionID: sessionID, Challenge: challenge})
	if err := store.Set(context.Background(), mobileHandoffKey(handoffCode), string(handoff), mobileHandoffTTL); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": handoffCode, "code_verifier": verifier})
	handler := mobileAuthExchangeHandler(cfg, sessions)

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/api/mobile/v1/auth/exchange", bytes.NewReader(body)))
	if first.Code != http.StatusServiceUnavailable {
		t.Fatalf("Core outage status = %d, want 503: %s", first.Code, first.Body.String())
	}
	if _, err := store.Get(context.Background(), sessionKey(sessionID)); err != nil {
		t.Fatalf("Core outage revoked the valid session: %v", err)
	}
	if _, err := store.Get(context.Background(), mobileHandoffKey(handoffCode)); err != nil {
		t.Fatalf("Core outage consumed the handoff: %v", err)
	}

	unavailable.Store(false)
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/api/mobile/v1/auth/exchange", bytes.NewReader(body)))
	if second.Code != http.StatusOK {
		t.Fatalf("retry after Core recovery status = %d, want 200: %s", second.Code, second.Body.String())
	}
}

func TestMobileAuthExchangeConsumesHandoffOnceUnderConcurrency(t *testing.T) {
	core, _ := newFakeCoreServer(t)
	cfg := config{coreIssuer: core.URL, coreClientID: "ciatto-bot-test"}
	store := newMemorySessionStore()
	sessions := &managedSessionStore{base: store, cfg: cfg}
	claims, _ := json.Marshal(map[string]any{
		"iss": cfg.coreIssuer, "client_id": cfg.coreClientID, "aud": cfg.coreClientID,
		"sub": "user-test", "typ": "access", "name": "Test User",
	})
	token := "x." + base64.RawURLEncoding.EncodeToString(claims) + ".x"
	const sessionID = "session-mobile-concurrent-123456"
	session := consoleSession{AccessToken: token, AccessTokenExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	if err := saveConsoleSession(context.Background(), store, sessionID, session, time.Hour); err != nil {
		t.Fatal(err)
	}
	verifier := "verifier-abcdefghijklmnopqrstuvwxyz-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	const handoffCode = "concurrent-code-1234567890"
	handoff, _ := json.Marshal(mobileHandoff{SessionID: sessionID, Challenge: challenge})
	if err := store.Set(context.Background(), mobileHandoffKey(handoffCode), string(handoff), mobileHandoffTTL); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": handoffCode, "code_verifier": verifier})
	handler := mobileAuthExchangeHandler(cfg, sessions)
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/mobile/v1/auth/exchange", bytes.NewReader(body)))
			statuses <- recorder.Code
		}()
	}
	close(start)
	first, second := <-statuses, <-statuses
	if !((first == http.StatusOK && second == http.StatusUnauthorized) || (second == http.StatusOK && first == http.StatusUnauthorized)) {
		t.Fatalf("concurrent handoff exchange statuses = %d and %d, want one 200 and one 401", first, second)
	}
}
