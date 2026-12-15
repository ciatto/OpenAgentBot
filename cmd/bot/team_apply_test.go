package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func postTeamApply(t *testing.T, a *application, who actor, m v1TeamManifest, dry bool) *httptest.ResponseRecorder {
	t.Helper()
	if err := validateV1TeamManifest(&m); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(v1TeamApplyRequest{ManifestSHA256: canonicalTeamManifestHash(m), Manifest: m, DryRun: dry})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/teams/apply", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	a.v1TeamApplyHTTP(rec, req, who)
	return rec
}

func TestTeamApplyAtomicIdempotentAndNoImplicitDeletes(t *testing.T) {
	f := newTenancyFixture(t)
	m := v1TeamManifest{Version: 1, Agents: []v1TeamAgent{{Nickname: f.bot.Nickname, Name: "Engineer Updated", Role: "Engineering", Instructions: "Ship safely"}, {Nickname: "analyst", Name: "Analyst", Role: "Research"}}, Groups: []v1TeamGroup{{Name: "Delivery", Kind: "team", Context: "Shared", Members: []string{f.bot.Nickname, "analyst"}}}}
	dry := postTeamApply(t, f.a, f.owner, m, true)
	if dry.Code != 200 || !strings.Contains(dry.Body.String(), `"status":"drift"`) {
		t.Fatalf("dry run: %d %s", dry.Code, dry.Body.String())
	}
	var count int
	_ = f.a.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM bots WHERE workspace_id=$1`, f.ws).Scan(&count)
	if count != 1 {
		t.Fatalf("dry run mutated bots: %d", count)
	}
	first := postTeamApply(t, f.a, f.owner, m, false)
	if first.Code != 200 || !strings.Contains(first.Body.String(), `"status":"applied"`) {
		t.Fatalf("apply: %d %s", first.Code, first.Body.String())
	}
	var receipt struct {
		Receipt struct {
			ID            string `json:"id"`
			ReceiptSHA256 string `json:"receipt_sha256"`
		} `json:"receipt"`
	}
	if json.Unmarshal(first.Body.Bytes(), &receipt) != nil || receipt.Receipt.ID == "" || len(receipt.Receipt.ReceiptSHA256) != 64 {
		t.Fatalf("bad receipt: %s", first.Body.String())
	}
	_ = f.a.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM bots WHERE workspace_id=$1`, f.ws).Scan(&count)
	if count != 2 {
		t.Fatalf("apply count=%d", count)
	}
	replay := postTeamApply(t, f.a, f.owner, m, false)
	var replayReceipt struct {
		Receipt struct {
			ID            string `json:"id"`
			ReceiptSHA256 string `json:"receipt_sha256"`
		} `json:"receipt"`
	}
	if json.Unmarshal(replay.Body.Bytes(), &replayReceipt) != nil || replay.Code != 200 || replay.Header().Get("X-Idempotent-Replay") != "true" || replayReceipt.Receipt.ID != receipt.Receipt.ID || replayReceipt.Receipt.ReceiptSHA256 != receipt.Receipt.ReceiptSHA256 {
		t.Fatalf("replay mismatch: %d %q %s", replay.Code, replay.Header().Get("X-Idempotent-Replay"), replay.Body.String())
	}
	sync := postTeamApply(t, f.a, f.owner, m, true)
	if sync.Code != 200 || !strings.Contains(sync.Body.String(), `"status":"in_sync"`) {
		t.Fatalf("post apply drift: %s", sync.Body.String())
	}
}

