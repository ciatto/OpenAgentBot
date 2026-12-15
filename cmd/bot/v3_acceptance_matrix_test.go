package main

import (
	"net/http"
	"testing"
)

func TestV3Stage6SaaSCreditsSmartRouterRAGExecutiveAndOps(t *testing.T) {
	_, ts, client := testParityApp(t)
	v3LocalAuth(t, client, ts.URL)

	// 1. SaaS Plans & Hosted Server quota enforcement (free plan allows 0 hosted servers)
	plansResp := doJSONReq(t, client, ts.URL, http.MethodGet, "/api/saas/plans", nil)
	var plansOut struct {
		Plans []struct {
			ID string `json:"id"`
		} `json:"plans"`
	}
	v3DecodeJSON(t, plansResp, &plansOut)
	if len(plansOut.Plans) < 4 {
		t.Fatalf("expected 4 seeded SaaS plans, got %d", len(plansOut.Plans))
	}

	srvFail := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/saas/hosted-servers", map[string]any{
		"name": "Agent Host 1", "region": "sa-east-1",
	})
	if srvFail.StatusCode != http.StatusForbidden {
		t.Fatalf("expected free plan hosted server limit 403, got %d", srvFail.StatusCode)
	}
	_ = srvFail.Body.Close()

	// Upgrade to pro (grants credits difference & unlocks 2 hosted servers)
	upgResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/saas/subscription", map[string]any{
		"plan_id": "pro", "billing_email": "elton@ciatto.app",
	})
	var upgOut struct {
		OK             bool  `json:"ok"`
		CreditsBalance int64 `json:"credits_balance"`
	}
	v3DecodeJSON(t, upgResp, &upgOut)
	if !upgOut.OK || upgOut.CreditsBalance < 250000 {
		t.Fatalf("unexpected pro upgrade: %+v", upgOut)
	}

	topupResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/saas/credits/topup", map[string]any{
		"credits": 50000, "description": "Pacote Extra",
	})
	var topOut struct {
		CreditsBalance int64 `json:"credits_balance"`
	}
	v3DecodeJSON(t, topupResp, &topOut)
	if topOut.CreditsBalance < 300000 {
		t.Fatalf("expected balance >= 300000 after topup, got %d", topOut.CreditsBalance)
	}

	srvOK := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/saas/hosted-servers", map[string]any{
		"name": "Ciatto Runner Cloud 24x7", "region": "us-east-1", "plan_tier": "performance",
	})
	var srvOut struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	v3DecodeJSON(t, srvOK, &srvOut)
	if srvOut.ID == "" || srvOut.Status != "running" {
		t.Fatalf("expected running hosted server, got %+v", srvOut)
	}

	payoutResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/marketplace/payouts/record", map[string]any{
		"listing_id": "tpl_devops_sre", "gross_cents": 10000,
	})
	var payOut struct {
		CreatorCents  int `json:"creator_cents"`
		PlatformCents int `json:"platform_cents"`
	}
	v3DecodeJSON(t, payoutResp, &payOut)
	if payOut.CreatorCents != 8000 || payOut.PlatformCents != 2000 {
		t.Fatalf("expected 80/20 split (8000/2000), got %+v", payOut)
	}

	// 2. Smart AI Router policy + preview
	polSave := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/ai/routing-policy", map[string]any{
		"strategy": "enterprise_strict", "max_cost_per_turn_usd": 0.50, "allowed_providers": []string{"antigravity", "claude"},
	})
	if polSave.StatusCode != http.StatusOK {
		t.Fatalf("routing policy save failed: %d", polSave.StatusCode)
	}
	_ = polSave.Body.Close()

	prevResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/ai/route-preview", map[string]any{
		"complexity": "high", "estimated_tokens": 2000,
	})
	var prevOut struct {
		Strategy string `json:"strategy"`
		Selected struct {
			ProviderID          string `json:"provider_id"`
			EnterpriseCompliant bool   `json:"enterprise_compliant"`
		} `json:"selected"`
	}
	v3DecodeJSON(t, prevResp, &prevOut)
	if prevOut.Strategy != "enterprise_strict" || !prevOut.Selected.EnterpriseCompliant {
		t.Fatalf("unexpected route preview: %+v", prevOut)
	}

	// 3. Data Global RAG Knowledge Hub + Ranked Search + Eval
	docResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/knowledge/docs", map[string]any{
		"collection":     "runbooks",
		"title":          "Guia de Failover Postgres 18",
		"content":        "Para recuperar Postgres 18 em produção use pg_rewind e valide réplica síncrona.",
		"tags":           []string{"postgres", "sre"},
		"retention_days": 365,
	})
	var docOut struct {
		ID string `json:"id"`
	}
	v3DecodeJSON(t, docResp, &docOut)

	searchResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/knowledge/search", map[string]any{
		"query": "recuperar postgres 18 failover", "collection": "runbooks", "limit": 5,
	})
	var searchOut struct {
		Hits []struct {
			ID string `json:"id"`
		} `json:"hits"`
	}
	v3DecodeJSON(t, searchResp, &searchOut)
	if len(searchOut.Hits) == 0 || searchOut.Hits[0].ID != docOut.ID {
		t.Fatalf("expected doc %s as top RAG hit, got %+v", docOut.ID, searchOut.Hits)
	}

	evalResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/knowledge/eval", map[string]any{
		"queries": []map[string]string{{"query": "pg_rewind postgres", "expected_doc_id": docOut.ID}},
	})
	var evalOut struct {
		Recall float64 `json:"recall"`
		MRR    float64 `json:"mrr"`
	}
	v3DecodeJSON(t, evalResp, &evalOut)
	if evalOut.Recall != 1.0 || evalOut.MRR != 1.0 {
		t.Fatalf("expected 1.0 recall & MRR, got %+v", evalOut)
	}

	// 4. Ciatto Ops Overview & Cryptographic Audit Chain Verification
	ovResp := doJSONReq(t, client, ts.URL, http.MethodGet, "/api/ops/overview", nil)
	var ovOut struct {
		PlanID             string `json:"plan_id"`
		HostedServersCount int64  `json:"hosted_servers_count"`
	}
	v3DecodeJSON(t, ovResp, &ovOut)
	if ovOut.PlanID != "pro" || ovOut.HostedServersCount < 1 {
		t.Fatalf("unexpected ops overview: %+v", ovOut)
	}

	audResp := doJSONReq(t, client, ts.URL, http.MethodGet, "/api/ops/audit/verify", nil)
	var audOut struct {
		OK          bool   `json:"ok"`
		ChainDigest string `json:"chain_digest"`
	}
	v3DecodeJSON(t, audResp, &audOut)
	if !audOut.OK || len(audOut.ChainDigest) != 64 {
		t.Fatalf("unexpected audit verify: %+v", audOut)
	}
}
