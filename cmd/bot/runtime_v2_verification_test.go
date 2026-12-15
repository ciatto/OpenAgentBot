package main

import (
	"strings"
	"testing"
)

func TestRuntimeV2FinalVerificationFailClosed(t *testing.T) {
	task := task{ID: "task_fixture"}
	incomplete := answerReadinessMemo{valid: true, decision: answerReadinessDecision{Missing: "receipt pending"}}
	for _, tc := range []struct {
		name, outcome, receipts, want, summary string
		memo                                   answerReadinessMemo
		ready                                  bool
	}{
		{"invalid", "invented", "", "blocked", "Resultado sem verificação", answerReadinessMemo{}, false},
		{"missing evidence", "completed", "", "partial", "receipt pending", incomplete, false},
		{"ready evidence", "completed", "", "completed", "Resultado sem verificação", incomplete, true},
		{"unclean workspace", "completed", resourceWorkspaceCreatedPrefix + task.ID, "partial", "cleanup", answerReadinessMemo{}, true},
		{"cleaned workspace", "completed", resourceWorkspaceCreatedPrefix + task.ID + "\n" + resourceCleanupFinishedPrefix + task.ID, "completed", "Resultado sem verificação", answerReadinessMemo{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := finalizeRuntimeV2Verification(task, taskVerification{Outcome: tc.outcome}, tc.memo, tc.ready, tc.receipts)
			if got.Outcome != tc.want || !strings.Contains(got.Summary, tc.summary) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}
