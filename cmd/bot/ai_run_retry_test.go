package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestTelemetryRetriesOnlyStorageFailuresWithStableID(t *testing.T) {
	calls := 0
	ids := []string{}
	id := "airun_test_same_observation"
	attempt := func(_ context.Context, got string) error {
		calls++
		ids = append(ids, got)
		if calls <= 2 {
			return &pgconn.PgError{Code: "40001", Message: "secret credentials must never be logged"}
		}
		return nil
	}
	n, err := retryAIRunTelemetryWrite(context.Background(), id, attempt)
	if err != nil || n != 3 || calls != 3 {
		t.Fatalf("expected bounded recovery n=%d calls=%d err=%v", n, calls, err)
	}
	for _, got := range ids {
		if got != id {
			t.Fatalf("unstable observation ID: %v", ids)
		}
	}
	if cat, code := aiRunTelemetryErrorClass(&pgconn.PgError{Code: "23503", Message: "my-password:PRIVATE"}); cat != "postgresql" || code != "23503" {
		t.Fatalf("unsafe diagnostic %q %q", cat, code)
	}
}

func TestTelemetryPermanentFailuresDoNotRetry(t *testing.T) {
	calls := 0
	permanent := func(_ context.Context, _ string) error {
		calls++
		return &pgconn.PgError{Code: "23503", Message: "violates foreign key"}
	}
	n, err := retryAIRunTelemetryWrite(context.Background(), "id", permanent)
	if n != 1 || calls != 1 || err == nil {
		t.Fatalf("non-retryable error repeated n=%d calls=%d err=%v", n, calls, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n, err = retryAIRunTelemetryWrite(ctx, "id", permanent)
	if n != 0 || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancelled audit retried n=%d calls=%d err=%v", n, calls, err)
	}
	if transientAIRunTelemetryError(&pgconn.PgError{Code: "23503"}) || transientAIRunTelemetryError(context.Canceled) {
		t.Fatal("permanent/cancelled errors classified transient")
	}
	if !transientAIRunTelemetryError(&pgconn.PgError{Code: "40P01"}) {
		t.Fatal("deadlock must be retryable")
	}
}

func TestTelemetryBoundedRetriesStopOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel()
	calls := 0
	n, err := retryAIRunTelemetryWrite(ctx, "id", func(_ context.Context, _ string) error {
		calls++
		return &pgconn.PgError{Code: "40001"}
	})
	if !errors.Is(err, context.DeadlineExceeded) || n < 1 || calls > 3 {
		t.Fatalf("deadline bypassed n=%d calls=%d err=%v", n, calls, err)
	}
}

func TestAITelemetrySameInferenceOperationIdempotent(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	for _, status := range []bool{false, true, true} {
		f.a.recordAIRun(ctx, tk, "context_update", "luna", "luna", "ciatto-ai", "req-test", "airq_same_telemetry_operation", 4*time.Millisecond, 42, 16, 10, 10, 0, 0, 4, 123, true, status)
	}
	var count int64
	var cost int64
	err := f.a.db.pool.QueryRow(ctx, "SELECT count(*),COALESCE(sum(cost_micros),0) FROM bot_ai_runs WHERE workspace_id=$1 AND task_id=$2 AND phase='context_update'", f.ws, tk.ID).Scan(&count, &cost)
	if err != nil || count != 1 || cost != 123 {
		t.Fatalf("duplicate inference charged %d times, cost %d err=%v", count, cost, err)
	}
	// Provider-less attempts remain different records so partial failures
	// are not silently replaced by the next expensive request.
	f.a.recordAIRun(ctx, tk, "plan", "luna", "", "", "", "", 4*time.Millisecond, 30, 0, 0, 0, 0, 0, 0, 0, false, false)
	f.a.recordAIRun(ctx, tk, "plan", "luna", "", "", "", "", 4*time.Millisecond, 30, 0, 0, 0, 0, 0, 0, 0, false, false)
	var unknown int
	err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_ai_runs WHERE workspace_id=$1 AND task_id=$2 AND phase='plan' AND NOT cost_known", f.ws, tk.ID).Scan(&unknown)
	if err != nil || unknown != 2 {
		t.Fatalf("missing unknown attempts=%d %v", unknown, err)
	}
	if strings.Contains(aiRunTelemetryErrorClassTextForTest(&pgconn.PgError{Code: "23503", Message: "secret:abc"}), "secret:abc") {
		t.Fatal("secret leaked in SQLSTATE classification")
	}
}

func aiRunTelemetryErrorClassTextForTest(err error) string {
	category, sqlstate := aiRunTelemetryErrorClass(err)
	return category + ":" + sqlstate
}
