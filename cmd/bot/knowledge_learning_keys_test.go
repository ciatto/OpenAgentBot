package main

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestProtectedLearningKeyLifecycle(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	key := "ciatto_learning_v1_" + strings.Repeat("a", 64)
	in := knowledgeVersionInput{Title: "Reviewed procedure fixture", Content: "Synthetic approved-version fixture", Collection: "ops", RequestKey: key}
	id, rev, err := f.a.saveKnowledgeVersion(ctx, f.owner, in)
	if err != nil || rev != 1 {
		t.Fatal("initial import", err)
	}
	if again, rev, e := f.a.saveKnowledgeVersion(ctx, f.owner, in); e != nil || again != id || rev != 1 {
		t.Fatal("idempotent retry", e)
	}
	changed := in
	changed.Content = "different"
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, changed); !errors.Is(err, errKnowledgeImportConflict) {
		t.Fatal("changed import accepted", err)
	}
	edit := changed
	edit.ID = id
	edit.RequestKey = ""
	edit.ExpectedRevision = 1
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, edit); !errors.Is(err, errKnowledgeRevisionConflict) {
		t.Fatal("immutable version edited", err)
	}
	var histories int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_knowledge_doc_versions WHERE workspace_id=$1 AND doc_id=$2", f.ws, id).Scan(&histories); err != nil || histories != 0 {
		t.Fatal("failed edit persisted history", err)
	}
	// Unrelated score changes remain permitted.
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_knowledge_docs SET eval_score=0.5 WHERE workspace_id=$1 AND id=$2", f.ws, id); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_knowledge_docs SET import_key='ordinary' WHERE workspace_id=$1 AND id=$2", f.ws, id); err == nil {
		t.Fatal("protected identity changed")
	}
	// A rolled-back delete must not revoke the key.
	tx, err := f.a.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, id); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if again, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, in); e != nil || again != id {
		t.Fatal("rollback revoked key", e)
	}
	// A committed delete keeps the key reserved permanently within this workspace.
	if _, err = f.a.db.pool.Exec(ctx, "DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, id); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	out := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, in); out <- e }()
	}
	wg.Wait()
	close(out)
	for e := range out {
		if !errors.Is(e, errKnowledgeImportConflict) {
			t.Fatal("revoked key resurrected", e)
		}
	}
	var revoked bool
	if err = f.a.db.pool.QueryRow(ctx, "SELECT revoked_at IS NOT NULL FROM bot_knowledge_learning_keys WHERE workspace_id=$1 AND import_key=$2", f.ws, key).Scan(&revoked); err != nil || !revoked {
		t.Fatal("missing tombstone", err)
	}
	var count int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_knowledge_docs WHERE workspace_id=$1 AND import_key=$2", f.ws, key).Scan(&count); err != nil || count != 0 {
		t.Fatal("deleted content returned", err)
	}
	next := in
	next.RequestKey = "ciatto_learning_v1_" + strings.Repeat("b", 64)
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, next); err != nil {
		t.Fatal("new version blocked", err)
	}
	other := testActor(t, f.a)
	if _, _, err = f.a.saveKnowledgeVersion(ctx, other, in); err != nil {
		t.Fatal("foreign tombstone crossed workspace", err)
	}
	// Non-protected imports preserve existing delete-and-reimport behavior.
	ordinary := in
	ordinary.RequestKey = "ordinary_request"
	ordinaryID, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, ordinary)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, ordinaryID); err != nil {
		t.Fatal(err)
	}
	if newID, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, ordinary); e != nil || newID == ordinaryID {
		t.Fatal("ordinary behavior changed", e)
	}
}

func TestProtectedLearningKeyCascadeAndDirectInsert(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	key := "ciatto_learning_v1_" + strings.Repeat("c", 64)
	in := knowledgeVersionInput{Title: "Scoped procedure", Content: "Synthetic fixture", BotID: f.bot.ID, RequestKey: key}
	id, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	// Existing bot FK cascades document deletion; guard must revoke that key too.
	if _, err = f.a.db.pool.Exec(ctx, "DELETE FROM bots WHERE workspace_id=$1 AND id=$2", f.ws, f.bot.ID); err != nil {
		t.Fatal(err)
	}
	var revoked bool
	if err = f.a.db.pool.QueryRow(ctx, "SELECT revoked_at IS NOT NULL FROM bot_knowledge_learning_keys WHERE workspace_id=$1 AND import_key=$2 AND doc_id=$3", f.ws, key, id).Scan(&revoked); err != nil || !revoked {
		t.Fatal("cascade missed revocation", err)
	}
	in.BotID = ""
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, in); !errors.Is(err, errKnowledgeImportConflict) {
		t.Fatal("cascade allowed reimport", err)
	}
	// Even direct DML through a runtime role cannot re-reserve an old key.
	_, err = f.a.db.pool.Exec(ctx, "INSERT INTO bot_knowledge_docs(workspace_id,id,title,content,import_key,import_fingerprint) VALUES($1,$2,'fixture','fixture',$3,$4)", f.ws, newID("kdoc"), key, strings.Repeat("a", 64))
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "CL001" {
		t.Fatal("direct insert escaped guard", err)
	}
}
