package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleTeamYAML = "version: 1\nagents:\n  - nickname: bolt\n    name: Bolt\n    role: Engineering\n    instructions: Investigate tests\n    model_id: openai/gpt-6.2-sol\n    autonomy_mode: supervised\n  - nickname: analyst\n    name: Analyst\n    role: Research\ngroups:\n  - name: Engineering\n    kind: team\n    members: [bolt, analyst]\n    context: Ship safely\n"

func TestTeamManifestCanonicalValidationAndNoUnknownFields(t *testing.T) {
	manifest, hash, err := parseTeamManifest([]byte(sampleTeamYAML))
	if err != nil || len(hash) != 64 || len(manifest.Agents) != 2 || manifest.Agents[0].Nickname != "analyst" {
		t.Fatalf("manifest rejected: %q %+v %v", hash, manifest, err)
	}
	reversed := "version: 1\nagents:\n  - nickname: analyst\n    role: Research\n    name: Analyst\n  - nickname: bolt\n    autonomy_mode: supervised\n    model_id: openai/gpt-6.2-sol\n    instructions: Investigate tests\n    role: Engineering\n    name: Bolt\ngroups:\n  - name: Engineering\n    members: [analyst, bolt]\n    context: Ship safely\n    kind: team\n"
	_, second, err := parseTeamManifest([]byte(reversed))
	if err != nil || second != hash {
		t.Fatalf("same manifest order changed hash: %q %q %v", hash, second, err)
	}
	cases := []string{
		"version: 1\nagents: [{nickname: ../etc, name: Bolt, role: Tech}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech, token: secret}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech, autonomy_mode: unrestricted}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech},{nickname: bolt, name: Copy, role: Tech}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech}]\ngroups: [{name: A, members: [missing]}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech}]\ngroups: [{name: A, members: [bolt, bolt]}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech}]\ngroups: [{name: A, kind: sector, members: [bolt]}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech}]\n---\nversion: 1\nagents: []",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: Tech, instructions: &injected hello},{nickname: copy, name: Copy, role: Tech, instructions: *injected}]",
		"version: 1\nagents: [{nickname: bolt, name: Bolt, role: !tag Tech}]",
	}
	for _, raw := range cases {
		if _, _, err := parseTeamManifest([]byte(raw)); err == nil {
			t.Errorf("unsupported manifest accepted: %.130q", raw)
		}
	}
}

func TestTeamPlanIsDeterministicAndNeverDeletesRemote(t *testing.T) {
	manifest, hash, err := parseTeamManifest([]byte(sampleTeamYAML))
	if err != nil {
		t.Fatal(err)
	}
	remote := []remoteAgent{
		{ID: "bot_bolt", Nickname: "bolt", Name: "Bolt (old)", Role: "Engineering", Instructions: "Investigate tests", ModelID: "old-model", AutonomyMode: "supervised", Revision: 7},
		{ID: "bot_analyst", Nickname: "analyst", Name: "Analyst", Role: "Research", Revision: 2},
		{ID: "bot_extra", Nickname: "extra", Name: "Unmanaged", Role: "Sales", Revision: 11},
	}
	groups := []remoteGroup{{ID: "group_ops", Name: "Engineering", Kind: "team", Members: []string{"bot_analyst", "bot_bolt"}, Context: "Old context", Revision: 4}}
	plan, err := buildTeamPlan(manifest, hash, remote, groups)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.DryRun || !plan.NoImplicitDeletes || !plan.SnapshotNonAtomic {
		t.Fatalf("dangerous plan flags: %#v", plan)
	}
	if len(plan.Changes) != 2 {
		t.Fatalf("expected 2 update changes, got %#v", plan.Changes)
	}
	for _, change := range plan.Changes {
		if change.Action != "update" || change.ExpectedRevision == 0 || change.ID == "" {
			t.Fatalf("update without CAS info: %#v", change)
		}
		if strings.Contains(fmt.Sprint(change.Fields), "unmanaged") || change.Action == "delete" {
			t.Fatalf("unexpected plan: %#v", change)
		}
	}
	out, _ := json.Marshal(plan)
	if strings.Contains(string(out), "Investigate tests") || strings.Contains(string(out), "Old context") {
		t.Fatal("plan leaks prompt/context")
	}
	empty, _ := buildTeamPlan(manifest, hash, nil, nil)
	if len(empty.Changes) != 3 {
		t.Fatalf("expected 2 agents + 1 group creates: %#v", empty.Changes)
	}
	broken := []remoteGroup{{ID: "g", Name: "Engineering", Members: []string{"unknown_id"}, Revision: 1}}
	if _, err := buildTeamPlan(manifest, hash, remote, broken); err == nil {
		t.Fatal("unresolved members ignored")
	}
}

