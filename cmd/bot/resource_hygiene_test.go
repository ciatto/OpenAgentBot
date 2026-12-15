package main

import (
	"strings"
	"testing"
)

func TestResourceHygienePendingRequiresTerminalReceipt(t *testing.T) {
	taskID := "task_demo"
	created := "PLUGIN_RESULT\n" + resourceWorkspaceCreatedPrefix + taskID
	if !resourceHygienePending(taskID, created) {
		t.Fatal("created managed workspace must remain pending until cleanup or bounded retention")
	}
	if resourceHygienePending(taskID, created+"\n"+resourceCleanupFinishedPrefix+taskID) {
		t.Fatal("cleanup receipt must close the resource lifecycle")
	}
	if resourceHygienePending(taskID, created+"\n"+resourceRetainedPrefix+taskID+" expires_hours=4 reason=debug") {
		t.Fatal("bounded retain receipt must close the immediate cleanup gate")
	}
}

func TestResourceHygieneIgnoresUnrelatedTaskMarkers(t *testing.T) {
	receipts := resourceWorkspaceCreatedPrefix + "task_other"
	if resourceHygienePending("task_current", receipts) {
		t.Fatal("one task must never inherit another task's resource lifecycle")
	}
}

func TestResourceHygieneBriefAlwaysIncludesCleanupContract(t *testing.T) {
	brief := executionBrief{
		Objective:          "Corrigir serviço",
		AcceptanceCriteria: []string{"Serviço validado"},
		Plan:               []string{"Executar"},
	}
	got := withResourceHygieneBrief(brief)
	joined := strings.Join(got.AcceptanceCriteria, "\n") + "\n" + strings.Join(got.EvidenceRequired, "\n")
	for _, expected := range []string{"recursos temporários", "CIATTO_CLEANUP_FINISHED", "CIATTO_RESOURCE_RETAINED"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("resource hygiene contract missing %q: %s", expected, joined)
		}
	}
}

func TestResourceHygieneGuidanceBindsTaskID(t *testing.T) {
	guidance := resourceHygieneGuidance(task{ID: "task_abc"})
	for _, expected := range []string{
		"task_id=task_abc",
		"ciatto-cleanup new task_abc 12",
		"ciatto-cleanup finish task_abc",
		"ciatto-cleanup retain task_abc",
		"ciatto.ephemeral=true",
		"Nunca apague",
	} {
		if !strings.Contains(guidance, expected) {
			t.Fatalf("guidance missing %q: %s", expected, guidance)
		}
	}
}