func TestTeamApplyRollsBackEarlierWritesWhenLaterInsertConflicts(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	archived, err := f.a.saveBot(ctx, f.owner, Bot{Name: "Archived", Nickname: "archived_dup", Role: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(ctx, `UPDATE bot_revisions SET snapshot=jsonb_set(snapshot,'{archived}','true'::jsonb) WHERE workspace_id=$1 AND resource_id=$2 AND revision=$3 AND kind='bot'`, f.ws, archived.ID, archived.Revision); err != nil {
		t.Fatal(err)
	}
	m := v1TeamManifest{Version: 1, Agents: []v1TeamAgent{{Nickname: "aaa_new", Name: "First", Role: "Test"}, {Nickname: "archived_dup", Name: "Conflict", Role: "Test"}}}
	rec := postTeamApply(t, f.a, f.owner, m, false)
	if rec.Code >= 200 && rec.Code < 300 {
		t.Fatalf("conflict unexpectedly succeeded: %s", rec.Body.String())
	}
	var count int
	_ = f.a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bots WHERE workspace_id=$1 AND nickname='aaa_new'`, f.ws).Scan(&count)
	if count != 0 {
		t.Fatalf("partial write survived rollback: %d", count)
	}
	_ = f.a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_team_applies WHERE workspace_id=$1`, f.ws).Scan(&count)
	if count != 0 {
		t.Fatalf("receipt survived rollback: %d", count)
	}
}

func TestTeamApplyV2CreatesSectorAndParentTeam(t *testing.T) {
	f := newTenancyFixture(t)
	m := v1TeamManifest{Version: 2, Agents: []v1TeamAgent{{Nickname: f.bot.Nickname, Name: f.bot.Name, Role: "Engineering"}}, Groups: []v1TeamGroup{
		{Name: "Platform", Kind: "sector", Members: []string{f.bot.Nickname}},
		{Name: "Runtime", Kind: "team", Parent: "Platform", Members: []string{f.bot.Nickname}},
	}}
	rec := postTeamApply(t, f.a, f.owner, m, false)
	if rec.Code != 200 {
		t.Fatalf("hierarchy apply: %d %s", rec.Code, rec.Body.String())
	}
	groups, err := f.a.groups(t.Context(), f.ws)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Group{}
	for _, g := range groups {
		byName[g.Name] = g
	}
	sector, team := byName["Platform"], byName["Runtime"]
	if sector.ID == "" || sector.Kind != "sector" || sector.ParentID != nil {
		t.Fatalf("bad sector: %+v", sector)
	}
	if team.ID == "" || team.Kind != "team" || team.ParentID == nil || *team.ParentID != sector.ID {
		t.Fatalf("bad child team: %+v sector=%+v", team, sector)
	}
	sync := postTeamApply(t, f.a, f.owner, m, true)
	if sync.Code != 200 || !strings.Contains(sync.Body.String(), `"status":"in_sync"`) {
		t.Fatalf("hierarchy drift after apply: %s", sync.Body.String())
	}
}

func TestTeamApplyV1CannotDetachNestedTeam(t *testing.T) {
	f := newTenancyFixture(t)
	m := v1TeamManifest{Version: 2, Agents: []v1TeamAgent{{Nickname: f.bot.Nickname, Name: f.bot.Name, Role: "Engineering"}}, Groups: []v1TeamGroup{
		{Name: "Platform", Kind: "sector", Members: []string{f.bot.Nickname}},
		{Name: "Runtime", Kind: "team", Parent: "Platform", Members: []string{f.bot.Nickname}},
	}}
	if rec := postTeamApply(t, f.a, f.owner, m, false); rec.Code != 200 {
		t.Fatalf("setup v2: %d %s", rec.Code, rec.Body.String())
	}
	v1 := m
	v1.Version = 1
	v1.Groups = []v1TeamGroup{{Name: "Runtime", Kind: "team", Members: []string{f.bot.Nickname}}}
	rec := postTeamApply(t, f.a, f.owner, v1, false)
	if rec.Code >= 200 && rec.Code < 300 {
		t.Fatalf("v1 detached nested team: %d %s", rec.Code, rec.Body.String())
	}
	groups, err := f.a.groups(t.Context(), f.ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.Name == "Runtime" && (g.ParentID == nil || *g.ParentID == "") {
			t.Fatal("nested team detached")
		}
	}
}
