package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func quotaFixture() aiQuotaSnapshot {
	return aiQuotaSnapshot{Policy: aiQuotaPolicy{Scope: "application", MonthlyTokens: 5000000, RequestsPerMinute: 300, DailyBudgetNanos: 50000000000}, MonthlySpend: aiQuotaSpend{Tokens: 6123456, CostNanos: 12345678901}, DailySpend: aiQuotaSpend{Tokens: 6123456, CostNanos: 12345678901}, MonthResetsAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), DayResetsAt: time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC), Source: "default"}
}
func TestQuotaDiagnosisUsesServiceIdentityAndKeepsSharedSpendOutOfWorkspace(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	reads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/quota/self" || r.URL.RawQuery != "" || r.Header.Get("Authorization") == "" {
			t.Error("wrong own-quota contract")
		}
		reads++
		writeJSON(w, 200, map[string]any{"data": quotaFixture()})
	}))
	defer server.Close()
	f.a.cfg.gatewayURL = server.URL
	result, err := f.a.inspectCoordinatorAIQuota(context.Background(), tk)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	for _, secret := range []string{"6123456", "12345678901", "monthly_spend", "daily_spend", "application_id", "organization_id"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("shared usage leaked: %s", raw)
		}
	}
	inputErr := &aiResponseError{Status: 429, Code: "MONTHLY_TOKEN_QUOTA_EXCEEDED"}
	got := f.a.enrichAIQuotaError(context.Background(), inputErr)
	if !isAIQuotaError(got) || inputErr.Quota == nil || !strings.Contains(inputErr.UserMessage(), "5000000") || strings.Contains(inputErr.UserMessage(), "12345678901") {
		t.Fatal(got)
	}
	if reads != 2 {
		t.Fatal(reads)
	}
	tk.BotID = "specialist"
	if _, err := f.a.inspectCoordinatorAIQuota(context.Background(), tk); err == nil {
		t.Fatal("specialist received quota authority")
	}
	if reads != 2 {
		t.Fatal("unauthorized read sent")
	}
}
func TestOwnQuotaRejectsOrganizationAggregationAndRedirects(t *testing.T) {
	for _, mode := range []string{"organization", "redirect", "malformed"} {
		a := &application{ai: staticAIToken("test")}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode {
			case "redirect":
				http.Redirect(w, r, "http://127.0.0.1:1/no-credentials", 302)
			case "malformed":
				writeJSON(w, 200, map[string]any{"data": map[string]any{"scope_source": "private-injected-text"}})
			default:
				s := quotaFixture()
				s.Policy.Scope = "organization"
				writeJSON(w, 200, map[string]any{"data": s})
			}
		}))
		a.cfg.gatewayURL = server.URL
		if _, err := a.ownAIQuota(context.Background()); err == nil {
			t.Fatalf("accepted %s", mode)
		}
		server.Close()
	}
}
