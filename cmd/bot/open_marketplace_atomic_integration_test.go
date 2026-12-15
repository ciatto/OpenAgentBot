package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Only a deliberately admitted disposable loopback database may be used.
func TestOpenMarketplaceAtomicInstallDisposableDB(t *testing.T) {
	if os.Getenv("AGENTBOT_MARKETPLACE_DISPOSABLE_DB") != "1" {
		t.Skip("explicit disposable database admission required")
	}
	cfg, err := pgx.ParseConfig(os.Getenv("CIATTO_BOT_TEST_DATABASE_URL"))
	if err != nil || cfg == nil {
		t.Fatal("invalid disposable database configuration")
	}
	ip := net.ParseIP(cfg.Host)
	if ip == nil || !ip.IsLoopback() || !strings.HasPrefix(cfg.Database, "agentbot_disposable_") {
		t.Fatal("requires dedicated loopback disposable database")
	}
	for _, fallback := range cfg.Fallbacks {
		if fallback == nil || net.ParseIP(fallback.Host) == nil || !net.ParseIP(fallback.Host).IsLoopback() {
			t.Fatal("non-loopback fallback refused")
		}
	}
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	existing, err := a.saveSkill(ctx, who, Skill{Name: "occupied", Procedure: "operator original", TrustLevel: "workspace"}, task{})
	if err != nil {
		t.Fatal(err)
	}
	slug := newID("fixture")
	manifest := `{"skills":[{"name":"fresh","procedure":"review me"},{"name":"occupied","procedure":"do not overwrite"}]}`
	if _, err = a.db.pool.Exec(ctx, `INSERT INTO bot_marketplace_listings(id,workspace_id,slug,kind,title,author_subject,visibility,manifest) VALUES($1,$2,$1,'skill_pack','Fixture',$3,'workspace',$4::jsonb)`, slug, who.workspace, who.subject, manifest); err != nil {
		t.Fatal(err)
	}
	install := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/fixture", strings.NewReader("{}"))
		req.SetPathValue("slug", slug)
		w := httptest.NewRecorder()
		a.marketplaceInstallHTTP(w, req, who)
		return w
	}
	if w := install(); w.Code != http.StatusConflict {
		t.Fatalf("expected conflict; status %d", w.Code)
	}
	var fresh, installs, packs, count int
	var procedure string
	var enabled bool
	err = a.db.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM bot_skills WHERE workspace_id=$1 AND name='fresh'),(SELECT count(*) FROM bot_marketplace_installs WHERE workspace_id=$1),(SELECT count(*) FROM bot_skill_packs WHERE workspace_id=$1),(SELECT install_count FROM bot_marketplace_listings WHERE id=$2)`, who.workspace, slug).Scan(&fresh, &installs, &packs, &count)
	if err != nil || fresh != 0 || installs != 0 || packs != 0 || count != 0 {
		t.Fatal("partial installation survived rollback", err)
	}
	if err = a.db.pool.QueryRow(ctx, `SELECT procedure,enabled FROM bot_skills WHERE workspace_id=$1 AND id=$2`, who.workspace, existing.ID).Scan(&procedure, &enabled); err != nil || procedure != "operator original" || !enabled {
		t.Fatal("existing skill changed")
	}
	if _, err = a.db.pool.Exec(ctx, `UPDATE bot_marketplace_listings SET manifest='{"skills":[{"name":"fresh","procedure":"review me"}]}'::jsonb WHERE id=$1`, slug); err != nil {
		t.Fatal(err)
	}
	if w := install(); w.Code != http.StatusOK {
		t.Fatalf("valid installation status %d", w.Code)
	}
	var trust, skillID string
	if err = a.db.pool.QueryRow(ctx, `SELECT id,trust_level,enabled FROM bot_skills WHERE workspace_id=$1 AND name='fresh'`, who.workspace).Scan(&skillID, &trust, &enabled); err != nil || trust != "community" || enabled {
		t.Fatal("staged state incorrect", err)
	}
	var revisions, audits int
	err = a.db.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM bot_marketplace_installs WHERE workspace_id=$1),(SELECT count(*) FROM bot_skill_packs WHERE workspace_id=$1),(SELECT install_count FROM bot_marketplace_listings WHERE id=$2),(SELECT count(*) FROM bot_skill_revisions WHERE workspace_id=$1 AND skill_id=$3),(SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND resource_id=$3)`, who.workspace, slug, skillID).Scan(&installs, &packs, &count, &revisions, &audits)
	if err != nil || installs != 1 || packs != 1 || count != 1 || revisions != 1 || audits != 1 {
		t.Fatal("atomic receipt incomplete", err)
	}
}
