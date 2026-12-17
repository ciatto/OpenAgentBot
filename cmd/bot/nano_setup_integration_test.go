package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

// Use a freshly built CLI and an isolated PostgreSQL fixture. The test actor
// makes explicit owner decisions. No decision comes from generated prose.
func TestNanoSetupRuntime(t *testing.T) {
	cli := os.Getenv("NANO_TEST_CLI")
	if cli == "" {
		t.Skip("set NANO_TEST_CLI to an absolute path")
	}
	cmd := exec.CommandContext(t.Context(), cli, "nano", "chat")
	cmd.Env = []string{"LANG=C"}
	cmd.Stdin = strings.NewReader("empresa de serviços\natendimento\nrevisar\n")
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var turn struct {
		Status string
		Result struct {
			Manifest v1TeamManifest
			SHA      string `json:"manifest_sha256"`
			Executed bool
			Setup    struct {
				Locale   string
				Autonomy string `json:"autonomy_default"`
				Nickname string `json:"agent_nickname"`
				Workflow workflows.Definition
				Enabled  bool
			}
		}
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if json.Unmarshal([]byte(lines[len(lines)-1]), &turn) != nil || turn.Status != "draft" || turn.Result.Executed {
		t.Fatal(string(raw))
	}
	m, s := turn.Result.Manifest, turn.Result.Setup
	if canonicalTeamManifestHash(m) != turn.Result.SHA || len(m.Agents) != 2 || len(m.Groups) != 2 || s.Autonomy != "supervised" || s.Locale != "pt-BR" || s.Enabled || s.Nickname != "nano_support" {
		t.Fatal("unexpected proposal")
	}
	f := newTenancyFixture(t)
	member := f.owner
	member.role = "member"
	if postTeamApply(t, f.a, member, m, false).Code != 403 {
		t.Fatal("member allowed")
	}
	for _, dry := range []bool{true, false, true} {
		r := postTeamApply(t, f.a, f.owner, m, dry)
		if r.Code != 200 {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	var id string
	if err := f.a.db.pool.QueryRow(t.Context(), "SELECT id FROM bots WHERE workspace_id=$1 AND nickname=$2 AND autonomy_mode='supervised'", f.ws, s.Nickname).Scan(&id); err != nil {
		t.Fatal(err)
	}
	prefs, _, err := f.a.readWorkspaceSettings(t.Context(), f.ws)
	if err != nil {
		t.Fatal(err)
	}
	prefs.Locale = s.Locale
	prefs.AutonomyDefault = s.Autonomy
	body, _ := json.Marshal(prefs)
	if serve(f.a, f.owner, f.a.saveWorkspaceSettingsHTTP, "POST", "/api/workspace/settings", string(body)).Code != 200 {
		t.Fatal("settings")
	}
	saved, ok, err := f.a.readWorkspaceSettings(t.Context(), f.ws)
	if err != nil || !ok || saved.AutonomyDefault != "supervised" || saved.Locale != "pt-BR" {
		t.Fatal("settings not stored")
	}
	d := s.Workflow
	order, err := workflows.ValidateDAG(d)
	if err != nil || strings.Join(order, ",") != "start,review,draft" || d.Nodes[1].Kind != "approval" || d.TriggerKind != "manual" || d.ID != "" {
		t.Fatal("unsafe workflow")
	}
	body, _ = json.Marshal(map[string]any{"name": d.Name, "trigger_kind": d.TriggerKind, "enabled": false, "nodes": d.Nodes, "edges": d.Edges, "bot_id": id})
	w := serve(f.a, f.owner, f.a.workflowSaveHTTP, "POST", "/api/workflows", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var n int
	if err := f.a.db.pool.QueryRow(t.Context(), "SELECT count(*) FROM bot_workflows WHERE workspace_id=$1 AND bot_id=$2 AND NOT enabled AND trigger_kind='manual'", f.ws, id).Scan(&n); err != nil || n != 1 {
		t.Fatal("manual workflow missing", err)
	}
}
