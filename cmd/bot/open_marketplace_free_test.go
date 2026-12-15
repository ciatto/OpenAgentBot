package main

import (
	"github.com/ciatto/OpenAgentBot/internal/marketplace"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenMarketplaceRejectsNonzeroPriceBeforeDB(t *testing.T) {
	a := &application{}
	for _, price := range []string{"1", "4900", "-1"} {
		r := httptest.NewRequest("POST", "/api/marketplace/publish", strings.NewReader(`{"title":"fixture","price_cents":`+price+`}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.marketplacePublishHTTP(w, r, actor{subject: "fixture"})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "PAID_LISTINGS_UNAVAILABLE") {
			t.Fatalf("nonzero price not rejected: %d", w.Code)
		}
	}
}

func TestOpenMarketplaceBuiltinsFree(t *testing.T) {
	items := marketplace.BuiltinCatalog()
	if len(items) == 0 {
		t.Fatal("empty built-in catalog")
	}
	for _, item := range items {
		if item.PriceCents != 0 {
			t.Fatalf("built-in price not zero: %s", item.Slug)
		}
	}
}
