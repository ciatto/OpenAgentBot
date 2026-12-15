package main

import (
	"context"
	"net/http"
	"time"
)

// Report the health of required runtime dependencies without conflating
// optional AI or sandbox availability with database/schema readiness.
func runtimeReadinessHandler(cfg config, ping func(context.Context) error, schemaReady func(context.Context) (bool, error), sandboxStatus func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ping(ctx) != nil {
			writeError(w, 503, "NOT_READY", "Database unavailable")
			return
		}
		if ready, err := schemaReady(ctx); err != nil || !ready {
			writeError(w, 503, "SCHEMA_NOT_READY", "Runtime schema unavailable or migration required")
			return
		}
		// The AI credential is reported, not gated: sign-in and workspace data
		// stay available while a rotated service secret is being provisioned.
		aiCredential := "configured"
		if cfg.aiClientSecret == "" {
			aiCredential = "missing"
		}
		// Reported, not gated: run_python fails visibly to the agent when the
		// sandbox is unavailable, and every other capability keeps working.
		writeJSON(w, 200, map[string]string{"status": "ready", "version": version, "mode": cfg.mode, "ai_credential": aiCredential, "python_sandbox": sandboxStatus()})
	}
}
