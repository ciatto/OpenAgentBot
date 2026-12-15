package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalPluginOAuthNeverUsesProductionCallback(t *testing.T) {
	a := &application{cfg: config{mode: "local", coreRedirectURL: "https://bot.ciatto.app/api/auth/callback"}}
	result, err := a.startPluginOAuth(context.Background(), actor{}, pluginOAuthStartInput{Name: "QA", Endpoint: "https://example.invalid/mcp"}, nil)
	var failure *pluginOAuthStartFailure
	if result != nil || !errors.As(err, &failure) || failure.code != "LOCAL_OAUTH_CLIENT_REQUIRED" {
		t.Fatalf("local flow was not rejected: %v", err)
	}
	rec := httptest.NewRecorder()
	a.pluginOAuthCallbackHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4320/api/plugins/oauth/callback?code=fixture&state=fixture", nil))
	if rec.Code != 302 || rec.Header().Get("Location") != "/?plugin_oauth=local_client_required" {
		t.Fatal("local callback redirected away from local origin")
	}
}

func TestOAuthCatalogStartsWithoutImplicitAgentGrants(t *testing.T) {
	bots := []Bot{{ID: "ciatto"}, {ID: "other"}}
	tools := []PluginTool{{Name: "read_status"}, {Name: "test_tool"}}
	for _, targets := range [][]string{nil, {}} {
		grants, err := initialPluginOAuthGrants(targets, tools, bots)
		if err != nil || grants == nil || len(grants) != 0 {
			t.Fatalf("unexpected automatic grants: %v, %v", grants, err)
		}
	}
	grants, err := initialPluginOAuthGrants([]string{"other"}, tools, bots)
	if err != nil || len(grants) != 1 || len(grants["other"]) != 2 {
		t.Fatal("explicit existing permission contract changed")
	}
	if _, err := initialPluginOAuthGrants([]string{"unknown"}, tools, bots); err == nil {
		t.Fatal("unknown agent accepted")
	}
}
