package runner

import (
	"strings"
	"testing"
)

func TestTrainingHoldoutGate(t *testing.T) {
	for _, c := range []struct {
		base, adapter int64
		passed        bool
	}{{2000, 1800, true}, {2000, 1990, false}, {2000, 1980, true}, {100, 91, false}, {100, 90, true}, {2000, 2200, false}, {0, 0, false}, {2000, -1, false}} {
		e := &TrainingEvaluation{Version: TrainingEvaluationVersion, TestSHA256: strings.Repeat("a", 64), Samples: 10, BaselineMilli: c.base, AdapterMilli: c.adapter}
		if e.Passed() != c.passed {
			t.Fatalf("gate %+v", e)
		}
	}
	var missing *TrainingEvaluation
	if missing.Passed() {
		t.Fatal("missing receipt accepted")
	}
}
