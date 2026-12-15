package providers

import (
	"context"
	"strings"
	"testing"
)

func TestACPBridgeCredentialRotationInvalidatesNativeSession(t *testing.T) {
	d := NewACPDriver(ProviderAntigravity, nil)
	defer d.Shutdown(context.Background())
	account := AccountConfig{ID: "default"}
	req := TurnRequest{
		WorkDir:      "/tmp/isolated",
		AutonomyMode: AutonomyAutonomous,
		MCPServers: []MCPServerSpec{{
			Name:        "ciatto",
			URL:         "http://127.0.0.1:31999/mcp",
			BearerToken: "token-only-first-turn-should-not-leak",
			Headers:     map[string]string{"X-Workspace": "local"},
		}},
	}
	first := d.acpConfigKey(account, req)
	if strings.Contains(first, req.MCPServers[0].BearerToken) {
		t.Fatal("MCP bearer token was exposed in provider session key")
	}
	same := req
	same.MCPServers = []MCPServerSpec{{Name: "ciatto", URL: req.MCPServers[0].URL,
		BearerToken: req.MCPServers[0].BearerToken,
		Headers:     map[string]string{"X-Workspace": "local"}}}
	if got := d.acpConfigKey(account, same); first != got {
		t.Fatal("same MCP identity has nondeterministic session key")
	}
	next := req
	next.MCPServers = append([]MCPServerSpec(nil), req.MCPServers...)
	next.MCPServers[0].BearerToken = "token-only-second-turn-should-not-leak"
	if got := d.acpConfigKey(account, next); got == first {
		t.Fatal("MCP token rotation incorrectly reused revoked native session")
	} else if strings.Contains(got, next.MCPServers[0].BearerToken) {
		t.Fatal("rotated MCP token was exposed in session key")
	}
	next.MCPServers[0].BearerToken = req.MCPServers[0].BearerToken
	next.MCPServers[0].Headers = map[string]string{"X-Workspace": "other"}
	if got := d.acpConfigKey(account, next); got == first {
		t.Fatal("MCP header credential change did not invalidate session")
	}
}

func TestProviderManagerReleasesEphemeralSessionTracking(t *testing.T) {
	manager := NewManager(t.TempDir())
	defer manager.Shutdown(context.Background())
	key := "ephemeral-session"
	manager.mu.Lock()
	manager.activeDriver[key] = ProviderAntigravity
	manager.mu.Unlock()
	if err := manager.CloseSession(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	_, exists := manager.activeDriver[key]
	manager.mu.Unlock()
	if exists {
		t.Fatal("manager retained provider identity after session close")
	}
	if err := manager.CloseSession(context.Background(), key); err != nil {
		t.Fatal("duplicate closure should be idempotent", err)
	}
}
