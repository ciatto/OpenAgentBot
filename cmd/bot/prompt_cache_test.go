package main

import (
	"strings"
	"testing"
)

func TestPromptCacheKeyV2IsStableScopedAndOpaque(t *testing.T) {
	base := task{Workspace: "workspace-secret-id", BotID: "bot-secret-id"}
	got := promptCacheKeyV2(base, "plan", "premium/reasoning")
	if got == "" || len(got) > 128 {
		t.Fatalf("invalid cache key %q", got)
	}
	if strings.Contains(got, base.Workspace) || strings.Contains(got, base.BotID) {
		t.Fatalf("cache key leaks internal identifiers: %q", got)
	}
	if repeat := promptCacheKeyV2(base, "plan", "premium/reasoning"); repeat != got {
		t.Fatalf("cache key is not deterministic: %q != %q", repeat, got)
	}
	if other := promptCacheKeyV2(base, "final", "premium/reasoning"); other == got {
		t.Fatalf("phase isolation lost: %q", other)
	}
	if other := promptCacheKeyV2(base, "plan", "smart"); other == got {
		t.Fatalf("model-route isolation lost: %q", other)
	}
}
