package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAIErrorAllowlistPreservesQuotaWithoutLeakingBody(t *testing.T) {
	for _, code := range []string{"MONTHLY_TOKEN_QUOTA_EXCEEDED", "DAILY_BUDGET_EXCEEDED", "RATE_LIMITED", "secret-do-not-expose"} {
		err := readAIResponseError(&http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"` + code + `","message":"private-secret"}}`))})
		if strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
		expected := !strings.Contains(code, "secret")
		if isAIQuotaError(err) != expected {
			t.Fatal(err)
		}
	}
	if isAIQuotaError(nil) {
		t.Fatal("nil classified as quota")
	}
}
func TestPromptCacheBoundaryExcludesDynamicData(t *testing.T) {
	prefix := strings.Repeat("instrução estável\n", 400)
	a := prefix + taskDynamicBoundary + "private-memory-A"
	b := prefix + taskDynamicBoundary + "private-memory-B"
	if promptCachePrefixBytesV2(a, "plan") != len(prefix) || promptCachePrefixBytesV2(b, "plan_retry") != len(prefix) {
		t.Fatal("dynamic content crossed boundary")
	}
	if promptCachePrefixBytesV2("short"+taskDynamicBoundary, "plan") != 0 {
		t.Fatal("short prompt boundary")
	}
}

func TestQuotaStopsPlannerAndReadinessAfterOneCall(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	for _, phase := range []string{"plan", "readiness"} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				w.WriteHeader(404)
				return
			}
			calls++
			writeJSON(w, 429, map[string]any{"error": map[string]string{"code": "MONTHLY_TOKEN_QUOTA_EXCEEDED", "message": "private-secret"}})
		}))
		f.a.cfg.gatewayURL = server.URL
		if phase == "plan" {
			_, _, ok, err := f.a.plannerActionV2(context.Background(), tk, "", "test prompt", actionCatalogV2(), 0)
			if ok || !isAIQuotaError(err) {
				t.Fatalf("planner: ok=%v err=%v", ok, err)
			}
		} else {
			_, err := f.a.answerReadinessV2(context.Background(), tk, "", fallbackExecutionBrief("test"), "test", "", "", 0)
			if !isAIQuotaError(err) {
				t.Fatal(err)
			}
		}
		server.Close()
		if calls != 1 {
			t.Fatalf("%s made %d calls after quota denial", phase, calls)
		}
	}
}
