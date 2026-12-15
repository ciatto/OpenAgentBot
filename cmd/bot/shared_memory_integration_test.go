package main

import (
	"context"
	"strings"
	"testing"
)

func TestSharedMemoryScopeAndPersistence(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	owner, other := testActor(t, a), testActor(t, a)
	first, err := a.saveBot(ctx, owner, Bot{Name: "QA A", Nickname: "qa_a", Memory: "notaprivada alfa"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.saveBot(ctx, owner, Bot{Name: "QA B", Nickname: "qa_b", Memory: "notaprivada beta"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := a.saveBot(ctx, other, Bot{Name: "QA C", Nickname: "qa_c"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []MemoryItem{
		{BotID: "", Kind: "decision", Title: "Projeto Orion compartilhado", Content: "orion-coletivo"},
		{BotID: first.ID, Kind: "note", Title: "Projeto Orion individual A", Content: "orion-exclusivo-alfa"},
		{BotID: second.ID, Kind: "note", Title: "Projeto Orion individual B", Content: "orion-exclusivo-beta"},
		{BotID: "", Kind: "note", Title: "Projeto Orion antigo", Content: "orion-arquivado", Status: "archived"},
	} {
		if _, err = a.saveMemoryItem(ctx, owner, item, task{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = a.saveMemoryItem(ctx, other, MemoryItem{BotID: first.ID, Kind: "note", Title: "Foreign", Content: "Not allowed"}, task{}); err == nil {
		t.Fatal("cross-workspace bot accepted")
	}
	// New application and database pool must recover the persisted records.
	fresh := testDB(t)
	for _, tc := range []struct {
		ws, id     string
		want, deny []string
	}{
		{owner.workspace, first.ID, []string{"orion-coletivo", "orion-exclusivo-alfa"}, []string{"orion-exclusivo-beta", "orion-arquivado"}},
		{owner.workspace, second.ID, []string{"orion-coletivo", "orion-exclusivo-beta"}, []string{"orion-exclusivo-alfa", "orion-arquivado"}},
		{other.workspace, foreign.ID, nil, []string{"orion-coletivo", "orion-exclusivo-alfa", "orion-exclusivo-beta", "orion-arquivado"}},
	} {
		for _, get := range []func(context.Context, string, string) (string, error){
			fresh.workContext,
			func(c context.Context, ws, id string) (string, error) {
				return fresh.workContextRelevant(c, ws, id, "Projeto Orion")
			},
		} {
			got, e := get(ctx, tc.ws, tc.id)
			if e != nil {
				t.Fatal(e)
			}
			for _, s := range tc.want {
				if !strings.Contains(got, s) {
					t.Fatalf("expected record missing: %s", s)
				}
			}
			for _, s := range tc.deny {
				if strings.Contains(got, s) {
					t.Fatalf("unexpected record: %s", s)
				}
			}
		}
	}
}
