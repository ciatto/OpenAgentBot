package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAIWorkspaceScopeIsOpaqueStableAndIsolated(t *testing.T) {
	req, _ := http.NewRequest("POST", "https://api.ai.ciatto.app/v1/generate", nil)
	ctx := withAIWorkspace(context.Background(), "ws_a")
	applyAIWorkspaceHeader(ctx, req)
	scope := req.Header.Get(aiWorkspaceHeader)
	if len(scope) != 68 || !strings.HasPrefix(scope, "cbw_") || strings.Contains(scope, "ws_a") {
		t.Fatalf("invalid scope %q", scope)
	}
	applyAIWorkspaceHeader(withAIWorkspace(context.Background(), "ws_a"), req)
	if scope != req.Header.Get(aiWorkspaceHeader) {
		t.Fatal("unstable workspace scope")
	}
	applyAIWorkspaceHeader(withAIWorkspace(context.Background(), "ws_b"), req)
	if scope == req.Header.Get(aiWorkspaceHeader) {
		t.Fatal("workspace collision")
	}
}
