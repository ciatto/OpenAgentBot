package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProtectedLearningLookup(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	key := "ciatto_learning_v1_" + strings.Repeat("1", 64)
	in := knowledgeVersionInput{Title: "Reviewed fixture", Content: "Synthetic private fixture", BotID: f.bot.ID, Collection: "ops", RetentionDays: 1, RequestKey: key}
	id, _, err := f.a.saveKnowledgeVersion(ctx, f.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.a.lookupLearningVersion(ctx, f.owner, key)
	h := sha256.Sum256([]byte(in.Content))
	title := sha256.Sum256([]byte(in.Title))
	if err != nil || v.Status != "active" || v.DocumentID != id || v.BotID != f.bot.ID || v.Revision != 1 || v.RetentionUntil == nil || v.ContentSHA256 != hex.EncodeToString(h[:]) || v.TitleSHA256 != hex.EncodeToString(title[:]) || v.Collection != "ops" {
		t.Fatal("readback mismatch", v, err)
	}
	other := testActor(t, f.a)
	if v, err = f.a.lookupLearningVersion(ctx, other, key); err != nil || v.Status != "absent" || v.DocumentID != "" {
		t.Fatal("workspace leak", v, err)
	}
	member := f.owner
	member.role = "member"
	if _, err = f.a.lookupLearningVersion(ctx, member, key); err == nil {
		t.Fatal("member read allowed")
	}
	if _, err = f.a.lookupLearningVersion(ctx, f.owner, "ordinary"); err == nil {
		t.Fatal("ordinary lookup accepted")
	}
	request := func(who actor, q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/knowledge/learning-versions/"+key+q, nil)
		req.SetPathValue("key", key)
		f.a.knowledgeLearningLookupHTTP(rec, req, who)
		return rec
	}
	rec := request(f.owner, "")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), in.Content) || strings.Contains(rec.Body.String(), in.Title) {
		t.Fatal("unsafe response", rec.Code, rec.Body.String())
	}
	if rec = request(f.owner, "?workspace=other"); rec.Code == 200 {
		t.Fatal("workspace override accepted")
	}
	if rec = request(member, ""); rec.Code == 200 {
		t.Fatal("member lookup accepted")
	}
	// The SQL readback distinguishes retention expiry from absence or revocation.
	expired := "ciatto_learning_v1_" + strings.Repeat("2", 64)
	if _, err = f.a.db.pool.Exec(ctx, "INSERT INTO bot_knowledge_docs(workspace_id,id,title,content,import_key,import_fingerprint,retention_until) VALUES($1,$2,'fixture','fixture',$3,$4,now()-interval '1 day')", f.ws, newID("kdoc"), expired, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if v, err = f.a.lookupLearningVersion(ctx, f.owner, expired); err != nil || v.Status != "expired" || v.DocumentID != "" || v.ContentSHA256 != "" {
		t.Fatal("expired content exposed", v, err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, id); err != nil {
		t.Fatal(err)
	}
	rec = request(f.owner, "")
	var result map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result["status"] != "revoked" || len(result) != 2 {
		t.Fatal("revocation readback", rec.Code, rec.Body.String())
	}
	// An inconsistent active reservation fails closed, not "absent".
	broken := "ciatto_learning_v1_" + strings.Repeat("3", 64)
	if _, err = f.a.db.pool.Exec(ctx, "INSERT INTO bot_knowledge_learning_keys(workspace_id,import_key,doc_id) VALUES($1,$2,'missing')", f.ws, broken); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.lookupLearningVersion(ctx, f.owner, broken); err == nil {
		t.Fatal("broken identity accepted")
	}
}
