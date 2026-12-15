package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProcessMetricsFailClosedAndCountOnlyServiceTraffic(t *testing.T) {
	m := newProcessMetrics()
	mux := http.NewServeMux()
	m.register(mux, strings.Repeat("x", 40))
	mux.HandleFunc("GET /workspace", func(w http.ResponseWriter, r *http.Request) {
		if m.inFlight.Load() != 1 {
			t.Error("in-flight count not recorded")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	h := m.observe(mux)
	call := func(path, authorization string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", authorization)
		h.ServeHTTP(w, req)
		return w
	}
	for _, auth := range []string{"", "Bearer wrong", "Basic " + strings.Repeat("x", 40)} {
		w := call("/metrics", auth)
		if w.Code != 401 || strings.Contains(w.Body.String(), "ciatto_bot_http_requests_total") {
			t.Fatalf("metrics leaked: %d", w.Code)
		}
	}
	if w := call("/workspace", ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
	w := call("/metrics", "Bearer "+strings.Repeat("x", 40))
	for _, part := range []string{"ciatto_bot_http_requests_total 1\n", "ciatto_bot_http_requests_in_flight 0\n", "ciatto_bot_http_request_duration_seconds_total ", "ciatto_bot_process_uptime_seconds "} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), part) {
			t.Fatalf("metrics missing %s: %d %s", part, w.Code, w.Body.String())
		}
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("metrics must not be cached")
	}
	w = call("/status", "")
	var status map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status["scope"] != "process_liveness" || status["readiness_url"] != "/health/ready" {
		t.Fatalf("invalid process status: %s", w.Body.String())
	}
	observed, ok := status["observed_at"].(string)
	if !ok {
		t.Fatal("status observation time missing")
	}
	instant, err := time.Parse(time.RFC3339, observed)
	if err != nil || time.Since(instant) > 5*time.Second || time.Since(instant) < 0 {
		t.Fatal("status must report the current observation time")
	}
}

func TestMetricsDisabledByDefault(t *testing.T) {
	mux := http.NewServeMux()
	newProcessMetrics().register(mux, "")
	mux.Handle("/", staticSPA(t.TempDir()))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
