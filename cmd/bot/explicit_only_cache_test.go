package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDynamicPromptCachePolicyAcrossGenerationAndStream(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	prefix := strings.Repeat("stable ", 700)
	input := prefix + taskDynamicBoundary + "\nprivate volatile evidence"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input    string            `json:"input"`
			Explicit bool              `json:"prompt_cache_explicit_only"`
			Prefix   int               `json:"prompt_cache_prefix_bytes"`
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		wantPrefix := 0
		if req.Metadata["phase"] == "plan" || req.Metadata["phase"] == "plan_retry" {
			wantPrefix = len(prefix)
		}
		if !req.Explicit || req.Input != input || req.Prefix != wantPrefix {
			t.Errorf("incorrect cache policy: phase=%s explicit=%v prefix=%d want=%d", req.Metadata["phase"], req.Explicit, req.Prefix, wantPrefix)
		}
		calls++
		if r.Header.Get(aiWorkspaceHeader) == "" {
			t.Error("missing server-derived workspace scope")
		}
		if r.URL.Path == "/v1/generate/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"done\",\"response\":{\"output\":\"OK\"}}\n\n")
		} else {
			writeJSON(w, 200, map[string]any{"data": map[string]any{"output": "OK"}})
		}
	}))
	defer server.Close()
	f.a.cfg.gatewayURL = server.URL
	for _, phase := range []string{"plan", "plan_retry", "plan_repair", "brief", "verify", "answer_readiness", "context_update", "after_action_review"} {
		if _, err := f.a.generateDetailedV2(withAIWorkspace(context.Background(), tk.Workspace), input, newID("key"), phase, "openai/gpt-6.1-terra", "cache-test", 20); err != nil {
			t.Fatal(err)
		}
	}
	m := Message{}
	if err := f.a.streamReplyV2(context.Background(), f.owner, tk, &m, input, 20); err != nil {
		t.Fatal(err)
	}
	if m.Content != "OK" || calls != 9 {
		t.Fatalf("output=%q calls=%d", m.Content, calls)
	}
}
