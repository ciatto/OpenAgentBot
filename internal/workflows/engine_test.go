package workflows

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestValidateDAGRejectsCyclesAndUnknownKinds(t *testing.T) {
	cycle := Definition{
		ID: "w1", Name: "Cyclic", TriggerKind: "manual",
		Nodes: []Node{
			{ID: "a", Kind: "trigger", Label: "Start"},
			{ID: "b", Kind: "agent", Label: "Agent"},
		},
		Edges: []Edge{
			{ID: "e1", Source: "a", Target: "b"},
			{ID: "e2", Source: "b", Target: "a"},
		},
	}
	if _, err := ValidateDAG(cycle); err == nil {
		t.Fatal("expected cycle detection error")
	}

	badKind := Definition{
		ID: "w2", Name: "BadKind",
		Nodes: []Node{{ID: "a", Kind: "invalid_kind", Label: "X"}},
	}
	if _, err := ValidateDAG(badKind); err == nil {
		t.Fatal("expected invalid kind error")
	}
}

func TestExecuteDAGBranchingInterpolationAndOnError(t *testing.T) {
	def := Definition{
		ID: "w_branch", Name: "Branch Flow", TriggerKind: "manual",
		Nodes: []Node{
			{ID: "start", Kind: "trigger", Label: "Trigger"},
			{ID: "worker", Kind: "agent", Label: "Worker", Config: map[string]any{"prompt": "Analyze {{input.topic}} after {{nodes.start}}"}},
			{ID: "ok_notify", Kind: "notify", Label: "Notify OK"},
			{ID: "err_notify", Kind: "notify", Label: "Notify ERR"},
		},
		Edges: []Edge{
			{ID: "e1", Source: "start", Target: "worker", Condition: "always"},
			{ID: "e2", Source: "worker", Target: "ok_notify", Condition: "contains", MatchValue: "READY"},
			{ID: "e3", Source: "worker", Target: "err_notify", Condition: "on_error"},
		},
	}

	// Happy path skips err_notify and runs ok_notify.
	res := Execute(context.Background(), def, map[string]any{"topic": "Go"}, func(_ context.Context, node Node, input map[string]any, outputs map[string]string) (string, error) {
		switch node.ID {
		case "start":
			return "seed", nil
		case "worker":
			p := InterpolateTemplate(node.Config["prompt"].(string), input, outputs)
			if !strings.Contains(p, "Analyze Go after seed") {
				t.Fatalf("template interpolation failed: %s", p)
			}
			return "status: READY", nil
		case "ok_notify":
			return "sent:" + outputs["worker"], nil
		default:
			return "", nil
		}
	})
	if res.Status != "succeeded" || res.OutputText != "sent:status: READY" {
		t.Fatalf("unexpected run result: %+v", res)
	}
	if res.NodeStates[3].NodeID != "err_notify" || res.NodeStates[3].Status != "skipped" {
		t.Fatalf("expected err_notify skipped, got %+v", res.NodeStates)
	}

	// Error path caught by on_error branch runs err_notify cleanly.
	errRes := Execute(context.Background(), def, map[string]any{"topic": "Go"}, func(_ context.Context, node Node, _ map[string]any, _ map[string]string) (string, error) {
		if node.ID == "worker" {
			return "", errors.New("boom")
		}
		if node.ID == "err_notify" {
			return "handled-failure", nil
		}
		return "ok", nil
	})
	if errRes.Status != "succeeded" || errRes.OutputText != "handled-failure" {
		t.Fatalf("expected on_error handler recovery, got %+v", errRes)
	}
}

func TestV3WorkflowLoopsStructuredOutputsApprovalAndCheckpointResume(t *testing.T) {
	def := Definition{
		ID: "w_v3", Name: "V3 Advanced Pipeline", TriggerKind: "github",
		Nodes: []Node{
			{ID: "tr", Kind: "trigger", Label: "GH PR"},
			{ID: "mdl", Kind: "model", Label: "Tool-Free Classifier", OutputSchema: &OutputSchema{Type: "object", Required: []string{"risk"}, Properties: map[string]string{"risk": "string"}}},
			{ID: "lp", Kind: "loop", Label: "Batch Checks", Config: map[string]any{"mode": "for_each", "items": []any{"auth", "sql"}, "max_iterations": 5}},
			{ID: "apv", Kind: "approval", Label: "Human Gate"},
			{ID: "gh", Kind: "github", Label: "Comment PR", Config: map[string]any{"message": "Risk={{nodes.mdl.risk}} Checks={{nodes.lp}}"}},
		},
		Edges: []Edge{
			{ID: "e1", Source: "tr", Target: "mdl", Condition: "always"},
			{ID: "e2", Source: "mdl", Target: "lp", Condition: "always"},
			{ID: "e3", Source: "lp", Target: "apv", Condition: "always"},
			{ID: "e4", Source: "apv", Target: "gh", Condition: "always"},
			{ID: "e_loop", Source: "gh", Target: "lp", Condition: "loop_back"},
		},
	}

	calls := map[string]int{}
	res1 := ExecuteWithCheckpoint(context.Background(), def, map[string]any{"pr": 42}, ExecuteOptions{}, func(_ context.Context, node Node, input map[string]any, _ map[string]string) (string, error) {
		calls[node.ID]++
		switch node.ID {
		case "tr":
			return "ok", nil
		case "mdl":
			return `{"risk":"medium"}`, nil
		case "lp":
			return "checked:" + strings.TrimSpace(strings.ReplaceAll(strings.TrimSpace(strings.Join([]string{node.ID, strings.TrimSpace(string(rune('a')))}, "")), "", "")) + ":" + func() string {
				if it, ok := input["_loop_item"]; ok {
					return it.(string)
				}
				return ""
			}(), nil
		default:
			return "ok", nil
		}
	})
	if res1.Status != "awaiting_approval" || res1.PendingNodeID != "apv" {
		t.Fatalf("expected pause at approval node, got %+v", res1)
	}

	// Resume approving apv: mdl and lp must NOT be re-executed.
	res2 := ExecuteWithCheckpoint(context.Background(), def, map[string]any{"pr": 42}, ExecuteOptions{
		PriorStates:    res1.NodeStates,
		ApprovedNodeID: "apv",
	}, func(_ context.Context, node Node, _ map[string]any, outputs map[string]string) (string, error) {
		calls[node.ID]++
		if node.ID == "gh" {
			return InterpolateTemplate(node.Config["message"].(string), map[string]any{}, outputs), nil
		}
		return "should-not-run", nil
	})
	if res2.Status != "succeeded" || !strings.Contains(res2.OutputText, "Risk=medium") {
		t.Fatalf("unexpected resumed output: %+v", res2)
	}
	if calls["mdl"] != 1 || calls["lp"] != 2 || calls["gh"] != 1 {
		t.Fatalf("checkpoint resume executed wrong counts: %+v", calls)
	}

	suppressed, h, _ := EvaluateQuietRules("NO_DIFF", QuietRules{SuppressIfUnchangedHash: true, PreviousOutputHash: func() string { _, h, _ := EvaluateQuietRules("NO_DIFF", QuietRules{}); return h }()})
	if !suppressed || h == "" {
		t.Fatalf("expected quiet rule suppression on identical hash")
	}
}
