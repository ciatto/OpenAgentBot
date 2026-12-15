package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/marketplace"
	"github.com/jackc/pgx/v5"
)

func TestOpenMarketplaceStagesCommunitySkills(t *testing.T) {
	listing := marketplace.Listing{Slug: "fixture", Manifest: marketplace.ListingManifest{Skills: []marketplace.SkillSpec{
		{Name: " fixture ", Description: " example ", Procedure: " inspect ", Version: "1"},
	}}}
	got, err := prepareMarketplaceSkills(listing)
	if err != nil || len(got) != 1 {
		t.Fatal("valid fixture rejected", err)
	}
	sk := got[0]
	if sk.Name != "fixture" || sk.Procedure != "inspect" || sk.TrustLevel != "community" || sk.Enabled || sk.SourceKind != "imported" || sk.AllowedTools != "" || sk.ContentHash != marketplace.DigestSkill("fixture", "example", "inspect") {
		t.Fatal("unsafe import state")
	}
	listing.Manifest.Skill = &marketplace.SkillSpec{Name: "fixture", Procedure: "another"}
	if _, err = prepareMarketplaceSkills(listing); !errors.Is(err, errInvalid) {
		t.Fatal("duplicate normalized name accepted")
	}
	listing.Manifest.Skill = nil
	listing.Manifest.Skills[0].Procedure = " "
	if _, err = prepareMarketplaceSkills(listing); !errors.Is(err, errInvalid) {
		t.Fatal("empty procedure accepted")
	}
	listing.Manifest.Skills[0].Procedure = strings.Repeat("x", 100001)
	if _, err = prepareMarketplaceSkills(listing); !errors.Is(err, errInvalid) {
		t.Fatal("oversize accepted")
	}
}

type marketplaceConflictTx struct {
	pgx.Tx
	called bool
}
type marketplaceConflictRow struct{}

func (marketplaceConflictRow) Scan(...any) error { return pgx.ErrNoRows }
func (f *marketplaceConflictTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if !strings.Contains(sql, "ON CONFLICT(workspace_id,bot_id,name) DO NOTHING") || strings.Contains(sql, "DO UPDATE") {
		panic("unsafe conflict policy")
	}
	f.called = true
	return marketplaceConflictRow{}
}
func TestOpenMarketplaceConflictDoesNotOverwrite(t *testing.T) {
	listing := marketplace.Listing{Slug: "fixture", Manifest: marketplace.ListingManifest{Skill: &marketplace.SkillSpec{Name: "fixture", Procedure: "review"}}}
	skills, err := prepareMarketplaceSkills(listing)
	if err != nil {
		t.Fatal(err)
	}
	tx := &marketplaceConflictTx{}
	if _, err := insertMarketplaceSkillTx(context.Background(), tx, actor{}, skills[0]); !errors.Is(err, errConflict) || !tx.called {
		t.Fatal("conflict was not propagated")
	}
	tx.called = false
	skills[0].TrustLevel = "verified"
	if _, err := insertMarketplaceSkillTx(context.Background(), tx, actor{}, skills[0]); !errors.Is(err, errInvalid) || tx.called {
		t.Fatal("unverified promotion reached database")
	}
}
func TestOpenMarketplaceUpdatesRequireReview(t *testing.T) {
	a := &application{}
	for _, body := range []string{`{"force":false}`, `{"force":true}`} {
		w := httptest.NewRecorder()
		a.marketplaceInstallUpdateHTTP(w, httptest.NewRequest("POST", "/fixture", strings.NewReader(body)), actor{})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "MARKETPLACE_UPDATE_REVIEW_REQUIRED") {
			t.Fatal("update unexpectedly accepted")
		}
	}
}
