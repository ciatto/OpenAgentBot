package main

import (
	"context"
	"testing"
)

func TestHQAgentStateUsesAuthoritativeExecutionState(t *testing.T) {
	tests := []struct {
		name       string
		botStatus  string
		taskStatus string
		outcome    string
		want       string
	}{
		{name: "paused wins", botStatus: "paused", taskStatus: "running", want: "paused"},
		{name: "running", botStatus: "active", taskStatus: "running", want: "working"},
		{name: "queued", botStatus: "active", taskStatus: "queued", want: "thinking"},
		{name: "approval", botStatus: "active", taskStatus: "awaiting_approval", want: "thinking"},
		{name: "failure", botStatus: "active", taskStatus: "failed", want: "error"},
		{name: "blocked", botStatus: "active", outcome: "blocked", want: "error"},
		{name: "idle", botStatus: "active", want: "idle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hqAgentState(tt.botStatus, tt.taskStatus, tt.outcome); got != tt.want {
				t.Fatalf("state=%q, want %q", got, tt.want)
			}
		})
	}
}

func TestHQAttentionKind(t *testing.T) {
	if got := hqAttentionKind("failed", ""); got != "failed" {
		t.Fatalf("failed kind=%q", got)
	}
	if got := hqAttentionKind("succeeded", "blocked"); got != "blocked" {
		t.Fatalf("blocked kind=%q", got)
	}
	if got := hqAttentionKind("succeeded", "completed"); got != "" {
		t.Fatalf("completed task should not require attention: %q", got)
	}
}

func TestHQProjectionReflectsRealTaskAndApproval(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Operator", Nickname: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	taskID := newID("task")
	_, err = a.db.pool.Exec(ctx, `
INSERT INTO bot_tasks(id,workspace_id,channel_id,bot_id,input,status,session_id,root_id,request_key,fingerprint)
VALUES($1,$2,$3,$4,$5,'running',$6,$1,$7,$8)
`, taskID, who.workspace, bot.ID, bot.ID, "Validar a operação real do HQ", []byte("sealed"), newID("request"), newID("fingerprint"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.db.pool.Exec(ctx, `
INSERT INTO bot_approvals(workspace_id,id,task_id,bot_id,action,plugin_id,tool,fingerprint,request)
VALUES($1,$2,$3,$4,'plugin','ops','deploy','approval-test','{}'::jsonb)
`, who.workspace, newID("approval"), taskID, bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	approvals, err := a.approvals(ctx, who.workspace)
	if err != nil {
		t.Fatal(err)
	}
	projection, err := a.hqProjection(ctx, who.workspace, []Bot{bot}, approvals)
	if err != nil {
		t.Fatal(err)
	}
	if projection.Version != hqProjectionVersion || projection.Summary.Working != 1 || projection.Summary.Attention != 1 {
		t.Fatalf("unexpected HQ summary: %#v", projection)
	}
	if len(projection.Agents) != 1 || projection.Agents[0].State != "working" || projection.Agents[0].TaskID != taskID {
		t.Fatalf("unexpected HQ agent: %#v", projection.Agents)
	}
	if projection.Agents[0].Objective != "Validar a operação real do HQ" {
		t.Fatalf("objective missing from HQ projection: %#v", projection.Agents[0])
	}
	if len(projection.Attention) != 1 || projection.Attention[0].Kind != "approval" {
		t.Fatalf("approval missing from HQ attention: %#v", projection.Attention)
	}
}
