package main

import (
	"testing"
	"time"
)

func TestTaskWallMSUsesCompletionAndClampsNegative(t *testing.T) {
	created := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	completed := created.Add(1500 * time.Millisecond)
	if got := taskWallMS(created, &completed, created.Add(time.Hour)); got != 1500 {
		t.Fatalf("completed wall=%d", got)
	}
	if got := taskWallMS(created, nil, created.Add(2250*time.Millisecond)); got != 2250 {
		t.Fatalf("running wall=%d", got)
	}
	before := created.Add(-time.Second)
	if got := taskWallMS(created, &before, created); got != 0 {
		t.Fatalf("negative wall must clamp to 0, got %d", got)
	}
}
