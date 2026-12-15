package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestKnowledgeLocalNearTerm(t *testing.T) {
	for _, c := range []struct {
		query, word string
		want        bool
	}{
		{"postgress", "postgres", true}, {"postgre", "postgres", true}, {"postgrse", "postgres", true},
		{"latencia", "latência", true}, {"replicacão", "replicação", true}, {"redis", "redsi", true},
		{"redis", "radar", false}, {"cat", "car", false}, {"unmatchedzzz", "unmatchedxxx", false},
		{"cache", "caches", true}, {"redis", "red", false},
	} {
		if got := knowledgeNearTerm(knowledgeFoldTerm(c.query), knowledgeFoldTerm(c.word)); got != c.want {
			t.Errorf("%q %q got %v", c.query, c.word, got)
		}
	}
	content := strings.Repeat("á ", 60) + "PostgreSQL: preserve o WAL"
	pos, _ := knowledgeFuzzyScore(context.Background(), content, knowledgeFuzzyTerms("PostgreSQlL"), 1, make([]int, 1))
	if got := knowledgeFuzzyExcerpt(content, pos); !utf8.ValidString(got) || !strings.Contains(got, "PostgreSQL") || len(got) > 240 {
		t.Fatalf("bad excerpt: %q", got)
	}
}

func TestKnowledgeLocalHybridScopedFallback(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	other, err := f.a.saveBot(ctx, f.owner, Bot{Name: "Other", Nickname: "hybrid_other"})
	if err != nil {
		t.Fatal(err)
	}
	foreign := testActor(t, f.a)
	for _, v := range []struct {
		who actor
		in  knowledgeVersionInput
	}{
		{f.owner, knowledgeVersionInput{Title: "Operations", Content: strings.Repeat("Texto introdutório. ", 80) + "PostgreSQL: preserve o WAL e valide o backup.", Collection: "ops"}},
		{f.owner, knowledgeVersionInput{Title: "Latência", Content: "Medições locais", Collection: "metrics"}},
		{f.owner, knowledgeVersionInput{Title: "PostgreSQL private", Content: "private sentinel", BotID: f.bot.ID, Collection: "ops"}},
		{foreign, knowledgeVersionInput{Title: "PostgreSQL foreign", Content: "foreign sentinel", Collection: "ops"}},
	} {
		if _, _, e := f.a.saveKnowledgeVersion(ctx, v.who, v.in); e != nil {
			t.Fatal(e)
		}
	}
	_, err = f.a.db.pool.Exec(ctx, `INSERT INTO bot_knowledge_docs(workspace_id,id,collection,title,content,retention_until) VALUES($1,'expired','ops','PostgreSQL expired','expired sentinel',now()-interval '1 hour')`, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	hits, err := f.a.searchKnowledgeHybridForBot(ctx, f.ws, other.ID, "postgressql", "ops", 8)
	if err != nil || len(hits) != 1 || hits[0]["match_type"] != "fuzzy_local" || !strings.Contains(hits[0]["snippet"].(string), "preserve o WAL") {
		t.Fatalf("fuzzy scoped: %#v %v", hits, err)
	}
	hits, err = f.a.searchKnowledgeHybridForBot(ctx, f.ws, f.bot.ID, "postgressql", "ops", 8)
	if err != nil || len(hits) != 2 || hits[0]["title"] != "PostgreSQL private" {
		t.Fatalf("owner agent scope: %#v %v", hits, err)
	}
	hits, err = f.a.searchKnowledgeHybridForBot(ctx, f.ws, "", "latencia", "metrics", 8)
	if err != nil || len(hits) != 1 || hits[0]["match_type"] != "fuzzy_local" {
		t.Fatalf("accent fallback: %#v %v", hits, err)
	}
	hits, err = f.a.searchKnowledgeHybridForBot(ctx, f.ws, "", "postgresql", "ops", 8)
	if err != nil || len(hits) != 1 || hits[0]["match_type"] != "lexical" {
		t.Fatalf("lexical priority: %#v %v", hits, err)
	}
	hits, err = f.a.searchKnowledgeHybridForBot(ctx, f.ws, "", "nonexistentzzz", "", 8)
	if err != nil || len(hits) != 0 {
		t.Fatalf("unrelated results: %#v %v", hits, err)
	}
	hits, err = f.a.searchKnowledgeDocs(ctx, f.ws, "postgressql", "ops", 8)
	if err != nil || len(hits) != 0 {
		t.Fatalf("legacy lexical changed: %#v %v", hits, err)
	}
	result := f.a.taskKnowledgeGroundingForBot(ctx, f.ws, other.ID, "postgressql")
	if !strings.Contains(result, "preserve o WAL") || strings.Contains(result, "private sentinel") {
		t.Fatalf("runtime grounding: %s", result)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/knowledge/search", strings.NewReader(`{"query":"postgressql","collection":"ops","mode":"hybrid_local"}`))
	f.a.knowledgeSearchHTTP(rec, req, f.owner)
	var body struct{ Hits []map[string]any }
	if e := json.Unmarshal(rec.Body.Bytes(), &body); e != nil || rec.Code != 200 || len(body.Hits) != 1 {
		t.Fatalf("API hybrid: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/knowledge/search", strings.NewReader(`{"query":"postgresql","mode":"semantic"}`))
	f.a.knowledgeSearchHTTP(rec, req, f.owner)
	if rec.Code != 400 {
		t.Fatalf("unsupported semantic mode accepted: %d", rec.Code)
	}
}
