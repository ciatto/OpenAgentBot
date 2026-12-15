package workflows

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestStatefulBackEdgeRetriesOnlyAffectedSubgraph(t *testing.T) {
	graph := Definition{
		ID: "retry", Name: "Verify and repair", Nodes: []Node{
			{ID: "tr", Kind: "trigger", Label: "Trigger"},
			{ID: "lp", Kind: "loop", Label: "Repair cycle", Config: map[string]any{"graph_mode": "stateful", "max_graph_iterations": 3, "max_iterations": 1}},
			{ID: "coder", Kind: "agent", Label: "Implement", Config: map[string]any{"repeat_safe": true}},
			{ID: "verify", Kind: "condition", Label: "Verify"},
		},
		Edges: []Edge{
			{Source: "tr", Target: "lp"},
			{Source: "lp", Target: "coder"},
			{Source: "coder", Target: "verify"},
			{Source: "verify", Target: "lp", Condition: "loop_back", MatchValue: "failed"},
		},
	}
	calls := map[string]int{}
	res := Execute(context.Background(), graph, nil, func(_ context.Context, n Node, _ map[string]any, _ map[string]string) (string, error) {
		calls[n.ID]++
		if n.ID == "verify" && calls["coder"] < 3 {
			return "", errors.New("tests failing")
		}
		return n.ID + "-ok", nil
	})
	if res.Status != "succeeded" || calls["tr"] != 1 || calls["lp"] != 3 || calls["coder"] != 3 || calls["verify"] != 3 {
		t.Fatalf("expected three real executions with one initial trigger: %+v calls=%+v", res, calls)
	}
	if res.NodeStates[0].Attempts != 1 || res.NodeStates[2].Attempts != 3 {
		t.Fatalf("attempt accounting broken: %+v", res.NodeStates)
	}
}

func TestStatefulBackEdgeExhaustionFailsClosed(t *testing.T) {
	graph := Definition{ID: "bounded", Nodes: []Node{
		{ID: "lp", Kind: "loop", Config: map[string]any{"graph_mode": "stateful", "max_graph_iterations": 2, "max_iterations": 1}},
		{ID: "coder", Kind: "agent", Config: map[string]any{"repeat_safe": true}},
	}, Edges: []Edge{{Source: "lp", Target: "coder"}, {Source: "coder", Target: "lp", Condition: "loop_back", MatchValue: "failed"}}}
	tries := 0
	res := Execute(context.Background(), graph, nil, func(_ context.Context, n Node, _ map[string]any, _ map[string]string) (string, error) {
		if n.ID == "coder" {
			tries++
			return "", errors.New("unfixed issue")
		}
		return "ok", nil
	})
	if res.Status != "failed" || tries != 2 || !strings.Contains(res.Error, "limite") {
		t.Fatalf("must report failed at budget, never claim completion: %+v tries=%d", res, tries)
	}
}

func TestBackEdgeRejectsUnsafeReplay(t *testing.T) {
	graph := Definition{ID: "unsafe", Nodes: []Node{
		{ID: "lp", Kind: "loop", Config: map[string]any{"graph_mode": "stateful"}},
		{ID: "post", Kind: "http"},
	}, Edges: []Edge{{Source: "lp", Target: "post"}, {Source: "post", Target: "lp", Condition: "loop_back"}}}
	calls := 0
	res := Execute(context.Background(), graph, nil, func(context.Context, Node, map[string]any, map[string]string) (string, error) {
		calls++
		return "ok", nil
	})
	if res.Status != "failed" || calls != 0 || !strings.Contains(res.Error, "repeat_safe") {
		t.Fatalf("unsafe replays must be refused before dispatch: %+v calls=%d", res, calls)
	}
}

func TestLegacyBackEdgeKeepsCheckpointBehavior(t *testing.T) {
	graph := Definition{ID: "legacy", Nodes: []Node{
		{ID: "lp", Kind: "loop", Config: map[string]any{"max_iterations": 1}},
		{ID: "notify", Kind: "notify"},
	}, Edges: []Edge{{Source: "lp", Target: "notify"}, {Source: "notify", Target: "lp", Condition: "loop_back"}}}
	calls := map[string]int{}
	res := Execute(context.Background(), graph, nil, func(_ context.Context, n Node, _ map[string]any, _ map[string]string) (string, error) {
		calls[n.ID]++
		return "ok", nil
	})
	if res.Status != "succeeded" || calls["lp"] != 1 || calls["notify"] != 1 {
		t.Fatalf("legacy semantics regressed: %+v calls=%+v", res, calls)
	}
}
