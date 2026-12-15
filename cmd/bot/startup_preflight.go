package main

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// This is a configuration check, not a connectivity or schema readiness probe.
func validateStartupConfig(cfg config, metricsToken, autoMigrate string) error {
	if autoMigrate != "false" {
		return errors.New("Automatic runtime schema migration is disabled; use an explicit reviewed initialization or migration procedure.")
	}
	if cfg.databaseURL == "" {
		return errors.New("AgentBot requires an explicit DATABASE_URL or DATABASE_URL_FILE")
	}
	key, err := base64.StdEncoding.DecodeString(cfg.encryptionKey)
	if err != nil || len(key) != 32 {
		return errors.New("CIATTO_BOT_ENCRYPTION_KEY must be a base64 32-byte key")
	}
	db, err := pgxpool.ParseConfig(cfg.databaseURL)
	if err != nil {
		return errors.New("DATABASE_URL is invalid")
	}
	if cfg.environment == "production" {
		if err := requireVerifiedDatabaseTLS(db.ConnConfig); err != nil {
			return err
		}
	}
	if err := configureDatabasePool(db); err != nil {
		return err
	}
	if metricsToken != "" && (len(metricsToken) < 32 || strings.ContainsAny(metricsToken, " \t\r\n\x00")) {
		return errors.New("CIATTO_BOT_METRICS_TOKEN must be at least 32 characters without whitespace")
	}
	return nil
}

func startupConfigReport(cfg config) map[string]string {
	web := "missing"
	// Merely detect a regular entry file. Do not claim compiled assets or a
	// functional frontend based on that file alone.
	if info, err := os.Lstat(filepath.Join(cfg.dist, "index.html")); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		web = "entry_present"
	}
	ai := "not_configured"
	if newClientCredentialsAIToken(cfg) != nil {
		ai = "configuration_present"
	}
	return map[string]string{
		"status": "configuration_valid", "mode": cfg.mode, "environment": cfg.environment,
		"database": "not_connected", "schema": "not_checked", "frontend": web,
		"ai": ai, "runtime": "not_started",
	}
}
