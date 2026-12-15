package main

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Local retrieval only: indexed lexical search first, with bounded character
// edit-distance/accent-tolerant fallback. This is not a learned embedding.
const knowledgeHybridCandidateLimit = 100

func knowledgeFoldTerm(s string) []rune {
	s = norm.NFD.String(strings.ToLower(s))
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if !unicode.Is(unicode.Mn, r) {
			out = append(out, r)
		}
	}
	return out
}

// A single insertion, deletion, substitution or adjacent transposition.
// Short tokens are excluded to avoid broad accidental matches.
func knowledgeNearTerm(a, b []rune) bool {
	if len(a) < 5 || len(a) > 64 || len(b) < 4 || len(b) > 65 {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if i == len(a) {
		return true
	}
	if len(a) != len(b) {
		for j := i; j < len(a); j++ {
			if a[j] != b[j+1] {
				return false
			}
		}
		return true
	}
	if i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] {
		same := true
		for j := i + 2; j < len(a); j++ {
			if a[j] != b[j] {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	for j := i + 1; j < len(a); j++ {
		if a[j] != b[j] {
			return false
		}
	}
	return true
}

func knowledgeFuzzyTerms(query string) [][]rune {
	q := knowledgeLexicalQuery(query)
	out := [][]rune{}
	for _, s := range strings.Split(q, " OR ") {
		term := knowledgeFoldTerm(s)
		if len(term) >= 5 && len(term) <= 64 {
			out = append(out, term)
		}
	}
	return out
}

func knowledgeFuzzyScore(ctx context.Context, text string, terms [][]rune, weight int, best []int) (int, int) {
	first := -1
	// Record byte boundaries rather than lowercasing the source, so excerpts
	// preserve the exact original UTF-8 text.
	start := -1
	consume := func(end int) {
		if start < 0 {
			return
		}
		if end-start <= 260 {
			word := knowledgeFoldTerm(text[start:end])
			for i, q := range terms {
				if knowledgeNearTerm(q, word) {
					if weight > best[i] {
						best[i] = weight
					}
					if first < 0 {
						first = start
					}
				}
			}
		}
		start = -1
	}
	for pos, r := range text {
		if pos&1023 == 0 && ctx.Err() != nil {
			return -1, 0
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Mn, r) {
			if start < 0 {
				start = pos
			}
		} else {
			consume(pos)
		}
	}
	consume(len(text))
	score := 0
	for _, w := range best {
		score += w
	}
	return first, score
}

func knowledgeFuzzyExcerpt(content string, pos int) string {
	if pos < 0 {
		return truncateUTF8Prefix(content, 240)
	}
	start := max(0, pos-72)
	for start < pos && !utf8.RuneStart(content[start]) {
		start++
	}
	return truncateUTF8Prefix(content[start:], 240)
}

func (a *application) searchKnowledgeHybridForBot(ctx context.Context, ws, botID, query, collection string, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 30 {
		limit = 8
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	hits, err := a.searchKnowledgeDocsForBot(ctx, ws, botID, query, collection, limit)
	if err != nil {
		return nil, err
	}
	// Exact lexical matches always win. Avoid scanning corpus for ordinary
	// successful searches, and preserve empty-query browsing.
	if len(hits) > 0 || strings.TrimSpace(query) == "" {
		for _, h := range hits {
			h["match_type"] = "lexical"
		}
		return hits, nil
	}
	terms := knowledgeFuzzyTerms(query)
	if len(terms) == 0 {
		return hits, nil
	}
	rows, err := a.db.pool.Query(ctx, `
 SELECT id,collection,left(title,160),content,
 CASE WHEN octet_length(tags::text)<=8192 THEN tags ELSE '[]'::jsonb END
 FROM bot_knowledge_docs
 WHERE workspace_id=$1 AND ($2='' OR collection=$2)
 AND (bot_id IS NULL OR (bot_id=$3 AND EXISTS(SELECT 1 FROM bots b WHERE b.workspace_id=$1 AND b.id=$3 AND b.status='active')))
 AND NOT COALESCE(import_key ~ '^ciatto_learning_v1_[0-9a-f]{64}$',false)
 AND (retention_until IS NULL OR retention_until>now())
 AND octet_length(content)<=65536
 ORDER BY updated_at DESC,id LIMIT $4`, ws, strings.TrimSpace(collection), botID, knowledgeHybridCandidateLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type candidate struct {
		score int
		id    string
		hit   map[string]any
	}
	candidates := []candidate{}
	for rows.Next() {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		var id, col, title, content string
		var tagsRaw []byte
		if err = rows.Scan(&id, &col, &title, &content, &tagsRaw); err != nil {
			return nil, err
		}
		var tags []string
		_ = json.Unmarshal(tagsRaw, &tags)
		best := make([]int, len(terms))
		knowledgeFuzzyScore(ctx, title, terms, 3, best)
		knowledgeFuzzyScore(ctx, strings.Join(tags, " "), terms, 2, best)
		pos, score := knowledgeFuzzyScore(ctx, content, terms, 1, best)
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if score == 0 {
			continue
		}
		candidates = append(candidates, candidate{score, id, map[string]any{"id": id, "collection": col, "title": title, "snippet": knowledgeFuzzyExcerpt(content, pos), "tags": tags, "score": float64(score) / float64(3*len(terms)), "match_type": "fuzzy_local"}})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].id < candidates[j].id
	})
	for i := 0; i < min(len(candidates), limit); i++ {
		hits = append(hits, candidates[i].hit)
	}
	return hits, nil
}
