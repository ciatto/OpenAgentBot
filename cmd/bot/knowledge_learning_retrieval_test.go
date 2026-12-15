package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProtectedLearningExcludedFromGenericRetrieval(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	key := "ciatto_learning_v1_" + strings.Repeat("d", 64)
	id, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, knowledgeVersionInput{Title: "Fabric sentinel", Content: "fabricquarantine protected marker", RequestKey: key, Collection: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	ordinary, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, knowledgeVersionInput{Title: "Ordinary", Content: "ordinarypublic marker", Collection: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"fabricquarantine", "fabricquarantin", ""} {
		hits, e := f.a.searchKnowledgeHybridForBot(ctx, f.ws, f.bot.ID, q, "ops", 8)
		if e != nil {
			t.Fatal(e)
		}
		for _, h := range hits {
			if h["id"] == id {
				t.Fatal("protected generic hit", q)
			}
		}
		if q == "" && (len(hits) != 1 || hits[0]["id"] != ordinary) {
			t.Fatal("ordinary browse broken", hits)
		}
	}
	if got := f.a.taskKnowledgeGroundingForBot(ctx, f.ws, f.bot.ID, "fabricquarantine"); got != "" {
		t.Fatal("protected grounding")
	}
	calls := 0
	embed := func(context.Context, string, string, []string) ([][]float64, error) {
		calls++
		return [][]float64{{1, 0}}, nil
	}
	if _, e := f.a.indexKnowledgeNeural(ctx, f.owner, id, "fixture/model", 1, embed); e != errKnowledgeRevisionConflict || calls != 0 {
		t.Fatal("protected indexing", e, calls)
	}
	// Simulate an existing index from before this change; it must remain invisible.
	if _, e := f.a.db.pool.Exec(ctx, "INSERT INTO bot_knowledge_chunks(workspace_id,doc_id,chunk_index,content,embedding_json,embedding_model,document_revision) VALUES($1,$2,0,'protected marker','[1,0]'::jsonb,$3,1)", f.ws, id, f.a.cfg.embeddingStorageKey("fixture/model")); e != nil {
		t.Fatal(e)
	}
	hits, e := f.a.searchKnowledgeNeural(ctx, f.owner, f.bot.ID, "fabricquarantine", "ops", "fixture/model", 8, embed)
	if e != nil || len(hits) != 0 || calls != 0 {
		t.Fatal("protected cached vector", hits, e, calls)
	}
	if n, e := f.a.indexKnowledgeNeural(ctx, f.owner, ordinary, "fixture/model", 1, embed); e != nil || n != 1 || calls != 1 {
		t.Fatal("ordinary indexing", e, calls)
	}
	hits, e = f.a.searchKnowledgeNeural(ctx, f.owner, f.bot.ID, "ordinarypublic", "ops", "fixture/model", 8, embed)
	if e != nil || len(hits) != 1 || hits[0]["id"] != ordinary || calls != 2 {
		t.Fatal("ordinary neural search", hits, e, calls)
	}
	member := f.owner
	member.role = "member"
	for _, who := range []actor{f.owner, member} {
		rec := httptest.NewRecorder()
		f.a.knowledgeDocsListHTTP(rec, httptest.NewRequest("GET", "/api/knowledge/docs", nil), who)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), ordinary) || (strings.Contains(rec.Body.String(), id) != (who.role == "owner")) {
			t.Fatal("management visibility", who.role, rec.Code)
		}
	}
	v, e := f.a.lookupLearningVersion(ctx, f.owner, key)
	if e != nil || v.Status != "active" || v.DocumentID != id {
		t.Fatal("exact owner readback broken", v, e)
	}
	t.Log("protected lexical/fuzzy/browse/grounding and old vectors excluded; zero provider calls for protected-only corpus; ordinary retrieval and owner management preserved")
}
