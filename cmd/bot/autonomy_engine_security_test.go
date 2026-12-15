package main

import (
	"context"
	"errors"
	"testing"
)

func TestMutatingActionErrorIsSafeToRetryOnlyBeforeDispatch(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"pre_dispatch_refusal", errors.New("connect: connection refused"), "not_executed"},
		{"missing_dns", errors.New("no such host"), "not_executed"},
		{"dial_timeout", errors.New("dial tcp: i/o timeout"), "unknown"},
		{"timeout", context.DeadlineExceeded, "unknown"},
		{"broken_connection", errors.New("connection reset by peer"), "unknown"},
		{"ambiguous_not_executed_phrase", errors.New("cannot prove not executed"), "failed"},
		{"ordinary_tool_error", errors.New("invalid arguments"), "failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyToolError(tc.err)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestV3OutcomeFailsClosedWhenDatabaseQueryFails(t *testing.T) {
	app := testDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := app.verifyTaskV3Outcome(ctx, task{Workspace: "nonexistent", ID: "nonexistent", Input: "publique agora"}, Bot{}, "Publicado e concluído.", nil)
	if result.Outcome != "unverified" {
		t.Fatalf("database error must never produce completed, got %q", result.Outcome)
	}
}

func TestV3OutcomeNeverCompletesWhenAnyActionWasDenied(t *testing.T) {
	app := testDB(t)
	ctx := context.Background()
	who := testActor(t, app)
	bot, err := app.saveBot(ctx, who, Bot{Name: "Test executor", Nickname: "testexecutor"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := app.enqueue(ctx, who, bot.ID, "publique e envie", "", []Bot{bot}, newID("idem"), "", 0, false)
	if err != nil || len(ids) == 0 {
		t.Fatalf("enqueue: %v (%v)", err, ids)
	}
	for _, receipt := range []struct{ name, status string }{
		{"successful", "succeeded"},
		{"denied", "denied"},
	} {
		_, err = app.db.pool.Exec(ctx, "INSERT INTO bot_action_receipts (workspace_id,id,task_id,bot_id,step,action,status,summary,request_hash) VALUES($1,$2,$3,$4,0,'plugin',$5,'test evidence',$6)",
			who.workspace, newID("receipt"), ids[0], bot.ID, receipt.status, receipt.name)
		if err != nil {
			t.Fatal(err)
		}
	}
	result := app.verifyTaskV3Outcome(ctx,
		task{Workspace: who.workspace, ID: ids[0], Input: "publique e envie"}, bot,
		"Tudo concluído.", nil)
	if result.Outcome != "partial" {
		t.Fatalf("denied action must keep task incomplete, got %q", result.Outcome)
	}
}

func TestEnterpriseMutatingActionRequiresExplicitApproval(t *testing.T) {
	app := testDB(t)
	ctx := context.Background()
	who := testActor(t, app)
	bot, err := app.saveBot(ctx, who, Bot{Name: "Enterprise executor", Nickname: "enterpriseexecutor", AutonomyMode: "enterprise"})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := app.enqueue(ctx, who, bot.ID, "execute external mutation", "", []Bot{bot}, newID("idem"), "", 0, false)
	if err != nil || len(ids) == 0 {
		t.Fatalf("enqueue: %v (%v)", err, ids)
	}
	act := action{Action: "computer", Tool: "click"}
	mode, err := app.actionPolicy(ctx, who.workspace, bot.ID, act)
	if err != nil || mode != "allow" {
		t.Fatalf("expected default allow, got %q (%v)", mode, err)
	}
	approval, err := app.ensureApproval(ctx, who, task{ID: ids[0], Workspace: who.workspace, Channel: bot.ID, BotID: bot.ID}, bot, act, true)
	if !errors.Is(err, errApprovalPending) || approval == "" {
		t.Fatalf("enterprise external mutation skipped approval: %q (%v)", approval, err)
	}
}
