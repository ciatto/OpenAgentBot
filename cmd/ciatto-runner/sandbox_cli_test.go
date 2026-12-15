package main

import (
	"strings"
	"testing"
)

func TestSandboxCommandRejectsUnconfiguredOrMalformedInput(t *testing.T) {
	if status := sandboxCommand(nil); status != 2 {
		t.Fatalf("empty sandbox args=%d", status)
	}
	if status := sandboxCommand([]string{"exec", "--repo", "/tmp"}); status != 2 {
		t.Fatalf("incomplete sandbox args=%d", status)
	}
	t.Setenv("CIATTO_RUNNER_SANDBOX_IMAGES", "")
	fake := "golang@sha256:" + strings.Repeat("a", 64)
	if status := sandboxCommand([]string{"exec", "--repo", "/tmp", "--image", fake, "--", "true"}); status != 4 {
		t.Fatalf("unapproved image was allowed; status=%d", status)
	}
}

func TestSandboxCommandRejectsRemoteLikeArguments(t *testing.T) {
	if status := sandboxCommand([]string{"run_turn"}); status != 2 {
		t.Fatalf("unapproved remote method=%d", status)
	}
}
