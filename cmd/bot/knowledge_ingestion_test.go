package main

import (
	"strings"
	"sync"
	"testing"
)

func TestKnowledgeImportIdempotencyAndIsolation(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	in := knowledgeVersionInput{Title: "Runbook", Content: "Exact operational content", RequestKey: "retry_one"}
	var wg sync.WaitGroup
	type outcome struct {
		id  string
		rev int
		err error
	}
	results := make(chan outcome, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, rev, e := f.a.saveKnowledgeVersion(ctx, f.owner, in)
			results <- outcome{id, rev, e}
		}()
	}
	wg.Wait()
	close(results)
	var first string
	for r := range results {
		if r.err != nil || r.rev != 1 || r.id == "" {
			t.Fatalf("concurrent import: %+v", r)
		}
		if first == "" {
			first = r.id
		}
		if r.id != first {
			t.Fatal("duplicate documents")
		}
	}
	var count int
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_knowledge_docs WHERE workspace_id=$1", f.ws).Scan(&count); err != nil || count != 1 {
		t.Fatalf("count=%d %v", count, err)
	}
	modified := in
	modified.Content = "different"
	if _, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, modified); err != errKnowledgeImportConflict {
		t.Fatalf("changed request accepted: %v", err)
	}
	other := testActor(t, f.a)
	id, _, err := f.a.saveKnowledgeVersion(ctx, other, in)
	if err != nil || id == first {
		t.Fatalf("tenant collision: %s %v", id, err)
	}
	auto := knowledgeVersionInput{Title: "Default key", Content: "same"}
	one, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, auto)
	if err != nil {
		t.Fatal(err)
	}
	two, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, auto)
	if err != nil || one != two {
		t.Fatal("default idempotency lost")
	}
	edit := in
	edit.ID = first
	edit.RequestKey = ""
	edit.ExpectedRevision = 1
	edit.Content = "Updated text"
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, edit); err != nil {
		t.Fatal(err)
	}
	id, rev, err := f.a.saveKnowledgeVersion(ctx, f.owner, in)
	if err != nil || id != first || rev != 2 {
		t.Fatalf("retry after edit should identify current doc: %s %d %v", id, rev, err)
	}
}
func TestKnowledgeStorageQuotaConcurrentAndIncludesHistory(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	// Seed 99 documents; exercise the boundary with real concurrent saves.
	_, err := f.a.db.pool.Exec(ctx, `
 INSERT INTO bot_knowledge_docs(workspace_id,id,collection,title,content)
 SELECT $1,'seed_'||i,'ops','Seed','small' FROM generate_series(1,99) AS i`, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, key := range []string{"left", "right"} {
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			_, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, knowledgeVersionInput{Title: "Last", Content: "text", RequestKey: k})
			results <- e
		}(key)
	}
	wg.Wait()
	close(results)
	accepted, blocked := 0, 0
	for e := range results {
		if e == nil {
			accepted++
		} else if e == errKnowledgeQuota {
			blocked++
		} else {
			t.Fatal(e)
		}
	}
	if accepted != 1 || blocked != 1 {
		t.Fatalf("quota race: %d/%d", accepted, blocked)
	}
	f2 := newTenancyFixture(t)
	in := knowledgeVersionInput{Title: "Retained", Content: strings.Repeat("a", knowledgeMaxBytes)}
	id, _, err := f2.a.saveKnowledgeVersion(ctx, f2.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	// Use an oversized legacy snapshot to ensure retained revisions are charged.
	_, err = f2.a.db.pool.Exec(ctx, `
 INSERT INTO bot_knowledge_doc_versions(workspace_id,doc_id,revision,collection,title,content,tags,saved_at,replaced_by)
 VALUES($1,$2,1,'ops','Prior',repeat('x',$3),'[]'::jsonb,now(),$4)`, f2.ws, id, knowledgeMaxWorkspaceBytes-knowledgeMaxBytes, f2.owner.subject)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f2.a.saveKnowledgeVersion(ctx, f2.owner, knowledgeVersionInput{Title: "Overflow", Content: "1"}); err != errKnowledgeQuota {
		t.Fatalf("history not charged: %v", err)
	}
	// An idempotent retry must succeed even at the quota.
	if got, _, e := f2.a.saveKnowledgeVersion(ctx, f2.owner, in); e != nil || got != id {
		t.Fatalf("retry at quota: %s %v", got, e)
	}
}
