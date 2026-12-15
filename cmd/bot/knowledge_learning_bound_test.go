package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestProtectedLearningLifetimeBound(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := t.Context()
	// Synthetic tombstones, inserted by the lab migration owner only.
	_, err := f.a.db.pool.Exec(ctx, `INSERT INTO public.bot_knowledge_learning_keys(workspace_id,import_key,doc_id,revoked_at)
 SELECT $1,'ciatto_learning_v1_'||lpad(to_hex(i),64,'0'),'revoked-'||i,clock_timestamp()
 FROM generate_series(1,4095) i`, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	type result struct {
		id, key string
		err     error
	}
	out := make(chan result, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprintf("ciatto_learning_v1_%064x", 4096+i)
			id, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, knowledgeVersionInput{Title: "Final slot", Content: "lab fixture", RequestKey: key})
			out <- result{id, key, e}
		}(i)
	}
	wg.Wait()
	close(out)
	var winner result
	successes := 0
	for r := range out {
		if r.err == nil {
			successes++
			winner = r
		} else if !errors.Is(r.err, errKnowledgeLearningCapacity) {
			t.Fatal("unexpected cap result", r.err)
		}
	}
	if successes != 1 {
		t.Fatal("bounded concurrent admission", successes)
	}
	in := knowledgeVersionInput{Title: "Final slot", Content: "lab fixture", RequestKey: winner.key}
	if id, _, e := f.a.saveKnowledgeVersion(ctx, f.owner, in); e != nil || id != winner.id {
		t.Fatal("retry at capacity", e)
	}
	if _, err = f.a.db.pool.Exec(ctx, "DELETE FROM bot_knowledge_docs WHERE workspace_id=$1 AND id=$2", f.ws, winner.id); err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, in); !errors.Is(err, errKnowledgeImportConflict) {
		t.Fatal("revocation lost", err)
	}
	in.RequestKey = "ciatto_learning_v1_" + strings.Repeat("f", 64)
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, in); !errors.Is(err, errKnowledgeLearningCapacity) {
		t.Fatal("deletion freed lifetime slot", err)
	}
	// Bounded scope does not affect another workspace or ordinary imports.
	other := testActor(t, f.a)
	if _, _, err = f.a.saveKnowledgeVersion(ctx, other, in); err != nil {
		t.Fatal("foreign capacity leak", err)
	}
	in.RequestKey = "ordinary_after_cap"
	if _, _, err = f.a.saveKnowledgeVersion(ctx, f.owner, in); err != nil {
		t.Fatal("ordinary import blocked", err)
	}
	var n, lo, hi int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*),min(lifetime_slot),max(lifetime_slot) FROM public.bot_knowledge_learning_keys WHERE workspace_id=$1", f.ws).Scan(&n, &lo, &hi); err != nil || n != 4096 || lo != 1 || hi != 4096 {
		t.Fatal("bad bound", n, lo, hi, err)
	}
}
