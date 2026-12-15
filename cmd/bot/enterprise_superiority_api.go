package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

func (a *application) loadRoutingPolicy(ctx context.Context, ws string) providers.RoutingPolicy {
	pol := providers.RoutingPolicy{Strategy: "balanced", MaxCostPerTurnUSD: 0.25}
	var allowedRaw, fallbackRaw []byte
	err := a.db.pool.QueryRow(ctx, `
SELECT strategy,max_cost_per_turn_usd,allowed_providers,fallback_chain
FROM bot_ai_routing_policies WHERE workspace_id=$1`, ws).
		Scan(&pol.Strategy, &pol.MaxCostPerTurnUSD, &allowedRaw, &fallbackRaw)
	if err == nil {
		_ = json.Unmarshal(allowedRaw, &pol.AllowedProviders)
		_ = json.Unmarshal(fallbackRaw, &pol.FallbackChain)
	}
	return pol
}

func (a *application) aiRoutingPolicyGetHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	writeJSON(w, http.StatusOK, map[string]any{"policy": a.loadRoutingPolicy(r.Context(), who.workspace)})
}

func (a *application) aiRoutingPolicySaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in providers.RoutingPolicy
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	switch in.Strategy {
	case "balanced", "lowest_cost", "highest_quality", "latency", "enterprise_strict":
	default:
		in.Strategy = "balanced"
	}
	allowedBytes, _ := json.Marshal(in.AllowedProviders)
	if len(allowedBytes) == 0 || string(allowedBytes) == "null" {
		allowedBytes = []byte(`[]`)
	}
	fbBytes, _ := json.Marshal(in.FallbackChain)
	if len(fbBytes) == 0 || string(fbBytes) == "null" {
		fbBytes = []byte(`[]`)
	}
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_ai_routing_policies(workspace_id,strategy,max_cost_per_turn_usd,allowed_providers,fallback_chain)
VALUES($1,$2,$3,$4,$5)
ON CONFLICT(workspace_id) DO UPDATE SET
  strategy=EXCLUDED.strategy,
  max_cost_per_turn_usd=EXCLUDED.max_cost_per_turn_usd,
  allowed_providers=EXCLUDED.allowed_providers,
  fallback_chain=EXCLUDED.fallback_chain,
  updated_at=now()`, who.workspace, in.Strategy, in.MaxCostPerTurnUSD, allowedBytes, fbBytes)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"policy": in})
}

func (a *application) aiRoutePreviewHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Complexity      string                   `json:"complexity"`
		EstimatedTokens int                      `json:"estimated_tokens"`
		PolicyOverride  *providers.RoutingPolicy `json:"policy"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in)
	}
	pol := a.loadRoutingPolicy(r.Context(), who.workspace)
	if in.PolicyOverride != nil {
		pol = *in.PolicyOverride
	}
	dec, err := providers.SelectOptimalRoute(pol, providers.DefaultRouterCatalog(), in.Complexity, in.EstimatedTokens)
	if err != nil {
		writeError(w, http.StatusBadRequest, "ROUTING_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dec)
}

// Data Global RAG Knowledge Hub

func (a *application) knowledgeDocsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	collection := strings.TrimSpace(r.URL.Query().Get("collection"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,collection,title,content,tags,retention_until,eval_score,updated_at,revision,COALESCE(bot_id,'')
FROM bot_knowledge_docs
WHERE workspace_id=$1 AND (retention_until IS NULL OR retention_until>now()) AND ($2='' OR collection=$2) AND ($3 OR (bot_id IS NULL AND NOT COALESCE(import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false)))
ORDER BY updated_at DESC LIMIT 100`, who.workspace, collection, who.role == "owner")
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	docs := []map[string]any{}
	for rows.Next() {
		var id, col, title, content string
		var tags json.RawMessage
		var retention *time.Time
		var evalScore float64
		var updated time.Time
		var revision int
		var botID string
		if rows.Scan(&id, &col, &title, &content, &tags, &retention, &evalScore, &updated, &revision, &botID) == nil {
			docs = append(docs, map[string]any{
				"id":              id,
				"collection":      col,
				"title":           title,
				"content":         content,
				"tags":            tags,
				"retention_until": retention,
				"eval_score":      evalScore,
				"revision":        revision,
				"bot_id":          botID,
				"updated_at":      updated,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"docs": docs})
}

func (a *application) knowledgeDocSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in knowledgeVersionInput
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	id, revision, err := a.saveKnowledgeVersion(r.Context(), who, in)
	if err == errKnowledgeImportConflict {
		writeError(w, http.StatusConflict, err.Error(), "Chave de importação já utilizada com outro conteúdo ou documento expirado.")
		return
	}
	if err == errKnowledgeLearningCapacity {
		writeError(w, http.StatusConflict, err.Error(), "Limite de 4096 identidades de aprendizado protegidas por workspace atingido. Revogações não liberam identidades.")
		return
	}
	if err == errKnowledgeQuota {
		writeError(w, http.StatusConflict, err.Error(), "Limite de 100 documentos ou 8 MiB de conteúdo retido por workspace atingido.")
		return
	}

	if err == errKnowledgeRevisionConflict || err == errKnowledgeRevisionLimit {
		writeError(w, http.StatusConflict, err.Error(), "Documento mudou, expirou ou atingiu o limite de versões.")
		return
	}
	if err != nil {
		apiError(w, err)
		return
	}
	collection := strings.TrimSpace(in.Collection)
	if collection == "" {
		collection = "general"
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "revision": revision, "collection": collection, "title": strings.TrimSpace(in.Title)})
}

func (a *application) knowledgeDocDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) knowledgeSearchHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Mode       string `json:"mode,omitempty"`
		BotID      string `json:"bot_id,omitempty"`
		Query      string `json:"query"`
		Collection string `json:"collection"`
		Limit      int    `json:"limit"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.BotID != "" && who.role != "owner" {
		writeError(w, http.StatusForbidden, "KNOWLEDGE_OWNER_REQUIRED", "Prévia por agente exige proprietário.")
		return
	}
	var hits []map[string]any
	var err error
	switch in.Mode {
	case "", "lexical":
		hits, err = a.searchKnowledgeDocsForBot(r.Context(), who.workspace, in.BotID, in.Query, in.Collection, in.Limit)
	case "hybrid_local":
		hits, err = a.searchKnowledgeHybridForBot(r.Context(), who.workspace, in.BotID, in.Query, in.Collection, in.Limit)
	default:
		apiError(w, errInvalid)
		return
	}
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits, "count": len(hits)})
}

