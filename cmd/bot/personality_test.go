package main

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestPersonalityValidation(t *testing.T) {
	for _, ids := range [][]string{nil, {}, {"serio", "empatico", "analitico"}} {
		if !validPersonality(ids) {
			t.Fatalf("valid profile rejected: %v", ids)
		}
	}
	for _, ids := range [][]string{{"unknown"}, {"serio", "serio"}, {"serio", "formal", "calmo", "analitico"}} {
		if validPersonality(ids) {
			t.Fatalf("invalid profile accepted: %v", ids)
		}
	}
	for _, v := range []string{"celebrating", "succeeded", "<script>", ""} {
		if validExpression(v) {
			t.Fatalf("unsafe/status expression accepted: %s", v)
		}
	}
	if len(personalityCatalog) != 24 {
		t.Fatalf("expected 24 definitions, got %d", len(personalityCatalog))
	}
}

func TestPersonalityPersistsInRevisionAcrossLegacyEdits(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, e := a.saveBot(ctx, who, Bot{Name: "Companion", Nickname: "companion", Personality: []string{"serio", "empatico"}})
	if e != nil {
		t.Fatal(e)
	}
	all, e := a.bots(ctx, who.workspace)
	if e != nil || len(all) != 1 || !reflect.DeepEqual(all[0].Personality, b.Personality) {
		t.Fatalf("profile lost: %+v %v", all, e)
	}
	b.Personality = nil
	b.Memory = "A memory change from an older client."
	b, e = a.saveBot(ctx, who, b)
	if e != nil || !reflect.DeepEqual(b.Personality, []string{"serio", "empatico"}) {
		t.Fatalf("legacy edit erased personality: %+v %v", b, e)
	}
	b.Personality = []string{}
	b, e = a.saveBot(ctx, who, b)
	if e != nil {
		t.Fatal(e)
	}
	all, e = a.bots(ctx, who.workspace)
	if e != nil || len(all[0].Personality) != 0 {
		t.Fatalf("explicit reset failed: %+v %v", all, e)
	}
	foreign := testActor(t, a)
	b.Personality = nil
	if _, e = a.saveBot(ctx, foreign, b); !errors.Is(e, errConflict) {
		t.Fatal("foreign profile edit accepted")
	}
}

func TestCompanionEventFencingAndScope(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	b, e := a.saveBot(ctx, who, Bot{Name: "Companion", Nickname: "companion"})
	if e != nil {
		t.Fatal(e)
	}
	ids, e := a.enqueue(ctx, who, b.ID, "hello", "", []Bot{b}, "cue-request", "", 0, false)
	if e != nil {
		t.Fatal(e)
	}
	job := task{ID: ids[0], Workspace: who.workspace, Channel: b.ID, BotID: b.ID, Revision: 1}
	_, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='running',revision=1,lease_until=now()+interval '45 seconds' WHERE id=$1", job.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.emitCompanion(ctx, job, "winking"); e != nil {
		t.Fatal(e)
	}
	var count int
	if e = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_events WHERE workspace_id=$1 AND channel_id=$2 AND event_type='companion' AND data->>'expression'='winking'", who.workspace, b.ID).Scan(&count); e != nil || count != 1 {
		t.Fatalf("cue missing: %d %v", count, e)
	}
	if e = a.emitCompanion(ctx, job, "celebrating"); !errors.Is(e, errInvalid) {
		t.Fatal("model can invent task success")
	}
	foreign := job
	foreign.Workspace = "foreign"
	if e = a.emitCompanion(ctx, foreign, "winking"); !errors.Is(e, errConflict) {
		t.Fatal("foreign event accepted")
	}
	_, e = a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled',revision=2 WHERE id=$1", job.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.emitCompanion(ctx, job, "winking"); !errors.Is(e, errConflict) {
		t.Fatal("cancelled task emitted cue")
	}
}
