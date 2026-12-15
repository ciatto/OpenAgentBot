package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

func TestV3Stage2ProvidersBrowserAndComputerUse(t *testing.T) {
	app, srv, client := testParityApp(t)
	v3LocalAuth(t, client, srv.URL)

	// Configure injectable RuntimeManager for isolated install/switch verification
	app.providers.RuntimeMgr = providers.NewRuntimeManagerWithExec(app.cfg.dataDir, func(_ context.Context, dir, _ string, _ ...string) ([]byte, error) {
		binDir := filepath.Join(dir, "node_modules", ".bin")
		_ = os.MkdirAll(binDir, 0755)
		_ = os.WriteFile(filepath.Join(binDir, "grok"), []byte("#!/bin/sh\necho grok-1.0\n"), 0755)
		return []byte("ok"), nil
	})

	// 1. Provider Catalog has all 12 dedicated adapters
	resp := doJSONReq(t, client, srv.URL, http.MethodGet, "/api/providers/catalog", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("catalog status=%d", resp.StatusCode)
	}
	var cat struct {
		Adapters []struct {
			ProviderID string `json:"provider_id"`
		} `json:"adapters"`
	}
	v3DecodeJSON(t, resp, &cat)
	if len(cat.Adapters) != 12 {
		t.Fatalf("expected 12 dedicated adapters, got %d", len(cat.Adapters))
	}

	// 2. Isolated install + switch + diagnostics + settings for Grok
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/providers/grok/runtime/install", map[string]any{"version": "1.0.0"})
	if resp.StatusCode != 200 {
		t.Fatalf("install runtime status=%d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/providers/grok/runtime/install", map[string]any{"version": "1.1.0"})
	if resp.StatusCode != 200 {
		t.Fatalf("install 1.1.0 status=%d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/providers/grok/runtime/switch", map[string]any{"version": "1.0.0"})
	if resp.StatusCode != 200 {
		t.Fatalf("switch status=%d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/providers/grok/settings", map[string]any{
		"settings": map[string]any{"live_search": true},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("settings status=%d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doJSONReq(t, client, srv.URL, http.MethodGet, "/api/providers/grok/diagnostics", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("diagnostics status=%d", resp.StatusCode)
	}
	var diagOut struct {
		Diagnostics struct {
			Installed bool `json:"installed"`
		} `json:"diagnostics"`
	}
	v3DecodeJSON(t, resp, &diagOut)
	if !diagOut.Diagnostics.Installed {
		t.Fatalf("expected installed=true in diagnostics")
	}

	// 3. Browser named profile with proxy + recording -> workflow + human handoff resolve
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/browser/profiles", map[string]any{
		"name":       "Shared Research Profile",
		"proxy_url":  "socks5://127.0.0.1:9050",
		"shared":     true,
		"user_agent": "CiattoTestAgent/3.0",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("save profile status=%d", resp.StatusCode)
	}
	var prof struct {
		ID string `json:"id"`
	}
	v3DecodeJSON(t, resp, &prof)

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/bots/ciatto/browser/recordings", map[string]any{
		"name":       "Checkout Audit",
		"profile_id": prof.ID,
		"start_url":  "https://example.com",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("start recording status=%d", resp.StatusCode)
	}
	var rec struct {
		ID string `json:"id"`
	}
	v3DecodeJSON(t, resp, &rec)

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/bots/ciatto/browser/recordings/"+rec.ID+"/step", map[string]any{
		"action": "click",
		"x":      100,
		"y":      200,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("add recording step status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/bots/ciatto/browser/recordings/"+rec.ID+"/to-workflow", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("convert recording status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/bots/ciatto/browser/handoffs", map[string]any{
		"reason":  "captcha",
		"message": "Complete verification",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create handoff status=%d", resp.StatusCode)
	}
	var ho struct {
		ID string `json:"id"`
	}
	v3DecodeJSON(t, resp, &ho)
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/bots/ciatto/browser/handoffs/"+ho.ID+"/resolve", map[string]any{"status": "resolved"})
	if resp.StatusCode != 200 {
		t.Fatalf("resolve handoff status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	// 4. Granular Computer Use policy enforcement
	resp = doJSONReq(t, client, srv.URL, http.MethodPost, "/api/computer/permissions", map[string]any{
		"allow_screenshot": false,
		"allow_click":      true,
		"allow_type":       true,
		"allow_key":        true,
		"allow_open_app":   false,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("save computer permissions status=%d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doJSONReq(t, client, srv.URL, http.MethodGet, "/api/computer/screenshot", nil)
	if resp.StatusCode == 200 {
		t.Fatalf("expected screenshot blocked when allow_screenshot=false")
	}
	resp.Body.Close()
}
