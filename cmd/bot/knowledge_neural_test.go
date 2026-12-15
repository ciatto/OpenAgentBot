package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKnowledgeNeuralProviderContract(t *testing.T) {
	for _, c := range []struct {
		name, body string
		ok         bool
	}{
		{"success", `{"data":{"model":"approved/model","data":[{"index":1,"embedding":[0,3]},{"index":0,"embedding":[4,0]}]}}`, true},
		{"wrong model", `{"data":{"model":"different/model","data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[0,1]}]}}`, false},
		{"duplicate index", `{"data":{"model":"approved/model","data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[0,1]}]}}`, false},
		{"bad dimension", `{"data":{"model":"approved/model","data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[0,1,1]}]}}`, false},
		{"zero", `{"data":{"model":"approved/model","data":[{"index":0,"embedding":[0,0]},{"index":1,"embedding":[0,1]}]}}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-token" || r.URL.Path != "/v1/embeddings" {
					t.Error("wrong authority/route")
				}
				var in struct {
					Model     string
					InputType string `json:"input_type"`
					Input     []string
				}
				if json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "approved/model" || in.InputType != "document" || len(in.Input) != 2 {
					t.Error("wrong request")
				}
				w.Write([]byte(c.body))
			}))
			defer s.Close()
			out, err := requestKnowledgeEmbeddings(t.Context(), s.Client(), s.URL+"/v1/embeddings", "fixture-token", "approved/model", "document", []string{"one", "two"})
			if (err == nil) != c.ok {
				t.Fatalf("got %v %v", out, err)
			}
			if c.ok && (out[0][0] != 1 || out[1][1] != 1) {
				t.Fatalf("order/norm %v", out)
			}
		})
	}
	if normalizeKnowledgeVector([]float64{math.Inf(1), 1}) || normalizeKnowledgeVector([]float64{math.NaN(), 1}) {
		t.Fatal("nonfinite accepted")
	}
	chunks := knowledgeChunkTexts(strings.Repeat("á", 32768))
	if len(chunks) != 16 || strings.Join(chunks, "") != strings.Repeat("á", 32768) {
		t.Fatal("chunk boundary lost")
	}
}
func TestKnowledgeNeuralIndexScopeRevisionBudget(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	other, err := f.a.saveBot(ctx, f.owner, Bot{Name: "Other", Nickname: "neural_other"})
	if err != nil {
		t.Fatal(err)
	}
	foreign := testActor(t, f.a)
	calls := 0
	embed := func(_ context.Context, model, kind string, inputs []string) ([][]float64, error) {
		calls++
		if model != "approved/model" {
			t.Fatal("model changed")
		}
		out := [][]float64{}
		for _, input := range inputs {
			if strings.Contains(input, "finance") || kind == "query" {
				out = append(out, []float64{1, 0})
			} else {
				out = append(out, []float64{0, 1})
			}
		}
		return out, nil
	}
	create := func(who actor, title, content, bot string) string {
		id, _, e := f.a.saveKnowledgeVersion(ctx, who, knowledgeVersionInput{Title: title, Content: content, BotID: bot})
		if e != nil {
			t.Fatal(e)
		}
		return id
	}
	id := create(f.owner, "Private", "finance private sentinel", f.bot.ID)
	shared := create(f.owner, "Shared", "finance shared sentinel", "")
	outsider := create(foreign, "Foreign", "finance foreign sentinel", "")
	if _, e := f.a.indexKnowledgeNeural(ctx, f.owner, outsider, "approved/model", 1, embed); e != errKnowledgeRevisionConflict || calls != 0 {
		t.Fatalf("foreign index %v %d", e, calls)
	}
	for _, doc := range []string{id, shared} {
		if n, e := f.a.indexKnowledgeNeural(ctx, f.owner, doc, "approved/model", 1, embed); e != nil || n != 1 {
			t.Fatalf("index %d %v", n, e)
		}
	}
	if _, e := f.a.indexKnowledgeNeural(ctx, f.owner, id, "approved/model", 1, embed); e != nil || calls != 2 {
		t.Fatal("repeat index sent again")
	}
	hits, e := f.a.searchKnowledgeNeural(ctx, f.owner, other.ID, "budget", "", "approved/model", 8, embed)
	if e != nil || len(hits) != 1 || hits[0]["id"] != shared {
		t.Fatalf("other agent: %v %v", hits, e)
	}
	hits, e = f.a.searchKnowledgeNeural(ctx, f.owner, f.bot.ID, "budget", "", "approved/model", 8, embed)
	if e != nil || len(hits) != 2 {
		t.Fatalf("scope: %v %v", hits, e)
	}
	member := f.owner
	member.role = "member"
	before := calls
	if _, e = f.a.searchKnowledgeNeural(ctx, member, f.bot.ID, "budget", "", "approved/model", 8, embed); e == nil || calls != before {
		t.Fatal("member accessed provider")
	}
	if _, _, e = f.a.saveKnowledgeVersion(ctx, f.owner, knowledgeVersionInput{ID: id, ExpectedRevision: 1, Title: "Updated", Content: "new", BotID: f.bot.ID}); e != nil {
		t.Fatal(e)
	}
	hits, e = f.a.searchKnowledgeNeural(ctx, f.owner, f.bot.ID, "budget", "", "approved/model", 8, embed)
	if e != nil || len(hits) != 1 || hits[0]["id"] != shared {
		t.Fatalf("stale indexed: %v %v", hits, e)
	}
	if _, e = f.a.db.pool.Exec(ctx, "DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, shared); e != nil {
		t.Fatal(e)
	}
	before = calls
	hits, e = f.a.searchKnowledgeNeural(ctx, f.owner, "", "budget", "", "approved/model", 8, embed)
	if e != nil || len(hits) != 0 || calls != before {
		t.Fatalf("no corpus charged: %v %v", hits, e)
	}
	for i := 0; i < 2; i++ {
		if e = f.a.reserveKnowledgeNeural(ctx, f.owner, "knowledge.neural.index_reserved", "test"); e != nil {
			t.Fatal(e)
		}
	}
	if e = f.a.reserveKnowledgeNeural(ctx, f.owner, "knowledge.neural.index_reserved", "test"); e != errKnowledgeNeuralBudget {
		t.Fatalf("budget %v", e)
	}
	// Default-off must refuse before any external calls.
	rec := httptest.NewRecorder()
	f.a.knowledgeNeuralSearchHTTP(rec, httptest.NewRequest("POST", "/api/knowledge/neural-search", strings.NewReader(`{"query":"budget","confirm":true}`)), f.owner)
	if rec.Code != 503 {
		t.Fatalf("default enabled: %d", rec.Code)
	}
}
