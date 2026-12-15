package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"
)

type aiQuotaPolicy struct {
	Scope             string `json:"scope"`
	MonthlyTokens     int64  `json:"monthly_tokens"`
	RequestsPerMinute int64  `json:"requests_per_minute"`
	DailyBudgetNanos  int64  `json:"daily_budget_nanos_usd"`
	UnlimitedMonthly  bool   `json:"unlimited_monthly_tokens"`
	UnlimitedRPM      bool   `json:"unlimited_requests_per_minute"`
}
type aiQuotaSpend struct {
	Tokens    int64 `json:"tokens"`
	CostNanos int64 `json:"cost_nanos_usd"`
}
type aiQuotaSnapshot struct {
	Policy        aiQuotaPolicy `json:"policy"`
	MonthlySpend  aiQuotaSpend  `json:"monthly_spend"`
	DailySpend    aiQuotaSpend  `json:"daily_spend"`
	MonthResetsAt time.Time     `json:"month_resets_at"`
	DayResetsAt   time.Time     `json:"day_resets_at"`
	Source        string        `json:"scope_source"`
	SuperAdmin    bool          `json:"is_super_admin"`
}

func (a *application) ownAIQuota(ctx context.Context) (aiQuotaSnapshot, error) {
	var snapshot aiQuotaSnapshot
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	token, err := a.aiBearer(ctx)
	if err != nil {
		return snapshot, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", a.cfg.gatewayURL+"/v1/quota/self", nil)
	if err != nil {
		return snapshot, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return snapshot, errors.New("consulta de cota indisponível")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return snapshot, errors.New("gateway não autorizou a consulta de cota deste aplicativo")
	}
	var wire struct {
		Data aiQuotaSnapshot `json:"data"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&wire); err != nil {
		return snapshot, errors.New("resposta de cota inválida")
	}
	snapshot = wire.Data
	if snapshot.Policy.Scope != "application" || snapshot.SuperAdmin || snapshot.Policy.UnlimitedMonthly || snapshot.Policy.UnlimitedRPM || snapshot.Policy.MonthlyTokens <= 0 || snapshot.Policy.RequestsPerMinute <= 0 || snapshot.Policy.DailyBudgetNanos <= 0 || snapshot.MonthlySpend.Tokens < 0 || snapshot.MonthlySpend.CostNanos < 0 || snapshot.DailySpend.CostNanos < 0 || snapshot.DailySpend.Tokens < 0 || snapshot.MonthResetsAt.IsZero() || snapshot.DayResetsAt.IsZero() {
		return aiQuotaSnapshot{}, errors.New("resposta de cota fora do contrato")
	}
	switch snapshot.Source {
	case "default", "override", "application_default_env":
	default:
		return aiQuotaSnapshot{}, errors.New("origem de cota inválida")
	}
	return snapshot, nil
}
func (a *application) enrichAIQuotaError(ctx context.Context, err error) error {
	var aiErr *aiResponseError
	if !errors.As(err, &aiErr) || !isAIQuotaError(err) {
		return err
	}
	snapshot, readErr := a.ownAIQuota(ctx)
	if readErr != nil {
		return err
	}
	aiErr.Quota = &snapshot
	// Operational telemetry belongs to the service operator. Shared application
	// spend is never copied into a workspace's model context, memory or chat.
	log.Printf("ciatto-bot ai-quota code=%s scope_source=%s monthly_limit=%d monthly_used=%d daily_budget_nanos=%d daily_spend_nanos=%d", aiErr.Code, snapshot.Source, snapshot.Policy.MonthlyTokens, snapshot.MonthlySpend.Tokens, snapshot.Policy.DailyBudgetNanos, snapshot.DailySpend.CostNanos)
	return aiErr
}
func (a *application) inspectCoordinatorAIQuota(ctx context.Context, t task) (any, error) {
	if _, err := a.coordinatorOwner(ctx, t); err != nil {
		return nil, err
	}
	snapshot, err := a.ownAIQuota(ctx)
	if err != nil {
		return nil, err
	}
	// The service application may serve multiple workspaces. Reveal limits and
	// reset times, never application-wide spend, usage, IDs or remaining balance.
	return map[string]any{"scope": "service_application", "workspace_usage": false, "monthly_token_limit": snapshot.Policy.MonthlyTokens, "requests_per_minute_limit": snapshot.Policy.RequestsPerMinute, "month_resets_at": snapshot.MonthResetsAt, "day_resets_at": snapshot.DayResetsAt, "source": "ciatto_ai_authenticated_self_quota", "observed_at": time.Now().UTC()}, nil
}
