package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
)

const aiWorkspaceHeader = "X-Ciatto-Workspace"

type aiWorkspaceContextKey struct{}

// Only server-resolved actor/task workspace IDs enter this context. The
// gateway receives a stable opaque hash, never user-supplied headers or names.
func withAIWorkspace(ctx context.Context, workspace string) context.Context {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return ctx
	}
	sum := sha256.Sum256([]byte("ciatto-bot-ai-workspace-v1:" + workspace))
	return context.WithValue(ctx, aiWorkspaceContextKey{}, fmt.Sprintf("cbw_%x", sum))
}

func applyAIWorkspaceHeader(ctx context.Context, req *http.Request) {
	if scope, ok := ctx.Value(aiWorkspaceContextKey{}).(string); ok && scope != "" {
		req.Header.Set(aiWorkspaceHeader, scope)
	}
}
