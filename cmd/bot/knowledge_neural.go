package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ciatto/OpenAgentBot/internal/aitoken"
	"github.com/jackc/pgx/v5"
)

var errKnowledgeNeuralDisabled = errors.New("KNOWLEDGE_NEURAL_DISABLED")
var errKnowledgeNeuralBudget = errors.New("KNOWLEDGE_NEURAL_DAILY_LIMIT")
var errKnowledgeNeuralProvider = errors.New("KNOWLEDGE_NEURAL_PROVIDER_FAILED")

type knowledgeEmbedFunc func(context.Context, string, string, []string) ([][]float64, error)

func normalizeKnowledgeVector(v []float64) bool {
	if len(v) < 2 || len(v) > 2048 {
		return false
	}
	norm := 0.0
	for _, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 1e6 {
			return false
		}
		norm += x * x
	}
	if norm <= 1e-20 || math.IsInf(norm, 0) {
		return false
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] /= norm
	}
	return true
}

func knowledgeChunkTexts(content string) []string {
	out := []string{}
	for len(content) > 0 {
		n := min(4096, len(content))
		for n < len(content) && !utf8.RuneStart(content[n]) {
			n--
		}
		if n == 0 {
			break
		}
		chunk := strings.TrimSpace(content[:n])
		if chunk != "" {
			out = append(out, chunk)
		}
		content = content[n:]
	}
	return out
}

// The stored model key includes the explicitly configured provider and
// model revision. Old unqualified vectors are not reused across providers.
func (c config) embeddingStorageKey(model string) string {
	identity, _ := json.Marshal([]string{
		"agentbot-embedding-v1", strings.TrimRight(strings.TrimSpace(c.gatewayURL), "/"),
		strings.TrimRight(c.serviceIssuer(), "/"), strings.TrimSpace(c.aiAudience),
		strings.TrimSpace(c.aiClientID), model, strings.TrimSpace(c.knowledgeEmbeddingRevision),
	})
	hash := sha256.Sum256(identity)
	return "agentbot-embedding-v1:" + hex.EncodeToString(hash[:])
}

func (a *application) knowledgeEmbeddingEndpoint() (string, *aitoken.Source) {
	if a == nil || a.cfg.knowledgeEmbeddingModel == "" || a.cfg.knowledgeEmbeddingRevision == "" || !aitoken.ValidEndpoint(a.cfg.gatewayURL) {
		return "", nil
	}
	source, ok := a.ai.(*clientCredentialsAIToken)
	if !ok || source == nil || source.embeddings == nil {
		return "", nil
	}
	return strings.TrimRight(strings.TrimSpace(a.cfg.gatewayURL), "/") + "/v1/embeddings", source.embeddings
}

func (a *application) callKnowledgeEmbeddings(ctx context.Context, model, kind string, inputs []string) ([][]float64, error) {
	// Never substitute human, inference, or catalog credentials.
	endpoint, source := a.knowledgeEmbeddingEndpoint()
	if endpoint == "" || model != a.cfg.knowledgeEmbeddingModel {
		return nil, errKnowledgeNeuralDisabled
	}
	token, err := source.Token(ctx)
	if err != nil {
		return nil, errKnowledgeNeuralProvider
	}
	return requestKnowledgeEmbeddings(ctx, newAIGatewayClient(30*time.Second), endpoint, token, model, kind, inputs)
}

