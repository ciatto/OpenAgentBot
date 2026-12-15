package main

import (
	"context"
	"testing"
)

func TestRuntimeSchemaRequiresIntentMigration(t *testing.T) {
	a := testDB(t)
	ready, err := a.runtimeSchemaReady(context.Background())
	if err != nil || !ready {
		t.Fatalf("migrated runtime schema is not ready: %v %v", ready, err)
	}
}

func TestConcurrencyConfigurationBounds(t *testing.T) {
	for _, value := range []string{"", "-1", "0", "17", "invalid"} {
		t.Setenv("CIATTO_BOT_WORKER_CONCURRENCY", value)
		if got := boundedEnvInt("CIATTO_BOT_WORKER_CONCURRENCY", 2, 1, 16); got != 2 {
			t.Fatalf("invalid %q accepted as %d", value, got)
		}
	}
	t.Setenv("CIATTO_BOT_WORKER_CONCURRENCY", "4")
	if got := boundedEnvInt("CIATTO_BOT_WORKER_CONCURRENCY", 2, 1, 16); got != 4 {
		t.Fatalf("valid concurrency ignored: %d", got)
	}
}
