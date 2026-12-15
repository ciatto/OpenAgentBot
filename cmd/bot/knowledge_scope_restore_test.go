package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKnowledgeAgentScopeAcrossRetrievalAndRestore(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	other, err := f.a.saveBot(ctx, f.owner, Bot{Name: "Other agent", Nickname: "other_agent"})
	if err != nil {
		t.Fatal(err)
	}
	private := knowledgeVersionInput{Title: "Redis private", Content: "redis scoped sentinel", BotID: f.bot.ID, Tags: []string{"private"}}
	id, rev, err := f.a.saveKnowledgeVersion(ctx, f.owner, private)
	if err != nil || rev != 1 {
		t.Fatalf("create %s %d %v", id, rev, err)
	}
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, knowledgeVersionInput{Title: "Redis shared", Content: "redis shared sentinel"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		bot  string
		want int
	}{{"", 1}, {other.ID, 1}, {f.bot.ID, 2}} {
		hits, e := f.a.searchKnowledgeDocsForBot(ctx, f.ws, c.bot, "redis", "", 8)
		if e != nil || len(hits) != c.want {
			t.Fatalf("scope %s got %#v %v", c.bot, hits, e)
		}
	}
	if got := f.a.taskKnowledgeGroundingForBot(ctx, f.ws, other.ID, "redis"); strings.Contains(got, "scoped sentinel") {
		t.Fatal("private source leaked into other agent")
	}
	if got := f.a.taskKnowledgeGroundingForBot(ctx, f.ws, f.bot.ID, "redis"); !strings.Contains(got, "scoped sentinel") {
		t.Fatal("private source missing")
	}
	member := f.owner
	member.role = "member"
	req := httptest.NewRequest("GET", "/api/knowledge/docs", nil)
	rec := httptest.NewRecorder()
	f.a.knowledgeDocsListHTTP(rec, req, member)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "scoped sentinel") {
		t.Fatalf("member list leaked: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/api/knowledge/search", strings.NewReader(`{"query":"redis","bot_id":"`+f.bot.ID+`"}`))
	rec = httptest.NewRecorder()
	f.a.knowledgeSearchHTTP(rec, req, member)
	if rec.Code != 403 {
		t.Fatalf("member preview: %d", rec.Code)
	}
	foreign := testActor(t, f.a)
	if _, _, e := f.a.saveKnowledgeVersion(ctx, foreign, private); e == nil {
		t.Fatal("foreign bot assignment accepted")
	}
	update := private
	update.ID = id
	update.ExpectedRevision = 1
	update.Content = "redis replacement"
	update.BotID = ""
	if _, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, update); e != errKnowledgeRevisionConflict {
		t.Fatalf("scope changed: %v", e)
	}
	update.BotID = f.bot.ID
	if _, rev, err = f.a.saveKnowledgeVersion(ctx, f.owner, update); err != nil || rev != 2 {
		t.Fatalf("edit %d %v", rev, err)
	}
	if _, err = f.a.restoreKnowledgeRevision(ctx, member, id, knowledgeRestoreInput{ExpectedRevision: 2, SourceRevision: 1}); err == nil {
		t.Fatal("member restore accepted")
	}
	if _, err = f.a.restoreKnowledgeRevision(ctx, foreign, id, knowledgeRestoreInput{ExpectedRevision: 2, SourceRevision: 1}); err != errKnowledgeRevisionConflict {
		t.Fatalf("foreign restore: %v", err)
	}
	if rev, err = f.a.restoreKnowledgeRevision(ctx, f.owner, id, knowledgeRestoreInput{ExpectedRevision: 2, SourceRevision: 1}); err != nil || rev != 3 {
		t.Fatalf("restore %d %v", rev, err)
	}
	if _, err = f.a.restoreKnowledgeRevision(ctx, f.owner, id, knowledgeRestoreInput{ExpectedRevision: 2, SourceRevision: 1}); err != errKnowledgeRevisionConflict {
		t.Fatalf("stale restore: %v", err)
	}
	var body, bot string
	var r int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT content,bot_id,revision FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, id).Scan(&body, &bot, &r); err != nil || body != private.Content || bot != private.BotID || r != 3 {
		t.Fatalf("restored doc %s %s %d %v", body, bot, r, err)
	}
	req = httptest.NewRequest("GET", "/history", nil)
	req.SetPathValue("id", id)
	rec = httptest.NewRecorder()
	f.a.knowledgeVersionsHTTP(rec, req, f.owner)
	var history struct{ Versions []knowledgeHistoricalVersion }
	if e := json.Unmarshal(rec.Body.Bytes(), &history); e != nil || len(history.Versions) != 2 || history.Versions[0].Content != "redis replacement" {
		t.Fatalf("history lost: %s", rec.Body.String())
	}
}
func TestKnowledgeScopeGINPresentAndUsable(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	tx, err := f.a.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL enable_seqscan=off"); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, `EXPLAIN SELECT id FROM bot_knowledge_docs WHERE (setweight(to_tsvector('simple'::regconfig,title),'A') || setweight(to_tsvector('simple'::regconfig,tags::text),'B') || setweight(to_tsvector('simple'::regconfig,content),'C')) @@ websearch_to_tsquery('simple'::regconfig,'redis')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err = rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
	}
	if !strings.Contains(plan.String(), "bot_knowledge_docs_lexical_gin") {
		t.Fatalf("GIN index not usable: %s", plan.String())
	}
}
