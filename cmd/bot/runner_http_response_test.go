package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunnerJSONResponseContract(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"valid object", "{\"result\":\"fixture\"}", 200},
		{"valid array", "[1,2,3]", 200},
		{"valid null", "null", 200},
		{"empty", "", 502},
		{"truncated", "{\"result\":", 502},
		{"invalid upstream", "<html>synthetic private detail</html>", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeRunnerJSON(w, json.RawMessage(tc.body))
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
				t.Fatalf("unexpected response status=%d headers=%v", w.Code, w.Header())
			}
			if tc.status == http.StatusOK {
				if w.Body.String() != tc.body {
					t.Fatal("valid payload changed")
				}
			} else if !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Body.String(), "RUNNER_INVALID_RESPONSE") || strings.Contains(w.Body.String(), "synthetic private detail") {
				t.Fatal("unsafe error response")
			}
		})
	}
}
