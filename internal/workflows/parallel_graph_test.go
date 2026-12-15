package workflows

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestParallelGraphExecutesIndependentNodesConcurrently(t *testing.T) {
	def := Definition{ID: "fanout", Nodes: []Node{
		{ID: "start", Kind: "trigger"},
		{ID: "a", Kind: "model", Config: map[string]any{"graph_parallel": true}},
		{ID: "b", Kind: "model", Config: map[string]any{"graph_parallel": true}},
		{ID: "join", Kind: "condition"},
	}, Edges: []Edge{
		{Source: "start", Target: "a"}, {Source: "start", Target: "b"},
		{Source: "a", Target: "join"}, {Source: "b", Target: "join"},
	}}
	reached := make(chan string, 2)
	release := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan RunResult, 1)
	go func() {
		done <- Execute(ctx, def, nil, func(ctx context.Context, n Node, _ map[string]any, outputs map[string]string) (string, error) {
			if n.ID == "a" || n.ID == "b" {
				reached <- n.ID
				select {
				case <-release:
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			if n.ID == "join" && (outputs["a"] != "a" || outputs["b"] != "b") {
				return "", errors.New("fan-in missing peer outputs")
			}
			return n.ID, nil
		})
	}()
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("first node never started")
	}
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("second model didn't start before first finished; no parallelism")
	}
	close(release)
	select {
	case res := <-done:
		if res.Status != "succeeded" || res.OutputText != "join" || len(res.NodeStates) != 4 {
			t.Fatalf("invalid fan-in: %+v", res)
		}
	case <-ctx.Done():
		t.Fatal("graph didn't finish")
	}
}

func TestParallelGraphRetainsOnErrorAndCheckpoint(t *testing.T) {
	def := Definition{ID: "parallel-error", Nodes: []Node{
		{ID: "a", Kind: "model", Config: map[string]any{"graph_parallel": true}},
		{ID: "b", Kind: "model", Config: map[string]any{"graph_parallel": true}},
		{ID: "error", Kind: "notify"},
	}, Edges: []Edge{{Source: "b", Target: "error", Condition: "on_error"}}}
	res := Execute(context.Background(), def, nil, func(_ context.Context, n Node, _ map[string]any, _ map[string]string) (string, error) {
		if n.ID == "b" {
			return "", errors.New("expected failure")
		}
		return n.ID, nil
	})
	if res.Status != "succeeded" || len(res.NodeStates) != 3 || res.NodeStates[2].Status != "succeeded" {
		t.Fatalf("error handler must run without false fatality: %+v", res)
	}
}

func TestParallelCheckpointResumeAfterApproval(t *testing.T) {
	def := Definition{ID: "resume", Nodes: []Node{
		{ID: "a", Kind: "model", Config: map[string]any{"graph_parallel": true}},
		{ID: "b", Kind: "model", Config: map[string]any{"graph_parallel": true}},
		{ID: "gate", Kind: "approval"},
		{ID: "ship", Kind: "notify"},
	}, Edges: []Edge{{Source: "a", Target: "gate"}, {Source: "b", Target: "gate"}, {Source: "gate", Target: "ship"}}}
	counts := map[string]int{}
	var mu sync.Mutex
	run := func(_ context.Context, n Node, _ map[string]any, _ map[string]string) (string, error) {
		mu.Lock()
		counts[n.ID]++
		mu.Unlock()
		return n.ID, nil
	}
	first := Execute(context.Background(), def, nil, run)
	if first.Status != "awaiting_approval" || first.PendingNodeID != "gate" || counts["ship"] != 0 {
		t.Fatalf("invalid pending checkpoint: %+v", first)
	}
	second := ExecuteWithCheckpoint(context.Background(), def, nil, ExecuteOptions{PriorStates: first.NodeStates, ApprovedNodeID: "gate"}, run)
	if second.Status != "succeeded" || counts["a"] != 1 || counts["b"] != 1 || counts["ship"] != 1 {
		t.Fatalf("resume repeated successful steps or lost approval: %+v counts=%+v", second, counts)
	}
}

func TestParallelNeverDispatchesUnsafePeersTogether(t *testing.T) {
	def := Definition{ID: "serial-side-effect", Nodes: []Node{
		{ID: "a", Kind: "http", Config: map[string]any{"graph_parallel": true}},
		{ID: "b", Kind: "notify", Config: map[string]any{"graph_parallel": true}},
	}}
	active := false
	calls := 0
	res := Execute(context.Background(), def, nil, func(_ context.Context, n Node, _ map[string]any, _ map[string]string) (string, error) {
		if active {
			t.Errorf("unsafe side effect overlapped another effect: %s", n.ID)
		}
		active = true
		calls++
		active = false
		return n.ID, nil
	})
	if res.Status != "succeeded" || calls != 2 {
		t.Fatalf("side effects should execute serially: %+v", res)
	}
}
