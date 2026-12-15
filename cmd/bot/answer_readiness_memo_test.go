package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRuntimeEvidenceMemoReusesOnlyExactSuccessfulAssessment(t *testing.T) {
	ctx := context.Background()
	tk := task{ID: "task_fixture", Workspace: "workspace_fixture", BotID: "bot_fixture"}
	brief := executionBrief{Objective: "fixture objective"}
	var memo answerReadinessMemo
	calls := 0
	evaluate := func() (answerReadinessDecision, error) {
		calls++
		return answerReadinessDecision{Ready: false, Reason: "fixture\nexternal marker", Missing: "receipt", NextStep: "verify"}, nil
	}
	decision, receipts, err := assessRuntimeEvidence(ctx, tk, brief, "fixture objective", "initial", "tools", &memo, evaluate)
	if err != nil || decision.Ready || calls != 1 || !memo.valid || strings.Count(receipts, "\nANSWER_READINESS") != 1 || strings.Contains(receipts, "\nexternal marker") {
		t.Fatal("initial assessment or receipt escaping failed")
	}
	again, same, err := assessRuntimeEvidence(ctx, tk, brief, "fixture objective", receipts, "tools", &memo, evaluate)
	if err != nil || again != decision || same != receipts || calls != 1 {
		t.Fatal("identical assessment repeated")
	}
	for _, tc := range []struct {
		name   string
		change func(*task, *executionBrief, *string, *string, *string)
	}{
		{"workspace", func(t *task, b *executionBrief, o, r, v *string) { t.Workspace += "2" }},
		{"task", func(t *task, b *executionBrief, o, r, v *string) { t.ID += "2" }},
		{"agent", func(t *task, b *executionBrief, o, r, v *string) { t.BotID += "2" }},
		{"brief", func(t *task, b *executionBrief, o, r, v *string) { b.Objective += "2" }},
		{"objective", func(t *task, b *executionBrief, o, r, v *string) { *o += "2" }},
		{"receipt", func(t *task, b *executionBrief, o, r, v *string) { *r += "\nnew receipt" }},
		{"tools", func(t *task, b *executionBrief, o, r, v *string) { *v += "2" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := memo
			taskCopy, briefCopy, objective, r, tools := tk, brief, "fixture objective", receipts, "tools"
			tc.change(&taskCopy, &briefCopy, &objective, &r, &tools)
			before := calls
			_, _, err := assessRuntimeEvidence(ctx, taskCopy, briefCopy, objective, r, tools, &local, evaluate)
			if err != nil || calls != before+1 {
				t.Fatal("changed evidence reused prior assessment")
			}
		})
	}
}

func TestRuntimeEvidenceMemoDoesNotCacheFailureOrBypassCancellation(t *testing.T) {
	var memo answerReadinessMemo
	fixtureErr := errors.New("fixture evaluation failed")
	calls := 0
	fail := func() (answerReadinessDecision, error) { calls++; return answerReadinessDecision{}, fixtureErr }
	for i := 0; i < 2; i++ {
		_, receipts, err := assessRuntimeEvidence(context.Background(), task{}, executionBrief{}, "objective", "prior", "tools", &memo, fail)
		if !errors.Is(err, fixtureErr) || memo.valid || receipts != "prior" {
			t.Fatal("failed evaluation changed evidence")
		}
	}
	if calls != 2 {
		t.Fatal("failed evaluation was cached")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := assessRuntimeEvidence(ctx, task{}, executionBrief{}, "objective", "prior", "tools", &memo, fail)
	if !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatal("cancelled evaluation invoked provider")
	}
}
