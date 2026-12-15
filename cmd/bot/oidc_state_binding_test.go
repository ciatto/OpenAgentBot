package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestOIDCLoginBindsStateToInitiatingBrowser(t *testing.T) {
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint":         issuer.URL + "/token",
		})
	}))
	defer issuer.Close()

	store := newMemorySessionStore()
	cfg := config{
		coreIssuer:       issuer.URL,
		coreScopes:       "openid profile email offline_access ai:models:read ai:generate",
		coreClientID:     "ciatto-ai-console",
		coreClientSecret: "console-secret",
		coreRedirectURL:  "https://ai.ciatto.app/api/auth/callback",
	}
	req := httptest.NewRequest(http.MethodGet, "https://ai.ciatto.app/api/auth/login?return_to=/overview", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	recorder := httptest.NewRecorder()

	consoleOIDCLoginHandler(cfg, store).ServeHTTP(recorder, req)
	if recorder.Code != http.StatusFound {
		t.Fatalf("login status = %d, want %d", recorder.Code, http.StatusFound)
	}
	location, err := url.Parse(recorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	if location.Query().Get("scope") != cfg.coreScopes {
		t.Fatal("login omitted configured AI scopes")
	}
	stateID := location.Query().Get("state")
	if stateID == "" {
		t.Fatal("redirect omitted OIDC state")
	}

	var stateCookie *http.Cookie
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == consoleOIDCStateCookie {
			stateCookie = cookie
			break
		}
	}
	if stateCookie == nil {
		t.Fatal("login did not set browser-bound OIDC state cookie")
	}
	if stateCookie.Value != stateID {
		t.Fatalf("state cookie = %q, want redirect state %q", stateCookie.Value, stateID)
	}
	if !stateCookie.HttpOnly || !stateCookie.Secure || stateCookie.SameSite != http.SameSiteLaxMode || stateCookie.Path != "/" {
		t.Fatalf("unexpected state cookie attributes: %#v", stateCookie)
	}
	if _, err := store.Get(context.Background(), oidcStateKey(stateID)); err != nil {
		t.Fatalf("server-side OIDC state was not persisted: %v", err)
	}
}

func TestOIDCCallbackRejectsStateFromAnotherBrowserWithoutConsumingIt(t *testing.T) {
	store := newMemorySessionStore()
	stateID := "attacker-owned-state"
	payload, err := json.Marshal(oidcState{Verifier: "verifier", ReturnTo: "/overview"})
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := store.Set(context.Background(), oidcStateKey(stateID), string(payload), time.Minute); err != nil {
		t.Fatalf("store state: %v", err)
	}
	cfg := config{
		coreIssuer:       "https://account.example.test",
		coreClientID:     "ciatto-ai-console",
		coreClientSecret: "console-secret",
		coreRedirectURL:  "https://ai.ciatto.app/api/auth/callback",
	}

	for _, cookieValue := range []string{"", "different-browser-state"} {
		req := httptest.NewRequest(http.MethodGet, "https://ai.ciatto.app/api/auth/callback?state="+url.QueryEscape(stateID)+"&code=attacker-code", nil)
		if cookieValue != "" {
			req.AddCookie(&http.Cookie{Name: consoleOIDCStateCookie, Value: cookieValue})
		}
		recorder := httptest.NewRecorder()
		consoleOIDCCallbackHandler(cfg, store).ServeHTTP(recorder, req)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("callback with cookie %q status = %d, want %d", cookieValue, recorder.Code, http.StatusBadRequest)
		}
		if _, err := store.Get(context.Background(), oidcStateKey(stateID)); err != nil {
			t.Fatalf("foreign callback consumed legitimate OIDC state for cookie %q: %v", cookieValue, err)
		}
	}
}

func TestOIDCStateBindingRequiresExactCookieMatch(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://ai.ciatto.app/api/auth/callback", nil)
	req.AddCookie(&http.Cookie{Name: consoleOIDCStateCookie, Value: "state-123"})
	if !requestOwnsOIDCState(req, "state-123") {
		t.Fatal("matching browser state was rejected")
	}
	if requestOwnsOIDCState(req, "state-124") {
		t.Fatal("different browser state was accepted")
	}
}
