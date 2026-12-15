package main

import (
	"strings"
	"testing"
)

func TestRuntimeV2StepLimitPreservesActionFence(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		callback, conversation, direct bool
		steps                          int
		marker                         string
	}{
		{"normal", false, false, false, 8, ""},
		{"direct", false, false, true, 8, "DIRECT_READ_FAST_LANE"},
		{"conversation", false, true, true, 0, "CONVERSATION_ONLY"},
		{"callback", true, false, true, 0, "CALLBACK_RETURN_ONLY"},
		{"precedence", true, true, true, 0, "CALLBACK_RETURN_ONLY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps, receipts := runtimeV2StepLimit(executionBudget{MaxSteps: 8}, tc.callback, tc.conversation, tc.direct, "previous receipt")
			if steps != tc.steps || !strings.HasPrefix(receipts, "previous receipt") || !strings.Contains(receipts, tc.marker) {
				t.Fatalf("unexpected fence: %d %s", steps, receipts)
			}
			if tc.steps == 0 && strings.Contains(receipts, "DIRECT_READ_FAST_LANE") {
				t.Fatal("action fast lane must not override text-only fence")
			}
		})
	}
}
