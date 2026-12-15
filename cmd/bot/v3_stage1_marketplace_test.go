package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
)

func TestV3Stage1MarketplaceRevisionsPacksDeepLinksAndTransfer(t *testing.T) {
	app, srv, client := testParityApp(t)
	_ = app
	v3LocalAuth(t, client, srv.URL)

	// 1. Marketplace catalog contains >=8 templates, >=4 apps, >=3 packs, >=6 skills
	resp := doJSONReq(t, client, srv.URL, http.MethodGet, "/api/marketplace", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("marketplace list status=%d", resp.StatusCode)
	}
	var cat struct {
		Listings []struct {
			Slug string `json:"slug"`
			Kind string `json:"kind"`
		} `json:"listings"`
	}
	v3DecodeJSON(t, resp, &cat)
	if len(cat.Listings) < 21 {
		t.Fatalf("expected >=21 builtin listings, got %d", len(cat.Listings))
	}

	// 2. Install an Activity Template (creates configured Bot + bundled Skills)
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/marketplace/tpl-eng-fullstack/install", map[string]any{
		"nickname": "eng_v3_test",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("install template status=%d", resp.StatusCode)
	}
	var tplRes struct {
		InstalledBot struct {
			ID       string `json:"id"`
			Nickname string `json:"nickname"`
		} `json:"installed_bot"`
	}
	v3DecodeJSON(t, resp, &tplRes)
	if tplRes.InstalledBot.ID == "" || tplRes.InstalledBot.Nickname != "eng_v3_test" {
		t.Fatalf("unexpected template bot: %+v", tplRes)
	}

	// 3. MCP app installation is rejected without modifying connections or grants.
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/marketplace/app-github-devtools/install", map[string]any{
		"target_bot_id":       tplRes.InstalledBot.ID,
		"granted_permissions": []string{"repo:read", "pr:review"},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected manual MCP setup, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 4. Install Skill Pack + verify immutable revisions & local modification protection
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/marketplace/pack-engineering-pro/install", map[string]any{
		"target_bot_id": "",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("install skill pack status=%d", resp.StatusCode)
	}
	var packInstallRes struct {
		InstallID       string `json:"install_id"`
		InstalledSkills []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"installed_skills"`
	}
	v3DecodeJSON(t, resp, &packInstallRes)
	wantSkills := map[string]bool{
		"code-review-rigoroso":   true,
		"repo-code-intelligence": true,
		"sql-tuning-postgres":    true,
		"incident-postmortem":    true,
	}
	if len(packInstallRes.InstalledSkills) != len(wantSkills) {
		t.Fatalf("expected %d installed skills in pack, got %d", len(wantSkills), len(packInstallRes.InstalledSkills))
	}
	for _, skill := range packInstallRes.InstalledSkills {
		if skill.ID == "" || !wantSkills[skill.Name] {
			t.Fatalf("missing identity, unexpected or duplicated skill: %+v", skill)
		}
		delete(wantSkills, skill.Name)
	}
	if len(wantSkills) != 0 {
		t.Fatalf("missing skills: %v", wantSkills)
	}
	skillID := packInstallRes.InstalledSkills[0].ID

	// Edit skill locally -> creates revision 2
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/skills/"+skillID+"/revise", map[string]any{
		"description": "Custom local description",
		"procedure":   "LOCAL OVERRIDE PROCEDURE",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("revise skill status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	// Verify immutable revisions history (>=2 revisions)
	resp = doJSONReq(t, client, srv.URL, http.MethodGet, "/api/skills/"+skillID+"/revisions", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("list revisions status=%d", resp.StatusCode)
	}
	var revList struct {
		Revisions []struct {
			Revision  int    `json:"revision"`
			Procedure string `json:"procedure"`
		} `json:"revisions"`
	}
	v3DecodeJSON(t, resp, &revList)
	if len(revList.Revisions) < 2 {
		t.Fatalf("expected >=2 immutable revisions, got %d", len(revList.Revisions))
	}

	// Both update modes are unavailable until the reviewed transactional update flow exists.
	for _, force := range []bool{false, true} {
		resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/marketplace/installs/"+packInstallRes.InstallID+"/update", map[string]any{"force": force})
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("expected update review conflict, got %d", resp.StatusCode)
		}
		resp.Body.Close()
	}

	// Restore revision 2 preserves history
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/skills/"+skillID+"/revisions/2/restore", map[string]any{})
	if resp.StatusCode != 200 {
		t.Fatalf("restore revision status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	// 5. Publish bot with share link & resolve deep link
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/marketplace/publish", map[string]any{
		"kind":       "agent",
		"bot_id":     tplRes.InstalledBot.ID,
		"title":      "Public Eng Bot",
		"summary":    "Published test agent",
		"visibility": "public",
		"slug":       "pub-eng-bot-test",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSONReq(t, client, srv.URL, http.MethodGet, "/api/open/marketplace/pub-eng-bot-test", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("deeplink resolve status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	// 6. Grok Bot ZIP import
	var grokBuf bytes.Buffer
	zw := zip.NewWriter(&grokBuf)
	for name, body := range map[string]string{
		"agent.json":          `{"name":"Grok Sales","nickname":"grok_sales","role":"Sales"}`,
		"SOUL.md":             "Always verify CRM state.",
		"skills/crm/SKILL.md": "---\nname: grok-crm\ndescription: CRM steps\n---\n1. Log interaction.",
	} {
		f, _ := zw.Create(name)
		_, _ = f.Write([]byte(body))
	}
	_ = zw.Close()

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/import/grok-zip", map[string]any{
		"zip_base64": base64.StdEncoding.EncodeToString(grokBuf.Bytes()),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grok zip import status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	// 7. Portable Instance Export + Import
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/instance/export", map[string]any{
		"include_history": true,
		"format":          "json",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("instance export status=%d", resp.StatusCode)
	}
	var exp struct {
		ZipBase64 string `json:"zip_base64"`
		BotCount  int    `json:"bot_count"`
	}
	v3DecodeJSON(t, resp, &exp)
	if exp.BotCount < 2 || exp.ZipBase64 == "" {
		t.Fatalf("unexpected export: %+v", exp)
	}

	raw, _ := base64.StdEncoding.DecodeString(exp.ZipBase64)
	if len(raw) == 0 {
		t.Fatal("empty export bytes")
	}
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/instance/import", map[string]any{
		"zip_base64": exp.ZipBase64,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("instance import status=%d", resp.StatusCode)
	}
	var imp map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&imp)
	resp.Body.Close()
	if imp["imported"] != true {
		t.Fatalf("expected imported=true, got %+v", imp)
	}
}
