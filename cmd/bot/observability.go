package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// Aggregate process metrics deliberately avoid workspace, user, bot, URL and
// credential labels. No ResponseWriter wrapper is used: streaming and WebSocket
// interfaces must remain intact.
type processMetrics struct {
	started        time.Time
	requests       atomic.Uint64
	inFlight       atomic.Int64
	durationMicros atomic.Uint64
}

func newProcessMetrics() *processMetrics {
	return &processMetrics{started: time.Now()}
}

func (m *processMetrics) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		m.requests.Add(1)
		m.inFlight.Add(1)
		defer func() {
			m.durationMicros.Add(uint64(time.Since(start).Microseconds()))
			m.inFlight.Add(-1)
		}()
		next.ServeHTTP(w, r)
	})
}

func (m *processMetrics) register(mux *http.ServeMux, token string) {
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		// This describes process liveness, not global service availability or
		// database readiness. The latter is independently tested by /health/ready.
		writeJSON(w, http.StatusOK, map[string]any{
			"service":        "ciatto-bot",
			"status":         "alive",
			"scope":          "process_liveness",
			"uptime_seconds": int64(time.Since(m.started).Seconds()),
			"readiness_url":  "/health/ready",
			"observed_at":    time.Now().UTC().Format(time.RFC3339),
		})
	})
	if token == "" {
		return
	}
	expected := sha256.Sum256([]byte(token))
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		scheme, presented, ok := strings.Cut(auth, " ")
		actual := sha256.Sum256([]byte(presented))
		if !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Monitoring credential required")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		fmt.Fprintf(w, "# HELP ciatto_bot_http_requests_total HTTP requests started, excluding metrics scrapes.\n# TYPE ciatto_bot_http_requests_total counter\nciatto_bot_http_requests_total %d\n", m.requests.Load())
		fmt.Fprintf(w, "# HELP ciatto_bot_http_requests_in_flight Current requests, including streaming requests.\n# TYPE ciatto_bot_http_requests_in_flight gauge\nciatto_bot_http_requests_in_flight %d\n", m.inFlight.Load())
		fmt.Fprintf(w, "# HELP ciatto_bot_http_request_duration_seconds_total Cumulative duration of completed requests.\n# TYPE ciatto_bot_http_request_duration_seconds_total counter\nciatto_bot_http_request_duration_seconds_total %.6f\n", float64(m.durationMicros.Load())/1e6)
		fmt.Fprintf(w, "# HELP ciatto_bot_process_uptime_seconds Process uptime in seconds.\n# TYPE ciatto_bot_process_uptime_seconds gauge\nciatto_bot_process_uptime_seconds %.3f\n", time.Since(m.started).Seconds())
	})
}
