package workflows

import (
	"context"
	"fmt"
	"strings"
)

// graphBackEdgeOptIn requires an explicit per-loop opt-in. Existing v3
// workflows retain exactly their previous semantics until migrated.
func graphBackEdgeOptIn(def Definition) bool {
	for _, node := range def.Nodes {
		if node.Kind != "loop" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(fmt.Sprint(node.Config["graph_mode"])), "stateful") {
			for _, edge := range def.Edges {
				if edge.Condition == "loop_back" && edge.Target == node.ID {
					return true
				}
			}
		}
	}
	return false
}

func matchGraphBackEdge(edge Edge, state NodeState) bool {
	rule := strings.ToLower(strings.TrimSpace(edge.MatchValue))
	switch {
	case rule == "failed" || rule == "on_error":
		return state.Status == "failed"
	case rule == "succeeded", rule == "success", rule == "":
		return state.Status == "succeeded"
	case rule == "not_empty":
		return state.Status == "succeeded" && strings.TrimSpace(state.Output) != ""
	case strings.HasPrefix(rule, "contains:"):
		return state.Status == "succeeded" && strings.Contains(strings.ToLower(state.Output), strings.TrimSpace(strings.TrimPrefix(rule, "contains:")))
	case strings.HasPrefix(rule, "equals:"):
		return state.Status == "succeeded" && strings.EqualFold(strings.TrimSpace(state.Output), strings.TrimSpace(strings.TrimPrefix(rule, "equals:")))
	default:
		return false
	}
}

func graphMaxIterations(loop Node) int {
	n := 3
	switch v := loop.Config["max_graph_iterations"].(type) {
	case int:
		if v > 0 {
			n = v
		}
	case float64:
		if v > 0 {
			n = int(v)
		}
	}
	if n > 10 {
		n = 10
	}
	return n
}

// graphDescendants includes the loop target itself, following only forward
// edges. A backward iteration keeps completed upstream work intact.
func graphDescendants(def Definition, root string) map[string]bool {
	found := map[string]bool{root: true}
	for {
		changed := false
		for _, e := range def.Edges {
			if e.Condition == "loop_back" || !found[e.Source] || found[e.Target] {
				continue
			}
			found[e.Target] = true
			changed = true
		}
		if !changed {
			break
		}
	}
	return found
}

func graphError(res RunResult, reason string) RunResult {
	res.Status = "failed"
	res.Error = reason
	res.PendingNodeID = ""
	res.SuppressedByQuiet = false
	return res
}

