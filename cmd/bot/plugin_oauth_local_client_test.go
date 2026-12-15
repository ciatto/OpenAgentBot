package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPluginOAuthLoopbackClientConfiguration(t *testing.T) {
	base := config{
		mode: "local", addr: ":4320",
		coreRedirectURL:        "https://bot.ciatto.app/api/auth/callback",
		pluginOAuthClientID:    "client_ciatto_bot_local",
		pluginOAuthRedirectURL: "http://127.0.0.1:4320/api/plugins/oauth/callback",
	}
	for _, mode := range []string{"local", "hybrid"} {
		cfg := base
		cfg.mode = mode
		id, callback, ok := localPluginOAuthClient(cfg)
		if !ok || id != base.pluginOAuthClientID || callback != base.pluginOAuthRedirectURL {
			t.Fatalf("%s client was not recognized: %q %q %v", mode, id, callback, ok)
		}
		if got := pluginOAuthCallbackURL(cfg); got != callback {
			t.Fatalf("%s callback changed: %q", mode, got)
		}
		if got := pluginPublicBase(cfg); got != "http://127.0.0.1:4320" {
			t.Fatalf("%s public base should stay loopback: %q", mode, got)
		}
		rec := httptest.NewRecorder()
		pluginClientMetadataHTTP(cfg)(rec, httptest.NewRequest(http.MethodGet, "/oauth/client-metadata.json", nil))
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "bot.ciatto.app") {
			t.Fatalf("%s local metadata advertised another client: %d %s", mode, rec.Code, rec.Body.String())
		}
	}
}

func TestPluginOAuthLoopbackClientRejectsUnsafeRedirects(t *testing.T) {
	base := config{mode: "local", addr: ":4320", pluginOAuthClientID: "registered-local-client", pluginOAuthRedirectURL: "http://127.0.0.1:4320/api/plugins/oauth/callback"}
	bad := []config{
		{mode: "local", addr: ":4320", pluginOAuthRedirectURL: base.pluginOAuthRedirectURL},
		{mode: "local", addr: ":4320", pluginOAuthClientID: "spaces client", pluginOAuthRedirectURL: base.pluginOAuthRedirectURL},
		{mode: "local", addr: ":4320", pluginOAuthClientID: "local", pluginOAuthRedirectURL: "https://bot.ciatto.app/api/plugins/oauth/callback"},
		{mode: "local", addr: ":4320", pluginOAuthClientID: "local", pluginOAuthRedirectURL: "http://evil.example/api/plugins/oauth/callback"},
		{mode: "local", addr: ":4320", pluginOAuthClientID: "local", pluginOAuthRedirectURL: "http://127.0.0.1:443/api/plugins/oauth/callback"},
		{mode: "local", addr: ":4320", pluginOAuthClientID: "local", pluginOAuthRedirectURL: "http://127.0.0.1:4320/api/plugins/oauth/callback?token=x"},
		{mode: "local", addr: ":4320", pluginOAuthClientID: "local", pluginOAuthRedirectURL: "http://127.0.0.1:4320/other"},
		{mode: "hybrid", addr: ":4320", pluginOAuthClientID: "local", pluginOAuthRedirectURL: "https://bot.ciatto.app/api/plugins/oauth/callback"},
	}
	for i, cfg := range bad {
		if _, _, ok := localPluginOAuthClient(cfg); ok {
			t.Fatalf("invalid case %d accepted: %s", i, cfg.pluginOAuthRedirectURL)
		}
		if got := pluginOAuthCallbackURL(cfg); got != "" {
			t.Fatalf("invalid case %d leaked callback: %q", i, got)
		}
	}
}

func TestPluginOAuthLoopbackCallbackRejectsWrongHost(t *testing.T) {
	cfg := config{mode: "local", addr: ":4320", pluginOAuthClientID: "local", pluginOAuthRedirectURL: "http://127.0.0.1:4320/api/plugins/oauth/callback"}
	a := &application{cfg: cfg}
	for _, tt := range []struct{ request, want string }{
		{"http://localhost:4320/api/plugins/oauth/callback?state=x", "/?plugin_oauth=invalid_state"},
		{"http://127.0.0.1:4320/api/plugins/oauth/callback", "http://127.0.0.1:4320/?plugin_oauth=missing_state"},
	} {
		rec := httptest.NewRecorder()
		a.pluginOAuthCallbackHTTP(rec, httptest.NewRequest(http.MethodGet, tt.request, nil))
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != tt.want {
			t.Fatalf("callback %s returned %d / %q", tt.request, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestLocalPluginOAuthStateRejectsChangedClient(t *testing.T) {
	cfg := config{mode: "local", addr: ":4320", pluginOAuthClientID: "original-client", pluginOAuthRedirectURL: "http://127.0.0.1:4320/api/plugins/oauth/callback"}
	state := pluginOAuthState{ClientID: "original-client", TokenAuthMethod: "none"}
	if !localPluginOAuthStateValid(cfg, state) {
		t.Fatal("valid local state rejected")
	}
	state.ClientID = "another-client"
	if localPluginOAuthStateValid(cfg, state) {
		t.Fatal("changed client accepted")
	}
	state.ClientID = "original-client"
	state.ClientSecret = "fixture-secret"
	if localPluginOAuthStateValid(cfg, state) {
		t.Fatal("confidential client credentials accepted")
	}
	state.ClientSecret = ""
	state.TokenAuthMethod = "client_secret_post"
	if localPluginOAuthStateValid(cfg, state) {
		t.Fatal("wrong token authentication method accepted")
	}
}
