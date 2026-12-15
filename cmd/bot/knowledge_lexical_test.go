package main

import (
	"strings"
	"testing"
)

func TestDraft100LexicalQueryBoundedAndSafe(t *testing.T) {
	q := knowledgeLexicalQuery("Como consultar Redis, latência e PostgreSQL? Redis -- \"hello\" | SQL")
	for _, term := range []string{"redis", "latência", "postgresql", "hello", "sql"} {
		if !strings.Contains(q, term) {
			t.Fatalf("missing %s in %q", term, q)
		}
	}
	if strings.ContainsAny(q, "\"|-") {
		t.Fatalf("raw operator leaked: %q", q)
	}
	if knowledgeLexicalQuery("de da do com para e") != "" {
		t.Fatal("stop words produced a query")
	}
}
func TestKnowledgeLexicalRanksAllDocumentsAndRelevantExcerpt(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	_, err := f.a.db.pool.Exec(ctx, `
 INSERT INTO bot_knowledge_docs(workspace_id,id,collection,title,content,updated_at)
 SELECT $1,'new_'||i,'runbooks','Unrelated document','unrelated generic text',now()
 FROM generate_series(1,305) AS i`, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.a.db.pool.Exec(ctx, `
 INSERT INTO bot_knowledge_docs(workspace_id,id,collection,title,content,tags,updated_at)
 VALUES($1,'old_match','runbooks','Guia de recuperação',repeat('Contexto anterior sem relação. ',100)||'Replicação: execute pg_rewind apenas após verificar o WAL.','["postgres"]',now()-interval '10 days'),
 ($1,'tag_match','ops','Another guide','Read the policy','["replicação"]',now()),
 ($1,'not_match','runbooks','replicações','Other text','[]',now())`, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	hits, err := f.a.searchKnowledgeDocs(ctx, f.ws, "Como investigar replicação?", "runbooks", 8)
	if err != nil || len(hits) != 1 || hits[0]["id"] != "old_match" {
		t.Fatalf("older relevant document not retrieved or incorrect lexical result: %#v %v", hits, err)
	}
	if snippet, _ := hits[0]["snippet"].(string); !strings.Contains(snippet, "pg_rewind") {
		t.Fatalf("relevant excerpt absent: %q", snippet)
	}
	hits, err = f.a.searchKnowledgeDocs(ctx, f.ws, "replicação", "ops", 8)
	if err != nil || len(hits) != 1 || hits[0]["id"] != "tag_match" {
		t.Fatalf("tag relevance lost: %#v %v", hits, err)
	}
	hits, err = f.a.searchKnowledgeDocs(ctx, f.ws, "", "runbooks", 3)
	if err != nil || len(hits) != 3 || hits[0]["id"] != "not_match" || hits[1]["id"] != "new_1" {
		t.Fatalf("browse behavior regressed: %#v %v", hits, err)
	}
	hits, err = f.a.searchKnowledgeDocs(ctx, f.ws, "de da do para e", "runbooks", 3)
	if err != nil || len(hits) != 0 {
		t.Fatalf("stopword-only returned unrelated sources: %#v %v", hits, err)
	}
}
