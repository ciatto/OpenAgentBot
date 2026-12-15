package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestKnowledgeHistoryConcurrentRevisionAndTenant(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	in := knowledgeVersionInput{Title: "Recovery", Content: "Historical redis guidance", Collection: "ops"}
	id, rev, err := f.a.saveKnowledgeVersion(ctx, f.owner, in)
	if err != nil || rev != 1 {
		t.Fatalf("create: %q %d %v", id, rev, err)
	}
	in.ID = id
	in.ExpectedRevision = 1
	in.Content = "Current postgresql guidance"
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, in); results <- e }()
	}
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for e := range results {
		if e == nil {
			success++
		} else if e == errKnowledgeRevisionConflict {
			conflict++
		} else {
			t.Fatal(e)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("concurrency: %d/%d", success, conflict)
	}
	request := httptest.NewRequest("GET", "/api/knowledge/docs/"+id+"/versions", nil)
	request.SetPathValue("id", id)
	response := httptest.NewRecorder()
	f.a.knowledgeVersionsHTTP(response, request, f.owner)
	var history struct{ Versions []knowledgeHistoricalVersion }
	if err = json.Unmarshal(response.Body.Bytes(), &history); err != nil || response.Code != 200 || len(history.Versions) != 1 || history.Versions[0].Revision != 1 || history.Versions[0].Content != "Historical redis guidance" {
		t.Fatalf("history: %d %s", response.Code, response.Body.String())
	}
	hits, err := f.a.searchKnowledgeDocs(ctx, f.ws, "redis", "ops", 4)
	if err != nil || len(hits) != 0 {
		t.Fatalf("historical content retrieved: %v %v", hits, err)
	}
	member := f.owner
	member.role = "member"
	response = httptest.NewRecorder()
	f.a.knowledgeVersionsHTTP(response, request, member)
	if response.Code != 403 {
		t.Fatalf("member received history: %d", response.Code)
	}
	foreign := f.owner
	foreign.workspace = newID("ws")
	response = httptest.NewRecorder()
	f.a.knowledgeVersionsHTTP(response, request, foreign)
	if response.Code != 200 || strings.Contains(response.Body.String(), "Historical") {
		t.Fatal("tenant leak")
	}
	if _, _, err = f.a.saveKnowledgeVersion(ctx, foreign, in); err != errKnowledgeRevisionConflict {
		t.Fatalf("cross-tenant edit: %v", err)
	}
	// Explicit deletion preserves the previous hard-delete contract and
	// removes all retained document revisions by FK cascade.
	if _, err = f.a.db.pool.Exec(ctx, "DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, id); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_knowledge_doc_versions WHERE workspace_id=$1 AND doc_id=$2", f.ws, id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("history not purged: %d %v", count, err)
	}
}

func TestKnowledgeHistoryRetentionNotExtended(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	in := knowledgeVersionInput{Title: "Retention", Content: "Old", RetentionDays: 1}
	id, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	in.ID = id
	in.ExpectedRevision = 1
	in.Content = "New"
	in.RetentionDays = 0
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, in); err != nil {
		t.Fatal(err)
	}
	var preserved bool
	if err = f.a.db.pool.QueryRow(ctx, `SELECT d.retention_until=v.retention_until FROM bot_knowledge_docs d JOIN bot_knowledge_doc_versions v ON v.workspace_id=d.workspace_id AND v.doc_id=d.id WHERE d.workspace_id=$1 AND d.id=$2`, f.ws, id).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("retention changed: %v %v", preserved, err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_knowledge_docs SET retention_until=now()-interval '1 second' WHERE workspace_id=$1 AND id=$2", f.ws, id); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/history", nil)
	request.SetPathValue("id", id)
	response := httptest.NewRecorder()
	f.a.knowledgeVersionsHTTP(response, request, f.owner)
	if response.Code != 200 || strings.Contains(response.Body.String(), "Old") {
		t.Fatal("expired document history disclosed")
	}
	in.ExpectedRevision = 2
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, in); err != errKnowledgeRevisionConflict {
		t.Fatalf("expired doc revived: %v", err)
	}
}
