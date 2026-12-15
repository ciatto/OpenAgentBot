package main

import (
	"github.com/ciatto/OpenAgentBot/internal/marketplace"
	"testing"
)

func TestOpenMarketplaceInstallBoundary(t *testing.T) {
	for _, c := range []struct {
		name     string
		manifest marketplace.ListingManifest
		grants   []string
		auto     bool
		want     string
	}{
		{"free template", marketplace.ListingManifest{Template: &marketplace.AgentTemplateSpec{Name: "fixture"}}, nil, false, ""},
		{"free skill", marketplace.ListingManifest{Skill: &marketplace.SkillSpec{Name: "fixture"}}, nil, false, ""},
		{"mcp", marketplace.ListingManifest{MCP: &marketplace.MCPBundleSpec{ID: "fixture", Endpoint: "https://fixture.invalid/mcp"}}, nil, false, "MCP_MANUAL_SETUP_REQUIRED"},
		{"requested permission", marketplace.ListingManifest{RequiredPermissions: []string{"fixture.read"}}, nil, false, "MARKETPLACE_PERMISSIONS_REQUIRE_REVIEW"},
		{"client grant", marketplace.ListingManifest{}, []string{"fixture.read"}, false, "MARKETPLACE_PERMISSIONS_REQUIRE_REVIEW"},
		{"auto update", marketplace.ListingManifest{}, nil, true, "MARKETPLACE_AUTO_UPDATE_UNAVAILABLE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := marketplaceInstallBoundary(c.manifest, c.grants, c.auto); got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}
