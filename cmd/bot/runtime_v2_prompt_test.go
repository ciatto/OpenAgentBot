package main

import (
	"strings"
	"testing"
)

func TestRuntimeV2PlannerPromptPolicyBoundaries(t *testing.T) {
	bot := Bot{ID: "ciatto", Name: "Fixture", Nickname: "fixture"}
	tk := task{Input: "fixture objective"}
	build := func(role string, callback, direct bool) (string, string) {
		return runtimeV2PlannerPrompt(tk, bot, actor{role: role}, callback, direct, "", "fixture request", "discovery fixture", "memory fixture", "schedule fixture", "group fixture", "history fixture", "tool fixture", []byte("{}"))
	}
	owner, catalog := build("owner", false, false)
	if !strings.Contains(catalog, coordinatorAdminCatalog()) || !strings.Contains(owner, untrustedEvidencePolicy()) {
		t.Fatal("owner catalog or trust boundary lost")
	}
	_, member := build("member", false, false)
	if strings.Contains(member, coordinatorAdminCatalog()) {
		t.Fatal("admin catalog exposed to member")
	}
	callback, restricted := build("owner", true, false)
	if strings.Contains(restricted, coordinatorAdminCatalog()) || !strings.Contains(restricted, "somente síntese textual") || !strings.Contains(callback, restricted) {
		t.Fatal("callback restriction lost")
	}
	direct, _ := build("owner", false, true)
	for _, value := range []string{"memory fixture", "schedule fixture", "group fixture", "history fixture", "discovery fixture"} {
		if strings.Contains(direct, value) {
			t.Fatalf("direct read included unrelated context: %s", value)
		}
	}
	if !strings.Contains(direct, "tool fixture") || !strings.Contains(direct, toolMetadataTrustPolicy()) {
		t.Fatal("direct read tool scope lost")
	}
}