func requestKnowledgeEmbeddings(ctx context.Context, client *http.Client, endpoint, token, model, kind string, inputs []string) ([][]float64, error) {
	if model == "" || token == "" || len(inputs) < 1 || len(inputs) > 20 || (kind != "document" && kind != "query") {
		return nil, errInvalid
	}
	for _, input := range inputs {
		if len(input) == 0 || len(input) > 4096 {
			return nil, errInvalid
		}
	}
	body, err := json.Marshal(map[string]any{"model": model, "input_type": kind, "input": inputs})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	applyAIWorkspaceHeader(ctx, req)
	resp, err := client.Do(req)
	if err != nil {
		return nil, errKnowledgeNeuralProvider
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errKnowledgeNeuralProvider
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(raw) > 2<<20 {
		return nil, errKnowledgeNeuralProvider
	}
	var result struct {
		Data struct {
			Model string
			Data  []struct {
				Index     int
				Embedding []float64
			}
		}
	}
	if json.Unmarshal(raw, &result) != nil || result.Data.Model != model || len(result.Data.Data) != len(inputs) {
		return nil, errKnowledgeNeuralProvider
	}
	out := make([][]float64, len(inputs))
	dimension := 0
	for _, item := range result.Data.Data {
		if item.Index < 0 || item.Index >= len(out) || out[item.Index] != nil || !normalizeKnowledgeVector(item.Embedding) {
			return nil, errKnowledgeNeuralProvider
		}
		if dimension == 0 {
			dimension = len(item.Embedding)
		}
		if len(item.Embedding) != dimension {
			return nil, errKnowledgeNeuralProvider
		}
		out[item.Index] = item.Embedding
	}
	return out, nil
}

// Count reservations, not only successes: failures cannot bypass cost limits.
func (a *application) reserveKnowledgeNeural(ctx context.Context, who actor, action, resource string) error {
	if who.role != "owner" || who.workspace == "" || who.subject == "" {
		return errInvalid
	}
	limit := 20
	if action == "knowledge.neural.index_reserved" {
		limit = 4
	} else if action != "knowledge.neural.query_reserved" {
		return errInvalid
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status string
	if err = tx.QueryRow(ctx, "SELECT status FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace).Scan(&status); err != nil {
		return err
	}
	if status != "active" {
		return errWorkspaceAccess
	}
	var count int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND action=$2 AND created_at>=date_trunc('day',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'`, who.workspace, action).Scan(&count)
	if err != nil {
		return err
	}
	if count >= limit {
		return errKnowledgeNeuralBudget
	}
	_, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,$3,$4)", who.workspace, who.subject, action, resource)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *application) indexKnowledgeNeural(ctx context.Context, who actor, id, model string, expected int, embed knowledgeEmbedFunc) (int, error) {
	if who.role != "owner" || id == "" || expected < 1 || model == "" {
		return 0, errInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var content string
	err := a.db.pool.QueryRow(ctx, `SELECT content FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2 AND revision=$3 AND NOT COALESCE(import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false) AND (retention_until IS NULL OR retention_until>now()) AND (bot_id IS NULL OR EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id=bot_knowledge_docs.bot_id AND status='active'))`, who.workspace, id, expected).Scan(&content)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errKnowledgeRevisionConflict
	}
	if err != nil {
		return 0, err
	}
	if len(content) > knowledgeMaxBytes {
		return 0, errInvalid
	}
	chunks := knowledgeChunkTexts(content)
	if len(chunks) == 0 || len(chunks) > 20 {
		return 0, errInvalid
	}
	var indexed int
	err = a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_knowledge_chunks WHERE workspace_id=$1 AND doc_id=$2 AND document_revision=$3 AND embedding_model=$4`, who.workspace, id, expected, a.cfg.embeddingStorageKey(model)).Scan(&indexed)
	if err != nil {
		return 0, err
	}
	if indexed == len(chunks) {
		return indexed, nil
	}
	if err = a.reserveKnowledgeNeural(ctx, who, "knowledge.neural.index_reserved", id); err != nil {
		return 0, err
	}
	vectors, err := embed(withAIWorkspace(ctx, who.workspace), model, "document", chunks)
	if err != nil {
		return 0, err
	}
	if len(vectors) != len(chunks) {
		return 0, errKnowledgeNeuralProvider
	}
	dimension := 0
	for _, v := range vectors {
		if !normalizeKnowledgeVector(v) || (dimension != 0 && len(v) != dimension) {
			return 0, errKnowledgeNeuralProvider
		}
		dimension = len(v)
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var revision int
	err = tx.QueryRow(ctx, `SELECT revision FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2 AND NOT COALESCE(import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false) AND (retention_until IS NULL OR retention_until>now()) FOR UPDATE`, who.workspace, id).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && revision != expected {
		return 0, errKnowledgeRevisionConflict
	}
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM bot_knowledge_chunks WHERE workspace_id=$1 AND doc_id=$2", who.workspace, id); err != nil {
		return 0, err
	}
	for i, chunk := range chunks {
		raw, e := json.Marshal(vectors[i])
		if e != nil {
			return 0, e
		}
		_, err = tx.Exec(ctx, `INSERT INTO bot_knowledge_chunks(workspace_id,doc_id,chunk_index,content,embedding_json,embedding_model,document_revision) VALUES($1,$2,$3,$4,$5,$6,$7)`, who.workspace, id, i, chunk, raw, a.cfg.embeddingStorageKey(model), expected)
		if err != nil {
			return 0, err
		}
	}
	return len(chunks), tx.Commit(ctx)
}

func (a *application) searchKnowledgeNeural(ctx context.Context, who actor, botID, query, collection, model string, limit int, embed knowledgeEmbedFunc) ([]map[string]any, error) {
	if who.role != "owner" || model == "" || strings.TrimSpace(query) == "" || len(query) > 4096 {
		return nil, errInvalid
	}
	if limit <= 0 || limit > 30 {
		limit = 8
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	// No provider call if no current, authorized vectors exist.
	predicate := ` FROM bot_knowledge_chunks c JOIN bot_knowledge_docs d ON d.workspace_id=c.workspace_id AND d.id=c.doc_id AND d.revision=c.document_revision
 WHERE d.workspace_id=$1 AND c.embedding_model=$2 AND octet_length(c.embedding_json::text)<=65536 AND octet_length(c.content)<=4096 AND ($3='' OR d.collection=$3)
 AND NOT COALESCE(d.import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false)
 AND (d.retention_until IS NULL OR d.retention_until>now())
 AND (d.bot_id IS NULL OR (d.bot_id=$4 AND EXISTS(SELECT 1 FROM bots b WHERE b.workspace_id=$1 AND b.id=$4 AND b.status='active')))`
	args := []any{who.workspace, a.cfg.embeddingStorageKey(model), strings.TrimSpace(collection), botID}
	var exists bool
	if err := a.db.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1"+predicate+")", args...).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return []map[string]any{}, nil
	}
	if err := a.reserveKnowledgeNeural(ctx, who, "knowledge.neural.query_reserved", "knowledge"); err != nil {
		return nil, err
	}
	vectors, err := embed(withAIWorkspace(ctx, who.workspace), model, "query", []string{query})
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 || !normalizeKnowledgeVector(vectors[0]) {
		return nil, errKnowledgeNeuralProvider
	}
	rows, err := a.db.pool.Query(ctx, "SELECT d.id,d.collection,d.title,c.content,c.embedding_json,c.chunk_index"+predicate+" ORDER BY d.id,c.chunk_index LIMIT 2000", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type hit struct {
		id    string
		score float64
		value map[string]any
	}
	best := map[string]hit{}
	for rows.Next() {
		var id, col, title, chunk string
		var raw []byte
		var idx int
		if err = rows.Scan(&id, &col, &title, &chunk, &raw, &idx); err != nil {
			return nil, err
		}
		var v []float64
		if json.Unmarshal(raw, &v) != nil || len(v) != len(vectors[0]) || !normalizeKnowledgeVector(v) {
			continue
		}
		score := 0.0
		for i, x := range v {
			score += x * vectors[0][i]
		}
		if score <= 0 {
			continue
		}
		if prev, ok := best[id]; !ok || score > prev.score {
			best[id] = hit{id, score, map[string]any{"id": id, "collection": col, "title": title, "snippet": truncateUTF8Prefix(chunk, 240), "score": score, "match_type": "neural", "chunk_index": idx}}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	candidates := []hit{}
	for _, h := range best {
		candidates = append(candidates, h)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].id < candidates[j].id
	})
	out := []map[string]any{}
	for _, h := range candidates[:min(limit, len(candidates))] {
		out = append(out, h.value)
	}
	return out, nil
}

func (a *application) knowledgeNeuralIndexHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	if endpoint, _ := a.knowledgeEmbeddingEndpoint(); endpoint == "" {
		writeError(w, 503, errKnowledgeNeuralDisabled.Error(), "Integração neural não habilitada.")
		return
	}
	var in struct {
		ExpectedRevision int  `json:"expected_revision"`
		Confirm          bool `json:"confirm"`
	}
	if readBody(w, r, &in) != nil || !in.Confirm {
		apiError(w, errInvalid)
		return
	}
	count, err := a.indexKnowledgeNeural(r.Context(), who, r.PathValue("id"), a.cfg.knowledgeEmbeddingModel, in.ExpectedRevision, a.callKnowledgeEmbeddings)
	if err != nil {
		knowledgeNeuralError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"chunks": count, "model": a.cfg.knowledgeEmbeddingModel})
}
func (a *application) knowledgeNeuralSearchHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	if endpoint, _ := a.knowledgeEmbeddingEndpoint(); endpoint == "" {
		writeError(w, 503, errKnowledgeNeuralDisabled.Error(), "Integração neural não habilitada.")
		return
	}
	var in struct {
		Query      string `json:"query"`
		BotID      string `json:"bot_id,omitempty"`
		Collection string `json:"collection,omitempty"`
		Limit      int    `json:"limit,omitempty"`
		Confirm    bool   `json:"confirm"`
	}
	if readBody(w, r, &in) != nil || !in.Confirm {
		apiError(w, errInvalid)
		return
	}
	hits, err := a.searchKnowledgeNeural(r.Context(), who, in.BotID, in.Query, in.Collection, a.cfg.knowledgeEmbeddingModel, in.Limit, a.callKnowledgeEmbeddings)
	if err != nil {
		knowledgeNeuralError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"hits": hits, "count": len(hits), "model": a.cfg.knowledgeEmbeddingModel})
}
func knowledgeNeuralError(w http.ResponseWriter, err error) {
	switch err {
	case errKnowledgeNeuralDisabled:
		writeError(w, 503, err.Error(), "Integração neural não habilitada.")
	case errKnowledgeNeuralBudget:
		writeError(w, 429, err.Error(), "Limite diário de operações neurais atingido.")
	case errKnowledgeNeuralProvider:
		writeError(w, 502, err.Error(), "O provedor de IA não retornou embeddings válidos.")
	case errKnowledgeRevisionConflict:
		writeError(w, 409, err.Error(), "Documento alterado ou indisponível.")
	default:
		apiError(w, err)
	}
}

func (a *application) knowledgeNeuralStatusHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	endpoint, _ := a.knowledgeEmbeddingEndpoint()
	enabled := endpoint != ""
	writeJSON(w, 200, map[string]any{"configured": enabled, "model": a.cfg.knowledgeEmbeddingModel, "index_daily_limit": 4, "query_daily_limit": 20})
}