func TestTeamCLIReadOnlyPlanCheckAndValidate(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("team plan wrote to server: %s", r.Method)
		}
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer cbt_test_command_0123456789012345" {
			t.Errorf("missing scoped token")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/agents":
			_ = json.NewEncoder(w).Encode(map[string]any{"agents": []remoteAgent{
				{ID: "bot_bolt", Nickname: "bolt", Name: "Bolt", Role: "Engineering", Instructions: "Investigate tests", ModelID: "openai/gpt-6.2-sol", AutonomyMode: "supervised", Revision: 3},
				{ID: "bot_analyst", Nickname: "analyst", Name: "Analyst", Role: "Research", Revision: 2},
			}})
		case "/v1/groups":
			_ = json.NewEncoder(w).Encode(map[string]any{"groups": []remoteGroup{{ID: "group_ops", Name: "Engineering", Kind: "team", Context: "Ship safely", Members: []string{"bot_analyst", "bot_bolt"}, Revision: 2}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	t.Setenv("CIATTO_BOT_API_URL", srv.URL)
	t.Setenv("CIATTO_BOT_API_TOKEN", "cbt_test_command_0123456789012345")
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", "")
	file := filepath.Join(t.TempDir(), "team.yaml")
	if err := os.WriteFile(file, []byte(sampleTeamYAML), 0600); err != nil {
		t.Fatal(err)
	}
	valid, code := teamCommand(context.Background(), []string{"validate", "--file", file})
	if code != exitOK || valid.Status != "valid" || len(calls) != 0 {
		t.Fatalf("validation performed network call: code=%d %#v calls=%#v", code, valid, calls)
	}
	plan, code := teamCommand(context.Background(), []string{"plan", "--file", file})
	if code != exitOK || plan.Status != "in_sync" || len(calls) != 2 {
		t.Fatalf("plan failed: code=%d %+v calls=%#v", code, plan, calls)
	}
	check, code := teamCommand(context.Background(), []string{"check", "--file", file})
	if code != exitOK || check.Status != "in_sync" {
		t.Fatalf("in-sync check failed: %d %+v", code, check)
	}
	if len(calls) != 4 {
		t.Fatalf("unexpected external calls %#v", calls)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(sampleTeamYAML, "name: Bolt", "name: Bolt New", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	drift, code := teamCommand(context.Background(), []string{"check", "--file", file})
	if code != exitIncomplete || drift.OK || drift.Status != "drift" {
		t.Fatalf("drift check failed: %d %+v", code, drift)
	}
	var payload teamPlan
	if err := json.Unmarshal(drift.Result, &payload); err != nil || len(payload.Changes) != 1 || payload.Changes[0].Action != "update" {
		t.Fatalf("bad drift payload: %#v %v", payload, err)
	}
}

func TestTeamPlanWithReadOnlyTokenReceivesExpectedEndpoint(t *testing.T) {
	t.Setenv("CIATTO_BOT_API_TOKEN", "")
	file := filepath.Join(t.TempDir(), "team.yaml")
	if err := os.WriteFile(file, []byte(sampleTeamYAML), 0600); err != nil {
		t.Fatal(err)
	}
	valid, code := teamCommand(context.Background(), []string{"validate", "--file", file})
	if code != exitOK || !valid.OK {
		t.Fatalf("offline validate rejected: %d %+v", code, valid)
	}
	_, code = teamCommand(context.Background(), []string{"plan", "--file", file})
	if code != exitArgs {
		t.Fatalf("planning without token unexpectedly attempted: %d", code)
	}
}

func TestTeamCLIApplyUsesOnlyTransactionalWriteEndpoint(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/teams/apply" {
			t.Fatalf("unexpected apply request: %s %s", r.Method, r.URL.Path)
		}
		var in struct {
			ManifestSHA256 string       `json:"manifest_sha256"`
			Manifest       teamManifest `json:"manifest"`
			DryRun         bool         `json:"dry_run"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.ManifestSHA256) != 64 || len(in.Manifest.Agents) != 2 {
			t.Fatal("invalid canonical apply payload")
		}
		w.Header().Set("Content-Type", "application/json")
		if in.DryRun {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "drift", "dry_run": true, "changes": []map[string]any{{"resource": "agent", "key": "bolt", "action": "update"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "applied", "receipt": map[string]any{"manifest_sha256": in.ManifestSHA256, "receipt_sha256": strings.Repeat("a", 64)}})
	}))
	defer srv.Close()
	t.Setenv("CIATTO_BOT_API_URL", srv.URL)
	t.Setenv("CIATTO_BOT_API_TOKEN", "cbt_write_command_012345678901234")
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", "")
	file := filepath.Join(t.TempDir(), "team.yaml")
	if err := os.WriteFile(file, []byte(sampleTeamYAML), 0600); err != nil {
		t.Fatal(err)
	}
	out, code := teamCommand(context.Background(), []string{"apply", "--file", file})
	if code != exitOK || !out.OK || out.Status != "applied" || calls != 1 {
		t.Fatalf("apply failed: %d %+v calls=%d", code, out, calls)
	}
	out, code = teamCommand(context.Background(), []string{"apply", "--check", "--file", file})
	if code != exitIncomplete || out.OK || out.Status != "drift" || calls != 2 {
		t.Fatalf("apply check failed: %d %+v calls=%d", code, out, calls)
	}
}

func TestTeamManifestV2SupportsSectorParentDeterministically(t *testing.T) {
	raw := `version: 2
agents:
  - nickname: bolt
    name: Bolt
    role: Engineering
groups:
  - name: Platform
    kind: sector
    members: [bolt]
  - name: Runtime
    kind: team
    parent: Platform
    members: [bolt]
`
	m, hash, err := parseTeamManifest([]byte(raw))
	if err != nil || len(hash) != 64 || len(m.Groups) != 2 || m.Groups[1].Parent != "Platform" {
		t.Fatalf("v2 hierarchy rejected: %+v %q %v", m, hash, err)
	}
	bad := strings.Replace(raw, "parent: Platform", "parent: Runtime", 1)
	if _, _, err := parseTeamManifest([]byte(bad)); err == nil {
		t.Fatal("self parent accepted")
	}
	bad = strings.Replace(raw, "parent: Platform", "parent: Missing", 1)
	if _, _, err := parseTeamManifest([]byte(bad)); err == nil {
		t.Fatal("missing parent accepted")
	}
}

func TestTeamPlanV1RejectsExistingNestedTeam(t *testing.T) {
	m, hash, err := parseTeamManifest([]byte(sampleTeamYAML))
	if err != nil {
		t.Fatal(err)
	}
	parentID := "group_sector"
	agents := []remoteAgent{{ID: "bot_bolt", Nickname: "bolt", Name: "Bolt", Role: "Engineering"}, {ID: "bot_analyst", Nickname: "analyst", Name: "Analyst", Role: "Research"}}
	groups := []remoteGroup{
		{ID: parentID, Name: "Platform", Kind: "sector", Members: []string{"bot_bolt"}},
		{ID: "group_engineering", Name: "Engineering", Kind: "team", ParentID: &parentID, Members: []string{"bot_bolt", "bot_analyst"}},
	}
	if _, err := buildTeamPlan(m, hash, agents, groups); err == nil {
		t.Fatal("v1 plan must not detach existing nested team")
	}
}
