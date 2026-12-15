package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenDistributionPrivateBridgeRoutesAbsent(t *testing.T) {
	mux := http.NewServeMux()
	a := &application{}
	a.registerPublicAndAPIRoutes(mux)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/muse/accounts"},
		{"POST", "/api/muse/accounts"},
		{"POST", "/api/muse/accounts/fixture/setup"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		_, pattern := mux.Handler(r)
		if pattern != "" {
			t.Fatalf("private integration unexpectedly registered: %s", pattern)
		}
	}
	_, pattern := mux.Handler(httptest.NewRequest("GET", "/api/providers", nil))
	if pattern != "GET /api/providers" {
		t.Fatal("general provider catalog missing")
	}
}
