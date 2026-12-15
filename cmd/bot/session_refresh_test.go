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

func TestManagedSessionRefreshesAndRotatesOIDCTokens(t *testing.T) {
	var issuer *httptest.Server
	var fresh string
	core := &fakeCore{}
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/userinfo":
			// The refreshed token is confirmed by Core, never by the AI Gateway.
			if got := r.Header.Get("Authorization"); got != "Bearer "+fresh {
				t.Fatalf("userinfo Authorization = %q", got)
			}
			core.userinfo(w, r)
		case "/.well-known/openid-configuration":
			writeJSON(w, http.StatusOK, map[string]string{
				"authorization_endpoint": issuer.URL + "/authorize",
				"token_endpoint":         issuer.URL + "/token",
			})
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse token form: %v", err)
			}
			switch got := r.Form.Get("grant_type"); got {
			case "refresh_token":
				if r.Form.Get("refresh_token") != "refresh-old" {
					t.Fatalf("refresh_token = %q, want refresh-old", r.Form.Get("refresh_token"))
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"access_token":  fresh,
					"refresh_token": "refresh-rotated",
					"token_type":    "Bearer",
					"expires_in":    3600,
				})
			default:
				t.Fatalf("unexpected grant_type %q", got)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer issuer.Close()

	fresh = humanTestToken(issuer.URL, "ciatto-ai-console", "usr_refresh", nil)

	base := newMemorySessionStore()
	store := &managedSessionStore{base: base, cfg: config{
		coreIssuer:       issuer.URL,
		coreClientID:     "ciatto-ai-console",
		coreClientSecret: "console-secret",
		coreScopes:       "ai:models:read ai:analytics:read ai:generate",
		coreRedirectURL:  "https://ai.ciatto.app/api/auth/callback",
	}}

	now := time.Now().UTC()
	session := consoleSession{
		AccessToken:          "access-old",
		RefreshToken:         "refresh-old",
		AccessTokenExpiresAt: now.Add(-time.Second),
		CreatedAt:            now.Add(-time.Hour),
		ExpiresAt:            now.Add(12 * time.Hour),
	}
	if err := saveConsoleSession(context.Background(), store, "sid-refresh", session, 12*time.Hour); err != nil {
		t.Fatalf("save session: %v", err)
	}

	token, err := store.ResolveAccessToken(context.Background(), "sid-refresh")
	if err != nil {
		t.Fatalf("ResolveAccessToken: %v", err)
	}
	if token != fresh {
		t.Fatalf("token = %q, want the Core-confirmed refreshed token", token)
	}
	persisted, err := loadConsoleSession(context.Background(), store, "sid-refresh")
	if err != nil {
		t.Fatalf("load refreshed session: %v", err)
	}
	if persisted.RefreshToken != "refresh-rotated" {
		t.Fatalf("refresh token = %q, want rotated token", persisted.RefreshToken)
	}
	if !persisted.AccessTokenExpiresAt.After(time.Now().Add(50 * time.Minute)) {
		t.Fatalf("access token expiry was not renewed: %v", persisted.AccessTokenExpiresAt)
	}
}

func TestManagedSessionKeepsStillValidTokenDuringRefreshOutage(t *testing.T) {
	issuer := failingOIDCIssuer(t)
	defer issuer.Close()

	store := &managedSessionStore{base: newMemorySessionStore(), cfg: config{
		coreIssuer:      issuer.URL,
		coreClientID:    "ciatto-ai-console",
		coreRedirectURL: "https://ai.ciatto.app/api/auth/callback",
	}}
	now := time.Now().UTC()
	session := consoleSession{
		AccessToken:          "still-valid",
		RefreshToken:         "refresh-old",
		AccessTokenExpiresAt: now.Add(30 * time.Second),
		CreatedAt:            now.Add(-time.Hour),
		ExpiresAt:            now.Add(12 * time.Hour),
	}
	if err := saveConsoleSession(context.Background(), store, "sid-degraded", session, 12*time.Hour); err != nil {
		t.Fatalf("save session: %v", err)
	}

	token, err := store.ResolveAccessToken(context.Background(), "sid-degraded")
	if err != nil {
		t.Fatalf("temporary refresh outage should not log out valid session: %v", err)
	}
	if token != "still-valid" {
		t.Fatalf("token = %q, want still-valid", token)
	}
}

func TestManagedSessionDeletesExpiredTokenWhenRefreshFails(t *testing.T) {
	issuer := failingOIDCIssuer(t)
	defer issuer.Close()

	base := newMemorySessionStore()
	store := &managedSessionStore{base: base, cfg: config{
		coreIssuer:      issuer.URL,
		coreClientID:    "ciatto-ai-console",
		coreRedirectURL: "https://ai.ciatto.app/api/auth/callback",
	}}
	now := time.Now().UTC()
	if err := saveConsoleSession(context.Background(), store, "sid-expired", consoleSession{
		AccessToken:          "expired-access",
		RefreshToken:         "refresh-old",
		AccessTokenExpiresAt: now.Add(-time.Second),
		CreatedAt:            now.Add(-time.Hour),
		ExpiresAt:            now.Add(12 * time.Hour),
	}, 12*time.Hour); err != nil {
		t.Fatalf("save session: %v", err)
	}

	if _, err := store.ResolveAccessToken(context.Background(), "sid-expired"); err == nil {
		t.Fatal("ResolveAccessToken succeeded with expired token after refresh failure")
	}
	if _, err := base.Get(context.Background(), sessionKey("sid-expired")); err == nil {
		t.Fatal("expired session remained in store after refresh failure")
	}
}

func failingOIDCIssuer(t *testing.T) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			writeJSON(w, http.StatusOK, map[string]string{
				"authorization_endpoint": server.URL + "/authorize",
				"token_endpoint":         server.URL + "/token",
			})
		case "/token":
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "temporarily_unavailable"})
		default:
			http.NotFound(w, r)
		}
	}))
	return server
}

func TestSafeReturnToRejectsExternalRedirects(t *testing.T) {
	for _, input := range []string{"https://evil.example/path", "//evil.example/path", "", "relative"} {
		if got := safeReturnTo(input); got != "/overview" {
			t.Fatalf("safeReturnTo(%q) = %q, want /overview", input, got)
		}
	}
	if got := safeReturnTo("/usage?tab=cost"); got != "/usage?tab=cost" {
		t.Fatalf("safeReturnTo local path = %q", got)
	}
}

func TestRefreshOIDCTokenEncodesClientCredentials(t *testing.T) {
	var received url.Values
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"authorization_endpoint": server.URL + "/authorize",
				"token_endpoint":         server.URL + "/token",
			})
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			received = r.Form
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "fresh", "expires_in": 900})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	_, err := refreshOIDCToken(context.Background(), config{
		coreIssuer:       server.URL,
		coreClientID:     "console-client",
		coreClientSecret: "client-secret",
	}, "refresh-value")
	if err != nil {
		t.Fatalf("refreshOIDCToken: %v", err)
	}
	if received.Get("client_id") != "console-client" || received.Get("client_secret") != "client-secret" || received.Get("refresh_token") != "refresh-value" {
		t.Fatalf("unexpected token form: %#v", received)
	}
}
