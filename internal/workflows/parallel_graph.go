package workflows

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// graphParallelOptIn is deliberately limited to steps that don't directly
// mutate shared workspaces. Side-effecting steps still run serially until the
// per-task worktree isolation and action idempotency rollout is complete.
func graphParallelOptIn(def Definition) bool {
	for _, n := range def.Nodes {
		if n.Config["graph_parallel"] == true {
			return true
		}
	}
	return false
}

func safeParallelStep(n Node) bool {
	if n.Config["graph_parallel"] != true {
		return false
	}
	switch n.Kind {
	case "model", "condition", "delay":
		return true
	}
	return false
}

func graphSnapshot[K comparable, V any](in map[K]V) map[K]V {
	out := make(map[K]V, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func executeParallelGraph(ctx context.Context, def Definition, input map[string]any, opts ExecuteOptions, runner NodeRunner) RunResult {
	order, err := ValidateDAG(def)
	if err != nil {
		return RunResult{Status: "failed", Error: err.Error()}
	}
	if input == nil {
		input = map[string]any{}
	}
	nodes := make(map[string]Node, len(def.Nodes))
	incoming := make(map[string][]Edge)
	hasOnError := make(map[string]bool)
	for _, n := range def.Nodes {
		nodes[n.ID] = n
	}
	for _, e := range def.Edges {
		if e.Condition == "loop_back" {
			continue
		}
		incoming[e.Target] = append(incoming[e.Target], e)
		if e.Condition == "on_error" {
			hasOnError[e.Source] = true
		}
	}
	states := make(map[string]NodeState, len(order))
	outputs := graphSnapshot(opts.InitialOutputs)
	structured := graphSnapshot(opts.InitialStructured)
	for _, ps := range opts.PriorStates {
		if ps.Status != "succeeded" {
			continue
		}
		states[ps.NodeID] = ps
		outputs[ps.NodeID] = ps.Output
		if ps.StructuredOutput != nil {
			structured[ps.NodeID] = ps.StructuredOutput
		}
	}
	pending := make(map[string]bool, len(order))
	for _, id := range order {
		if _, ok := states[id]; !ok {
			pending[id] = true
		}
	}
	lastOutput := ""
	fatalErr := ""
	checkpoint := func() map[string]any {
		ordered := make([]NodeState, 0, len(states))
		for _, id := range order {
			if st, ok := states[id]; ok {
				ordered = append(ordered, st)
			}
		}
		return map[string]any{"outputs": graphSnapshot(outputs), "structured": graphSnapshot(structured), "states": ordered}
	}
	finish := func(status, pendingID string) RunResult {
		final := checkpoint()
		ordered := final["states"].([]NodeState)
		if status == "succeeded" {
			// Last topological completed node owns the final response.
			for _, st := range ordered {
				if st.Status == "succeeded" {
					lastOutput = st.Output
				}
			}
		}
		suppressed, _, _ := EvaluateQuietRules(lastOutput, def.QuietRules)
		return RunResult{
			Status: status, NodeStates: ordered, OutputText: lastOutput, Error: fatalErr,
			PendingNodeID: pendingID, SuppressedByQuiet: suppressed && status == "succeeded", Checkpoint: final,
		}
	}
	type outcome struct {
		state  NodeState
		parsed any
	}
	execute := func(n Node, outputsSnapshot map[string]string) outcome {
		start := time.Now()
		st := NodeState{NodeID: n.ID, Kind: n.Kind, Label: n.Label, Attempts: 1}
		var out string
		var e error
		if n.Kind == "approval" {
			if opts.ApprovedNodeID == n.ID {
				out = "approved"
			} else {
				e = ErrApprovalPending
			}
		} else if n.Kind == "loop" {
			out, e = executeLoopNode(ctx, n, input, outputsSnapshot, runner)
		} else if runner != nil {
			out, e = runner(ctx, n, graphSnapshot(input), outputsSnapshot)
		} else {
			out = fmt.Sprintf("executed %s", n.Label)
		}
		st.DurationMs = time.Since(start).Milliseconds()
		if errors.Is(e, ErrApprovalPending) {
			st.Status = "awaiting_approval"
			st.Error = "Aguardando aprovação humana"
			return outcome{state: st}
		}
		if e != nil {
			st.Status = "failed"
			st.Error = e.Error()
			return outcome{state: st}
		}
		st.Status = "succeeded"
		st.Output = out
		parsed, valid, schemaErr := ValidateStructuredOutput(out, n.OutputSchema)
		st.StructuredOutput = parsed
		st.SchemaValid = valid
		if schemaErr != nil {
			st.Status = "failed"
			st.Error = schemaErr.Error()
			return outcome{state: st}
		}
		return outcome{state: st, parsed: parsed}
	}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			fatalErr = err.Error()
			return finish("failed", "")
		}
		ready := make([]string, 0, len(pending))
		for _, id := range order {
			if !pending[id] {
				continue
			}
			allDone := true
			for _, e := range incoming[id] {
				if _, ok := states[e.Source]; !ok {
					allDone = false
					break
				}
			}
			if allDone {
				ready = append(ready, id)
			}
		}
		if len(ready) == 0 {
			fatalErr = "grafo travado sem nós prontos"
			return finish("failed", "")
		}
		batch := []string{ready[0]}
		if safeParallelStep(nodes[ready[0]]) {
			for _, id := range ready[1:] {
				if len(batch) >= 4 {
					break
				}
				if safeParallelStep(nodes[id]) {
					batch = append(batch, id)
				}
			}
		}
		outcomes := make([]outcome, len(batch))
		var wg sync.WaitGroup
		// All peer steps see the same immutable completed-predecessor snapshot.
		outputsSnapshot := graphSnapshot(outputs)
		for i, id := range batch {
			node := nodes[id]
			shouldRun := len(incoming[id]) == 0
			for _, e := range incoming[id] {
				if edgeMatches(e, states[e.Source]) {
					shouldRun = true
					break
				}
			}
			if !shouldRun {
				outcomes[i] = outcome{state: NodeState{NodeID: id, Kind: node.Kind, Label: node.Label, Status: "skipped"}}
				continue
			}
			if len(batch) > 1 {
				wg.Add(1)
				go func(i int, n Node) {
					defer wg.Done()
					outcomes[i] = execute(n, graphSnapshot(outputsSnapshot))
				}(i, node)
			} else {
				outcomes[i] = execute(node, outputsSnapshot)
			}
		}
		wg.Wait()
		// Stable commits and callbacks: never mutate maps or checkpoint from workers.
		for i, id := range batch {
			o := outcomes[i]
			st := o.state
			states[id] = st
			delete(pending, id)
			if st.Status == "succeeded" {
				outputs[id] = st.Output
				if o.parsed != nil {
					structured[id] = o.parsed
				}
				lastOutput = st.Output
			} else if st.Status == "failed" && !hasOnError[id] && fatalErr == "" {
				fatalErr = fmt.Sprintf("nó %s (%s): %s", st.Label, id, st.Error)
			}
			if opts.OnStep != nil {
				opts.OnStep(st, graphSnapshot(outputs), graphSnapshot(structured))
			}
			if st.Status == "awaiting_approval" {
				return finish("awaiting_approval", id)
			}
		}
	}
	if fatalErr != "" {
		return finish("failed", "")
	}
	return finish("succeeded", "")
}
