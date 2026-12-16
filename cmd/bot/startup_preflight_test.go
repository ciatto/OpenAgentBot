package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenStartupPreflight(t *testing.T) {
	for _, k := range []string{"PGSERVICE", "PGSERVICEFILE", "PGOPTIONS", "PGAPPNAME", "PGHOSTADDR", "CIATTO_BOT_DB_MAX_CONNS", "AGENTBOT_DB_MAX_CONNS"} {
		t.Setenv(k, "")
	}
	cfg := config{mode: "local", environment: "development", databaseURL: "postgresql://fixture:synthetic@127.0.0.1:5432/agentbot_local_fixture?sslmode=disable", encryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), dist: t.TempDir()}
	if err := validateStartupConfig(cfg, "", "false"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name             string
		change           func(*config)
		metrics, migrate string
	}{
		{"missing database", func(c *config) { c.databaseURL = "" }, "", "false"},
		{"invalid database", func(c *config) { c.databaseURL = "postgresql://fixture:synthetic@[invalid" }, "", "false"},
		{"invalid key", func(c *config) { c.encryptionKey = "synthetic-invalid" }, "", "false"},
		{"insecure production DB", func(c *config) { c.environment = "production" }, "", "false"},
		{"invalid metrics", func(c *config) {}, "synthetic-secret", "false"},
		{"migration enabled", func(c *config) {}, "", "true"},
		{"migration ambiguous", func(c *config) {}, "", "yes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			copy := cfg
			c.change(&copy)
			err := validateStartupConfig(copy, c.metrics, c.migrate)
			if err == nil || strings.Contains(err.Error(), "synthetic") {
				t.Fatal("configuration not rejected or secret disclosed")
			}
		})
	}
	t.Setenv("CIATTO_BOT_DB_MAX_CONNS", "1")
	if err := validateStartupConfig(cfg, "", "false"); err == nil {
		t.Fatal("invalid pool accepted")
	}
	t.Setenv("CIATTO_BOT_DB_MAX_CONNS", "")
	r := startupConfigReport(cfg)
	if r["frontend"] != "missing" || r["database"] != "not_connected" || r["schema"] != "not_checked" || r["ai"] != "not_configured" || r["runtime"] != "not_started" {
		t.Fatal("false readiness")
	}
	if err := os.WriteFile(filepath.Join(cfg.dist, "index.html"), []byte("<html>fixture</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.aiClientSecret = "synthetic-incomplete"
	if r = startupConfigReport(cfg); r["frontend"] != "entry_present" || r["ai"] != "not_configured" {
		t.Fatal("incorrect partial status")
	}
	cfg.gatewayURL = "https://gateway.example.invalid"
	cfg.aiIssuer = "https://issuer.example.invalid"
	cfg.aiClientID = "fixture"
	cfg.aiAudience = "fixture"
	r = startupConfigReport(cfg)
	if r["ai"] != "configuration_present" {
		t.Fatal("explicit AI config not recognized")
	}
	b, _ := json.Marshal(r)
	for _, value := range []string{"synthetic", "postgresql://", cfg.dist, cfg.encryptionKey, "example.invalid"} {
		if strings.Contains(string(b), value) {
			t.Fatal("configuration leaked")
		}
	}
}