// executeStatefulBackEdges implements explicitly opted-in bounded graph cycles.
// Unlike a textual claim of retry, the retry is a fresh NodeRunner invocation,
// with upstream checkpointed node states preserved and retry counters retained.
// Any side-effect-capable step in the repeated region must explicitly opt in to
// replay. The runner itself remains responsible for idempotent external actions.
func executeStatefulBackEdges(ctx context.Context, def Definition, input map[string]any, opts ExecuteOptions, runner NodeRunner) RunResult {
	if _, err := ValidateDAG(def); err != nil {
		return RunResult{Status: "failed", Error: err.Error()}
	}
	nodes := make(map[string]Node, len(def.Nodes))
	for _, n := range def.Nodes {
		nodes[n.ID] = n
	}

	backEdges := make([]Edge, 0)
	invalidations := make(map[string]map[string]bool)
	for _, e := range def.Edges {
		if e.Condition != "loop_back" {
			continue
		}
		target := nodes[e.Target]
		if !strings.EqualFold(strings.TrimSpace(fmt.Sprint(target.Config["graph_mode"])), "stateful") {
			// Legacy backedges remain inert; only stateful loops may re-enter.
			continue
		}
		descendants := graphDescendants(def, e.Target)
		if !descendants[e.Source] {
			return RunResult{Status: "failed", Error: fmt.Sprintf("loop_back %s não alcança seu nó de origem %s", e.Target, e.Source)}
		}
		for id := range descendants {
			step := nodes[id]
			switch step.Kind {
			case "agent", "http", "browser", "github", "notify":
				if step.Config["repeat_safe"] != true {
					return RunResult{Status: "failed", Error: fmt.Sprintf("reexecução de nó com possíveis efeitos externos requer repeat_safe=true: %s", id)}
				}
			}
		}
		backEdges = append(backEdges, e)
		invalidations[e.ID] = descendants
	}
	if len(backEdges) == 0 {
		return executeLinearWithCheckpoint(ctx, def, input, opts, runner)
	}

	// Historical NodeStates preserve attempt counters across approval resume.
	attempts := make(map[string]int)
	for _, st := range opts.PriorStates {
		if st.Attempts > attempts[st.NodeID] {
			attempts[st.NodeID] = st.Attempts
		}
	}
	working := opts
	totalPasses := 0
	for {
		if ctx.Err() != nil {
			return RunResult{Status: "failed", Error: ctx.Err().Error()}
		}
		totalPasses++
		// Hard ceiling independent of per-loop budgets, preventing a malformed
		// graph with multiple backedges from bypassing an iteration limit.
		if totalPasses > 64 {
			return RunResult{Status: "failed", Error: "orçamento global de ciclos do grafo excedido"}
		}
		previousOnStep := working.OnStep
		// Capture actual states while keeping one globally monotonic attempt
		// counter for every node executed in this invocation.
		working.OnStep = func(state NodeState, outputs map[string]string, structured map[string]any) {
			attempts[state.NodeID]++
			state.Attempts = attempts[state.NodeID]
			if previousOnStep != nil {
				previousOnStep(state, outputs, structured)
			}
		}
		result := executeLinearWithCheckpoint(ctx, def, input, working, runner)
		// Do not count already checkpointed nodes as fresh attempts.
		lastStates := make(map[string]NodeState, len(result.NodeStates))
		for _, st := range result.NodeStates {
			if st.Status != "skipped" {
				if st.Attempts == 1 && attempts[st.NodeID] > 0 {
					st.Attempts = attempts[st.NodeID]
				}
			}
			lastStates[st.NodeID] = st
		}
		for i, st := range result.NodeStates {
			if newer, ok := lastStates[st.NodeID]; ok {
				result.NodeStates[i] = newer
			}
		}
		if result.Checkpoint == nil {
			result.Checkpoint = map[string]any{}
		}
		result.Checkpoint["graph_attempts"] = attempts
		if result.Status == "awaiting_approval" {
			return result
		}
		if ctx.Err() != nil {
			return graphError(result, ctx.Err().Error())
		}

		var selected *Edge
		for i := range backEdges {
			e := &backEdges[i]
			if matchGraphBackEdge(*e, lastStates[e.Source]) {
				selected = e
				break
			}
		}
		if selected == nil {
			return result
		}
		// A backedge must never hide failure in an unrelated sibling.
		// Retry only if all unhandled failed nodes are the backedge source.
		if result.Status == "failed" {
			for _, st := range result.NodeStates {
				if st.Status == "failed" && st.NodeID != selected.Source {
					return result
				}
			}
		}
		target := nodes[selected.Target]
		if attempts[selected.Target] >= graphMaxIterations(target) {
			return graphError(result, fmt.Sprintf("limite de %d execuções atingido para loop %s", graphMaxIterations(target), selected.Target))
		}

		affected := invalidations[selected.ID]
		remaining := make([]NodeState, 0, len(result.NodeStates))
		nextOutput := make(map[string]string)
		nextStructured := make(map[string]any)
		// All output and structured values in the checkpoint are kept only for
		// upstream completed nodes; no stale output crosses a retry boundary.
		for _, st := range result.NodeStates {
			if affected[st.NodeID] {
				continue
			}
			if st.Status != "succeeded" {
				continue
			}
			remaining = append(remaining, st)
			nextOutput[st.NodeID] = st.Output
			if st.StructuredOutput != nil {
				nextStructured[st.NodeID] = st.StructuredOutput
			}
		}
		working = ExecuteOptions{
			PriorStates:       remaining,
			InitialOutputs:    nextOutput,
			InitialStructured: nextStructured,
			ApprovedNodeID:    opts.ApprovedNodeID,
			OnStep:            opts.OnStep,
		}
	}
}
