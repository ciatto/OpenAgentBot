package main

import (
	"errors"
	"strings"
	"testing"
)

func TestRuntimeV2ReplayDecision(t *testing.T) {
	for _, tc := range []struct {
		state           string
		blocked, skip   bool
		outcome, marker string
		err             error
	}{
		{"", false, false, "", "", nil},
		{"already_succeeded", true, true, "", "receipt succeeded", nil},
		{"retry_budget_exhausted", true, true, "", "retry automático bloqueado", nil},
		{"outcome_unknown", true, false, "blocked", "", errExternalOutcomeUnknown},
	} {
		t.Run(tc.state, func(t *testing.T) {
			out, blocked, err := runtimeV2ReplayDecision(runtimeV2DispatchResult{Receipts: "previous", DirectRead: true}, tc.state)
			if blocked != tc.blocked || out.Skip != tc.skip || out.Stop || out.Verification.Outcome != tc.outcome || !errors.Is(err, tc.err) || !strings.Contains(out.Receipts, tc.marker) {
				t.Fatalf("decision %+v, blocked=%v, err=%v", out, blocked, err)
			}
			if err == nil && (!strings.HasPrefix(out.Receipts, "previous") || !out.DirectRead) {
				t.Fatal("lost prior evidence or direct read state")
			}
		})
	}
}
