package main

import (
	"testing"
	"time"
)

func TestObservedOperationStartUsesRecordedEndMinusDuration(t *testing.T) {
	recorded := time.Date(2026, 10, 5, 3, 0, 2, 0, time.UTC)
	want := time.Date(2026, 10, 5, 3, 0, 0, 500_000_000, time.UTC)
	if got := observedOperationStart(recorded, 1500); !got.Equal(want) {
		t.Fatalf("observed start=%v want=%v", got, want)
	}
	for _, duration := range []int64{0, -1} {
		if got := observedOperationStart(recorded, duration); !got.Equal(recorded) {
			t.Fatalf("duration=%d changed recorded time: %v", duration, got)
		}
	}
}
