package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadinessHTTPMatchesPublishedContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "public", "openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]struct {
			Get struct {
				Responses map[string]struct {
					Content map[string]struct {
						Schema struct {
							Required   []string
							Properties map[string]json.RawMessage
						}
					}
				}
			}
		}
	}
	if err = json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	required := spec.Paths["/health/ready"].Get.Responses["200"].Content["application/json"].Schema.Required
	if len(required) != 5 {
		t.Fatal("readiness contract missing required fields")
	}
	for _, tc := range []struct {
		name, code, secret string
		pingErr, schemaErr error
		schema             bool
		status             int
	}{
		{"database unavailable", "NOT_READY", "", errors.New("private database detail"), nil, true, 503},
		{"schema unavailable", "SCHEMA_NOT_READY", "", nil, nil, false, 503},
		{"schema error", "SCHEMA_NOT_READY", "", nil, errors.New("private schema detail"), false, 503},
		{"optional services unavailable", "", "", nil, nil, true, 200},
		{"configured AI", "", "fixture", nil, nil, true, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schemaCalls, sandboxCalls := 0, 0
			h := runtimeReadinessHandler(config{mode: "cloud", aiClientSecret: tc.secret}, func(ctx context.Context) error {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 2*time.Second {
					t.Error("missing bounded dependency check")
				}
				return tc.pingErr
			}, func(ctx context.Context) (bool, error) { schemaCalls++; return tc.schema, tc.schemaErr }, func() string { sandboxCalls++; return "unavailable" })
			w := httptest.NewRecorder()
			h(w, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("unexpected status or caching: %d", w.Code)
			}
			if tc.pingErr != nil && schemaCalls != 0 {
				t.Fatal("schema checked despite unreachable database")
			}
			if tc.status != 200 {
				if sandboxCalls != 0 || !strings.Contains(w.Body.String(), tc.code) || strings.Contains(w.Body.String(), "private ") {
					t.Fatal("invalid failure contract")
				}
				return
			}
			var result map[string]string
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != len(required) {
				t.Fatal("runtime and published schema differ")
			}
			for _, field := range required {
				if _, ok := result[field]; !ok {
					t.Fatalf("missing field %s", field)
				}
			}
			wantAI := "missing"
			if tc.secret != "" {
				wantAI = "configured"
			}
			if result["status"] != "ready" || result["ai_credential"] != wantAI || result["python_sandbox"] != "unavailable" || sandboxCalls != 1 {
				t.Fatal("optional dependencies incorrectly gated readiness")
			}
		})
	}
}
