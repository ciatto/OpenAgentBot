package main

import "testing"

func TestWorkerLimitsRejectUnboundedConfiguration(t *testing.T) {
	for _, value := range []string{"", "0", "-1", "1000000", "invalid"} {
		t.Setenv("AUDIT_WORKER_LIMIT", value)
		if got := boundedEnvInt("AUDIT_WORKER_LIMIT", 2, 1, 16); got != 2 {
			t.Fatalf("value %q escaped safety bounds: %d", value, got)
		}
	}
	t.Setenv("AUDIT_WORKER_LIMIT", " 8 ")
	if got := boundedEnvInt("AUDIT_WORKER_LIMIT", 2, 1, 16); got != 8 {
		t.Fatalf("valid concurrency ignored: %d", got)
	}
	a := &application{cfg: config{workerConcurrency: 16, workspaceConcurrency: 3}}
	if a.workerConcurrency() != 16 || a.workspaceConcurrency() != 3 {
		t.Fatal("application did not honor bounded concurrency")
	}
}