func (a *application) knowledgeEvalHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Queries []struct {
			Query         string `json:"query"`
			ExpectedDocID string `json:"expected_doc_id"`
		} `json:"queries"`
	}
	if err := readBody(w, r, &in); err != nil || len(in.Queries) == 0 {
		apiError(w, errInvalid)
		return
	}
	var hitsCount int
	var mrrSum float64
	for _, q := range in.Queries {
		results, err := a.searchKnowledgeDocs(r.Context(), who.workspace, q.Query, "", 5)
		if err != nil {
			continue
		}
		for rank, hit := range results {
			if hit["id"] == q.ExpectedDocID {
				hitsCount++
				rr := 1.0 / float64(rank+1)
				mrrSum += rr
				_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_knowledge_docs SET eval_score=$3 WHERE workspace_id=$1 AND id=$2`,
					who.workspace, q.ExpectedDocID, rr)
				break
			}
		}
	}
	n := float64(len(in.Queries))
	writeJSON(w, http.StatusOK, map[string]any{
		"evaluated":   len(in.Queries),
		"hits_at_5":   hitsCount,
		"recall_at_5": math.Round((float64(hitsCount)/n)*1000) / 1000,
		"recall":      math.Round((float64(hitsCount)/n)*1000) / 1000,
		"mrr":         math.Round((mrrSum/n)*1000) / 1000,
	})
}

// Ciatto Ops Governance & Audit Integrity Chain

func (a *application) opsOverviewHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var botsCount, hostsCount, runnersCount, pendingApprovals, wfCount, kDocsCount, auditCount int64
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bots WHERE workspace_id=$1`, who.workspace).Scan(&botsCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_host_servers WHERE workspace_id=$1`, who.workspace).Scan(&hostsCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_runners WHERE workspace_id=$1 AND status<>'revoked'`, who.workspace).Scan(&runnersCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_approvals WHERE workspace_id=$1 AND status='pending'`, who.workspace).Scan(&pendingApprovals)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_workflows WHERE workspace_id=$1`, who.workspace).Scan(&wfCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_knowledge_docs WHERE workspace_id=$1`, who.workspace).Scan(&kDocsCount)
	_ = a.db.pool.QueryRow(r.Context(), `SELECT count(*) FROM bot_audit WHERE workspace_id=$1`, who.workspace).Scan(&auditCount)

	writeJSON(w, http.StatusOK, map[string]any{
		"bots_count":           botsCount,
		"hosts_count":          hostsCount,
		"runners_count":        runnersCount,
		"pending_approvals":    pendingApprovals,
		"workflows_count":      wfCount,
		"knowledge_docs_count": kDocsCount,
		"audit_entries_count":  auditCount,
	})
}

func (a *application) opsAuditVerifyHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT seq,actor_id,action,resource_id,COALESCE(revision,0),created_at
FROM bot_audit WHERE workspace_id=$1 ORDER BY seq ASC LIMIT 5000`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()

	prev := strings.Repeat("0", 64)
	count := 0
	for rows.Next() {
		var seq, rev int64
		var actorID, action, resID string
		var created time.Time
		if rows.Scan(&seq, &actorID, &action, &resID, &rev, &created) == nil {
			line := fmt.Sprintf("%s|%d|%s|%s|%s|%d|%s", prev, seq, actorID, action, resID, rev, created.UTC().Format(time.RFC3339Nano))
			sum := sha256.Sum256([]byte(line))
			prev = hex.EncodeToString(sum[:])
			count++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"total_entries": count,
		"chain_digest":  prev,
		"verified_at":   time.Now().UTC(),
	})
}
