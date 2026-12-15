package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenCloudOAuthRequiresExplicitCallback(t *testing.T) {
	for _, raw := range []string{"", "http://example.invalid/api/auth/callback", "https://user@example.invalid/api/auth/callback", "https://example.invalid/api/auth/callback?", "https://example.invalid/api/auth/callback#fragment", "https://example.invalid/other"} {
		cfg := config{mode: "cloud", coreRedirectURL: raw}
		if pluginPublicBase(cfg) != "" || pluginOAuthCallbackURL(cfg) != "" || pluginClientMetadataURL(cfg) != "" {
			t.Fatal("invalid callback generated metadata")
		}
		rec := httptest.NewRecorder()
		pluginClientMetadataHTTP(cfg)(rec, httptest.NewRequest("GET", "/oauth/client-metadata.json", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("invalid metadata status %d", rec.Code)
		}
		a := &application{cfg: cfg}
		result, err := a.startPluginOAuth(context.Background(), actor{}, pluginOAuthStartInput{Name: "fixture", Endpoint: "https://example.invalid/mcp"}, nil)
		var failure *pluginOAuthStartFailure
		if result != nil || !errors.As(err, &failure) || failure.code != "OAUTH_CALLBACK_REQUIRED" {
			t.Fatal("invalid start reached discovery")
		}
		rec = httptest.NewRecorder()
		a.pluginOAuthCallbackHTTP(rec, httptest.NewRequest("GET", "/api/plugins/oauth/callback?state=fixture&code=fixture", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatal("invalid callback reached database")
		}
		if rec.Header().Get("Location") != "" {
			t.Fatal("invalid callback redirected")
		}
	}
	cfg := config{mode: "cloud", coreRedirectURL: "https://agentbot.example.invalid/api/auth/callback"}
	if pluginOAuthCallbackURL(cfg) != "https://agentbot.example.invalid/api/plugins/oauth/callback" {
		t.Fatal("configured callback rejected")
	}
	rec := httptest.NewRecorder()
	pluginClientMetadataHTTP(cfg)(rec, httptest.NewRequest("GET", "/oauth/client-metadata.json", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "AgentBot") {
		t.Fatal("explicit metadata unavailable")
	}
}
