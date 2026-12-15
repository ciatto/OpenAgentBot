package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenCommercialRoutesAbsent(t *testing.T) {
	mux := http.NewServeMux()
	a := &application{}
	a.registerPublicAndAPIRoutes(mux)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/saas/plans"},
		{"GET", "/api/saas/subscription"},
		{"POST", "/api/saas/subscription"},
		{"GET", "/api/saas/credits/ledger"},
		{"POST", "/api/saas/credits/topup"},
		{"GET", "/api/saas/hosted-servers"},
		{"POST", "/api/saas/hosted-servers"},
		{"POST", "/api/saas/hosted-servers/fixture/start"},
		{"DELETE", "/api/saas/hosted-servers/fixture"},
		{"GET", "/api/marketplace/payouts"},
		{"POST", "/api/marketplace/payouts/record"},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		_, pattern := mux.Handler(r)
		if pattern != "" && !(c.method == "GET" && c.path == "/api/marketplace/payouts" && pattern == "GET /api/marketplace/payouts") {
			t.Fatalf("commercial route registered: %s", pattern)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("commercial route status: %d", w.Code)
		}
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/providers"},
		{"GET", "/api/marketplace/fixture-listing"},
		{"GET", "/api/ai/routing-policy"},
		{"GET", "/api/knowledge/docs"},
	} {
		_, pattern := mux.Handler(httptest.NewRequest(c.method, c.path, nil))
		if pattern == "" {
			t.Fatalf("core route missing: %s", c.path)
		}
	}
}
