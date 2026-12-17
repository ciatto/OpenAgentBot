package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/plugavel"
)

func plugavelBoundaryApp(t *testing.T, enabled bool) *application {
	t.Helper()
	flag := "false"
	if enabled {
		flag = "true"
	}
	t.Setenv("AGENTBOT_PLUGAVEL_UNIFIED_ENABLED", flag)
	return &application{cfg: config{
		mode:            "cloud",
		coreIssuer:      unifiedIssuer,
		coreRedirectURL: "https://agentbot.chat/api/auth/callback",
	}}
}

func TestUnifiedPlugavelDisabledRepliesWithoutStorage(t *testing.T) {
	a := plugavelBoundaryApp(t, false)
	assertStatus := httptest.NewRecorder()
	a.unifiedStatusHTTP(assertStatus, httptest.NewRequest(http.MethodGet, "/api/plugins/plugavel", nil), actor{})
	var s struct {
		Available bool   `json:"available"`
		Connected bool   `json:"connected"`
		Reason    string `json:"reason"`
	}
	if assertStatus.Code != http.StatusOK || json.Unmarshal(assertStatus.Body.Bytes(), &s) != nil || s.Available || s.Connected || s.Reason != "disabled" || assertStatus.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("disabled integration reported possible or active")
	}
	start := httptest.NewRecorder()
	a.unifiedStartHTTP(start, httptest.NewRequest(http.MethodPost, "/api/plugins/plugavel/oauth/start", nil), actor{})
	if start.Code != http.StatusServiceUnavailable || !strings.Contains(start.Body.String(), "PLUGAVEL_DISABLED") {
		t.Fatal("disabled integration attempted authorization")
	}
}

func TestUnifiedPlugavelCallbackRejectsDuplicateProofBeforeStorage(t *testing.T) {
	a := plugavelBoundaryApp(t, true)
	if !a.unifiedEnabled() {
		t.Fatal("fixture failed to enable the expected cloud route")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/plugins/plugavel/oauth/callback?state="+strings.Repeat("a", 43)+"&code=fixture-first&code=fixture-second", nil)
	resp := httptest.NewRecorder()
	a.unifiedCallbackHTTP(resp, req)
	if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/overview?plugavel_unified=failed" || resp.Header().Get("Cache-Control") != "no-store" || resp.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("bad callback was not rejected without leaking its parameters")
	}
}

func TestUnifiedPlugavelRequiresExactCloudOriginAndBinding(t *testing.T) {
	a := plugavelBoundaryApp(t, true)
	a.cfg.coreIssuer = "https://id.ciatto.app.wrong.invalid"
	if a.unifiedEnabled() {
		t.Fatal("alternate issuer was accepted")
	}
	a.cfg.coreIssuer = unifiedIssuer
	a.cfg.coreRedirectURL = "https://agentbot.chat/wrong-callback"
	if a.unifiedEnabled() {
		t.Fatal("alternate login callback was accepted")
	}
	a.cfg.coreRedirectURL = "https://agentbot.chat/api/auth/callback"
	a.cfg.mode = "hybrid"
	if a.unifiedEnabled() {
		t.Fatal("unified Cloud path activated on a different runtime")
	}
}

func TestUnifiedPlugavelRejectsUnexpectedScopesAndDestinations(t *testing.T) {
	if !unifiedScopesMatch(plugavel.Scopes) || unifiedScopesMatch("openid ai:generate") || unifiedScopesMatch(plugavel.Scopes+" mcp:workspace:write") || unifiedScopesMatch(plugavel.Scopes+" offline_access") {
		t.Fatal("accepted missing or widened permission")
	}
	for _, c := range []struct{ method, endpoint, token string }{
		{"POST", "https://id.ciatto.app.wrong.invalid/oauth/token", ""},
		{"POST", "https://id.ciatto.app/oauth/token", "fixture-never-sent"},
		{"GET", "https://id.ciatto.app/oauth/token", ""},
		{"GET", plugavel.Resource, ""},
		{"POST", plugavel.Resource, "fixture-never-sent"},
	} {
		status, err := unifiedJSON(context.Background(), c.method, c.endpoint, "", c.token, nil, nil)
		if err == nil || status != 0 {
			t.Fatalf("unexpected destination or protocol accepted: %s %s", c.method, c.endpoint)
		}
	}
}
