package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var ErrApprovalPending = errors.New("workflow awaiting human approval")

type OutputSchema struct {
	Type       string            `json:"type,omitempty"`       // object | array | string | number | boolean
	Required   []string          `json:"required,omitempty"`   // required object fields
	Properties map[string]string `json:"properties,omitempty"` // field -> primitive type
}

type QuietRules struct {
	SuppressIfUnchangedHash bool   `json:"suppress_if_unchanged_hash,omitempty"`
	SuppressIfEmpty         bool   `json:"suppress_if_empty,omitempty"`
	SuppressIfMatchesRegex  string `json:"suppress_if_matches_regex,omitempty"`
	PreviousOutputHash      string `json:"previous_output_hash,omitempty"`
}

type Node struct {
	ID           string         `json:"id"`
	Kind         string         `json:"kind"` // trigger | agent | model | approval | loop | condition | http | browser | github | delay | notify
	Label        string         `json:"label"`
	X            float64        `json:"x"`
	Y            float64        `json:"y"`
	Config       map[string]any `json:"config,omitempty"`
	OutputSchema *OutputSchema  `json:"output_schema,omitempty"`
}

type Edge struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Condition  string `json:"condition,omitempty"`   // "" | always | contains | equals | not_empty | on_error | loop_back
	MatchValue string `json:"match_value,omitempty"` // expected substring or exact match
}

type Definition struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TriggerKind string     `json:"trigger_kind"`
	Nodes       []Node     `json:"nodes"`
	Edges       []Edge     `json:"edges"`
	QuietRules  QuietRules `json:"quiet_rules,omitempty"`
}

type NodeState struct {
	NodeID           string `json:"node_id"`
	Kind             string `json:"kind"`
	Label            string `json:"label"`
	Status           string `json:"status"` // succeeded | failed | skipped | awaiting_approval
	Output           string `json:"output,omitempty"`
	StructuredOutput any    `json:"structured_output,omitempty"`
	SchemaValid      bool   `json:"schema_valid,omitempty"`
	Error            string `json:"error,omitempty"`
	Attempts         int    `json:"attempts,omitempty"`
	DurationMs       int64  `json:"duration_ms"`
}

type RunResult struct {
	Status            string         `json:"status"` // succeeded | failed | awaiting_approval
	NodeStates        []NodeState    `json:"node_states"`
	OutputText        string         `json:"output_text"`
	Error             string         `json:"error,omitempty"`
	PendingNodeID     string         `json:"pending_node_id,omitempty"`
	SuppressedByQuiet bool           `json:"suppressed_by_quiet,omitempty"`
	Checkpoint        map[string]any `json:"checkpoint,omitempty"`
}

type ExecuteOptions struct {
	PriorStates       []NodeState
	InitialOutputs    map[string]string
	InitialStructured map[string]any
	ApprovedNodeID    string
	OnStep            func(state NodeState, outputs map[string]string, structured map[string]any)
}

type NodeRunner func(ctx context.Context, node Node, input map[string]any, nodeOutputs map[string]string) (string, error)

func validNodeKind(kind string) bool {
	switch kind {
	case "trigger", "agent", "model", "approval", "loop", "condition", "http", "browser", "github", "delay", "notify":
		return true
	}
	return false
}

// ValidateDAG verifies node uniqueness, valid kinds/endpoints, and topological acyclicity.
// Controlled back-edges (`condition == "loop_back"`) targeting a `loop` node are permitted.
func ValidateDAG(def Definition) ([]string, error) {
	if len(def.Nodes) == 0 {
		return nil, errors.New("workflow requer ao menos 1 nó")
	}
	if len(def.Nodes) > 64 || len(def.Edges) > 128 {
		return nil, errors.New("workflow excede limite máximo de nós ou conexões")
	}
	nodeMap := make(map[string]Node, len(def.Nodes))
	inDegree := make(map[string]int, len(def.Nodes))
	adj := make(map[string][]string, len(def.Nodes))
	for _, n := range def.Nodes {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			return nil, errors.New("nó com id vazio")
		}
		if _, dup := nodeMap[id]; dup {
			return nil, fmt.Errorf("id de nó duplicado: %s", id)
		}
		if !validNodeKind(n.Kind) {
			return nil, fmt.Errorf("tipo de nó inválido: %s", n.Kind)
		}
		nodeMap[id] = n
		inDegree[id] = 0
	}
	for _, e := range def.Edges {
		if _, ok := nodeMap[e.Source]; !ok {
			return nil, fmt.Errorf("aresta com origem inexistente: %s", e.Source)
		}
		dstNode, ok := nodeMap[e.Target]
		if !ok {
			return nil, fmt.Errorf("aresta com destino inexistente: %s", e.Target)
		}
		if e.Condition == "loop_back" && dstNode.Kind == "loop" {
			continue
		}
		if e.Source == e.Target {
			return nil, fmt.Errorf("auto-loop proibido no nó %s", e.Source)
		}
		adj[e.Source] = append(adj[e.Source], e.Target)
		inDegree[e.Target]++
	}

	queue := make([]string, 0, len(def.Nodes))
	for _, n := range def.Nodes {
		if inDegree[n.ID] == 0 {
			queue = append(queue, n.ID)
		}
	}
	order := make([]string, 0, len(def.Nodes))
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		order = append(order, cur)
		for _, nxt := range adj[cur] {
			inDegree[nxt]--
			if inDegree[nxt] == 0 {
				queue = append(queue, nxt)
			}
		}
	}
	if len(order) != len(def.Nodes) {
		return nil, errors.New("workflow contém ciclo no grafo DAG")
	}
	return order, nil
}

// ValidateStructuredOutput parses JSON output (stripping markdown fences) and verifies OutputSchema constraints.
func ValidateStructuredOutput(raw string, schema *OutputSchema) (any, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.Index(trimmed, "\n"); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		trimmed = strings.TrimSuffix(strings.TrimSpace(trimmed), "```")
		trimmed = strings.TrimSpace(trimmed)
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		if schema == nil || schema.Type == "" || schema.Type == "string" {
			return raw, true, nil
		}
		return nil, false, fmt.Errorf("saída não é JSON válido para schema (%s): %w", schema.Type, err)
	}
	if schema == nil || schema.Type == "" {
		return parsed, true, nil
	}
	if schema.Type == "object" {
		obj, ok := parsed.(map[string]any)
		if !ok {
			return parsed, false, errors.New("schema esperava object JSON")
		}
		for _, reqKey := range schema.Required {
			if _, ok := obj[reqKey]; !ok {
				return parsed, false, fmt.Errorf("campo obrigatório ausente na saída tipada: %s", reqKey)
			}
		}
		for k, expectedType := range schema.Properties {
			if val, exists := obj[k]; exists && expectedType != "" {
				if !matchesJSONType(val, expectedType) {
					return parsed, false, fmt.Errorf("campo %s esperava tipo %s", k, expectedType)
				}
			}
		}
	} else if !matchesJSONType(parsed, schema.Type) {
		return parsed, false, fmt.Errorf("schema esperava tipo %s", schema.Type)
	}
	return parsed, true, nil
}

func matchesJSONType(val any, expected string) bool {
	switch expected {
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "number":
		_, ok := val.(float64)
		return ok
	case "boolean":
		_, ok := val.(bool)
		return ok
	default:
		return true
	}
}

var nestedPlaceholderRe = regexp.MustCompile(`\{\{nodes\.([a-zA-Z0-9_-]+)\.([a-zA-Z0-9_.-]+)\}\}`)

// InterpolateTemplate substitutes {{input}}, {{input.field}}, {{loop.index}}, {{loop.item}},
// {{nodes.<id>}} and deep JSON paths like {{nodes.<id>.user.email}}.
func InterpolateTemplate(tmpl string, input map[string]any, nodeOutputs map[string]string) string {
	return InterpolateTemplateWithData(tmpl, input, nodeOutputs, nil)
}

func InterpolateTemplateWithData(tmpl string, input map[string]any, nodeOutputs map[string]string, structured map[string]any) string {
	out := tmpl
	if rawInput, err := json.Marshal(input); err == nil {
		out = strings.ReplaceAll(out, "{{input}}", string(rawInput))
	}
	for k, v := range input {
		out = strings.ReplaceAll(out, "{{input."+k+"}}", fmt.Sprint(v))
	}
	if li, ok := input["_loop_index"]; ok {
		out = strings.ReplaceAll(out, "{{loop.index}}", fmt.Sprint(li))
	}
	if item, ok := input["_loop_item"]; ok {
		out = strings.ReplaceAll(out, "{{loop.item}}", fmt.Sprint(item))
	}
	for id, val := range nodeOutputs {
		out = strings.ReplaceAll(out, "{{nodes."+id+"}}", val)
	}
	out = nestedPlaceholderRe.ReplaceAllStringFunc(out, func(match string) string {
		subs := nestedPlaceholderRe.FindStringSubmatch(match)
		if len(subs) != 3 {
			return match
		}
		nodeID, pathStr := subs[1], subs[2]
		var root any
		if structured != nil {
			root = structured[nodeID]
		}
		if root == nil && nodeOutputs != nil {
			_ = json.Unmarshal([]byte(nodeOutputs[nodeID]), &root)
		}
		if root == nil {
			return match
		}
		cur := root
		for _, part := range strings.Split(pathStr, ".") {
			switch typed := cur.(type) {
			case map[string]any:
				cur = typed[part]
			case []any:
				idx, err := strconv.Atoi(part)
				if err != nil || idx < 0 || idx >= len(typed) {
					return ""
				}
				cur = typed[idx]
			default:
				return ""
			}
		}
		if cur == nil {
			return ""
		}
		return fmt.Sprint(cur)
	})
	return out
}

func edgeMatches(edge Edge, srcState NodeState) bool {
	cond := strings.TrimSpace(edge.Condition)
	if cond == "loop_back" {
		return false
	}
	if srcState.Status == "skipped" {
		return false
	}
	if cond == "on_error" {
		return srcState.Status == "failed"
	}
	if srcState.Status != "succeeded" {
		return false
	}
	switch cond {
	case "", "always":
		return true
	case "not_empty":
		return strings.TrimSpace(srcState.Output) != ""
	case "contains":
		return strings.Contains(strings.ToLower(srcState.Output), strings.ToLower(edge.MatchValue))
	case "equals":
		return strings.EqualFold(strings.TrimSpace(srcState.Output), strings.TrimSpace(edge.MatchValue))
	default:
		return true
	}
}

func EvaluateQuietRules(outputText string, rules QuietRules) (suppress bool, hashHex string, reason string) {
	sum := sha256.Sum256([]byte(strings.TrimSpace(outputText)))
	hashHex = hex.EncodeToString(sum[:])
	if rules.SuppressIfEmpty && strings.TrimSpace(outputText) == "" {
		return true, hashHex, "empty_output"
	}
	if rules.SuppressIfUnchangedHash && rules.PreviousOutputHash != "" && rules.PreviousOutputHash == hashHex {
		return true, hashHex, "unchanged_hash"
	}
	if pat := strings.TrimSpace(rules.SuppressIfMatchesRegex); pat != "" {
		if re, err := regexp.Compile(pat); err == nil && re.MatchString(outputText) {
			return true, hashHex, "regex_matched"
		}
	}
	return false, hashHex, ""
}

func executeLoopNode(ctx context.Context, node Node, input map[string]any, outputs map[string]string, runner NodeRunner) (string, error) {
	mode := fmt.Sprint(node.Config["mode"])
	if mode == "" || mode == "<nil>" {
		mode = "count"
	}
	maxIter := 3
	if v, ok := node.Config["max_iterations"].(float64); ok && v > 0 {
		maxIter = int(v)
	} else if v, ok := node.Config["max_iterations"].(int); ok && v > 0 {
		maxIter = v
	}
	if maxIter > 100 {
		maxIter = 100
	}
	breakContains := strings.TrimSpace(fmt.Sprint(node.Config["break_condition"]))
	if breakContains == "<nil>" {
		breakContains = ""
	}

	var items []any
	if mode == "for_each" {
		if rawList, ok := node.Config["items"].([]any); ok {
			items = rawList
		} else if strList, ok := node.Config["items"].(string); ok {
			for _, part := range strings.Split(strList, ",") {
				if p := strings.TrimSpace(part); p != "" {
					items = append(items, p)
				}
			}
		}
		if len(items) == 0 {
			return "[]", nil
		}
		if len(items) > maxIter {
			items = items[:maxIter]
		}
	}

	limit := maxIter
	if mode == "for_each" {
		limit = len(items)
	}
	results := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		iterInput := make(map[string]any, len(input)+2)
		for k, v := range input {
			iterInput[k] = v
		}
		iterInput["_loop_index"] = i
		if i < len(items) {
			iterInput["_loop_item"] = items[i]
		}
		var out string
		var err error
		if runner != nil {
			out, err = runner(ctx, node, iterInput, outputs)
		} else {
			out = fmt.Sprintf("iter-%d", i)
		}
		if err != nil {
			return "", fmt.Errorf("loop iteration %d: %w", i, err)
		}
		results = append(results, out)
		if breakContains != "" && strings.Contains(out, breakContains) {
			break
		}
	}
	raw, _ := json.Marshal(results)
	return string(raw), nil
}

func Execute(ctx context.Context, def Definition, input map[string]any, runner NodeRunner) RunResult {
	return ExecuteWithCheckpoint(ctx, def, input, ExecuteOptions{}, runner)
}

func ExecuteWithCheckpoint(ctx context.Context, def Definition, input map[string]any, opts ExecuteOptions, runner NodeRunner) RunResult {
	if graphBackEdgeOptIn(def) {
		return executeStatefulBackEdges(ctx, def, input, opts, runner)
	}
	if graphParallelOptIn(def) {
		return executeParallelGraph(ctx, def, input, opts, runner)
	}
	return executeLinearWithCheckpoint(ctx, def, input, opts, runner)
}

func executeLinearWithCheckpoint(ctx context.Context, def Definition, input map[string]any, opts ExecuteOptions, runner NodeRunner) RunResult {
	order, err := ValidateDAG(def)
	if err != nil {
		return RunResult{Status: "failed", Error: err.Error()}
	}
	if input == nil {
		input = map[string]any{}
	}
	nodesByID := make(map[string]Node, len(def.Nodes))
	for _, n := range def.Nodes {
		nodesByID[n.ID] = n
	}
	incoming := make(map[string][]Edge, len(def.Nodes))
	hasOnErrorHandler := make(map[string]bool)
	for _, e := range def.Edges {
		if e.Condition == "loop_back" {
			continue
		}
		incoming[e.Target] = append(incoming[e.Target], e)
		if e.Condition == "on_error" {
			hasOnErrorHandler[e.Source] = true
		}
	}

	statesByID := make(map[string]NodeState, len(def.Nodes))
	outputs := make(map[string]string, len(def.Nodes))
	structured := make(map[string]any, len(def.Nodes))
	for k, v := range opts.InitialOutputs {
		outputs[k] = v
	}
	for k, v := range opts.InitialStructured {
		structured[k] = v
	}
	for _, ps := range opts.PriorStates {
		if ps.Status == "succeeded" {
			statesByID[ps.NodeID] = ps
			outputs[ps.NodeID] = ps.Output
			if ps.StructuredOutput != nil {
				structured[ps.NodeID] = ps.StructuredOutput
			}
		}
	}

	orderedStates := make([]NodeState, 0, len(def.Nodes))
	var lastOutput string
	var fatalErr string
	var pendingNodeID string

	for _, id := range order {
		if prior, ok := statesByID[id]; ok && prior.Status == "succeeded" {
			orderedStates = append(orderedStates, prior)
			lastOutput = prior.Output
			continue
		}
		if ctx.Err() != nil {
			fatalErr = ctx.Err().Error()
			break
		}
		node := nodesByID[id]
		inEdges := incoming[id]
		shouldRun := len(inEdges) == 0
		if !shouldRun {
			for _, e := range inEdges {
				if edgeMatches(e, statesByID[e.Source]) {
					shouldRun = true
					break
				}
			}
		}
		if !shouldRun {
			st := NodeState{NodeID: id, Kind: node.Kind, Label: node.Label, Status: "skipped"}
			statesByID[id] = st
			orderedStates = append(orderedStates, st)
			if opts.OnStep != nil {
				opts.OnStep(st, outputs, structured)
			}
			continue
		}

		start := time.Now()
		var out string
		var runErr error

		if node.Kind == "approval" {
			if opts.ApprovedNodeID == id {
				out = "approved"
			} else {
				runErr = ErrApprovalPending
			}
		} else if node.Kind == "loop" {
			out, runErr = executeLoopNode(ctx, node, input, outputs, runner)
		} else if runner != nil {
			out, runErr = runner(ctx, node, input, outputs)
		} else {
			out = fmt.Sprintf("executed %s", node.Label)
		}
		dur := time.Since(start).Milliseconds()

		st := NodeState{
			NodeID:     id,
			Kind:       node.Kind,
			Label:      node.Label,
			Attempts:   1,
			DurationMs: dur,
		}
		if errors.Is(runErr, ErrApprovalPending) {
			st.Status = "awaiting_approval"
			st.Error = "Aguardando aprovação humana"
			statesByID[id] = st
			orderedStates = append(orderedStates, st)
			pendingNodeID = id
			if opts.OnStep != nil {
				opts.OnStep(st, outputs, structured)
			}
			return RunResult{
				Status:        "awaiting_approval",
				NodeStates:    orderedStates,
				OutputText:    lastOutput,
				PendingNodeID: pendingNodeID,
				Checkpoint: map[string]any{
					"outputs":    outputs,
					"structured": structured,
					"states":     orderedStates,
				},
			}
		}
		if runErr != nil {
			st.Status = "failed"
			st.Error = runErr.Error()
			if !hasOnErrorHandler[id] && fatalErr == "" {
				fatalErr = fmt.Sprintf("nó %s (%s): %v", node.Label, id, runErr)
			}
		} else {
			st.Status = "succeeded"
			st.Output = out
			parsed, valid, schemaErr := ValidateStructuredOutput(out, node.OutputSchema)
			st.StructuredOutput = parsed
			st.SchemaValid = valid
			if schemaErr != nil {
				st.Status = "failed"
				st.Error = schemaErr.Error()
				if !hasOnErrorHandler[id] && fatalErr == "" {
					fatalErr = fmt.Sprintf("nó %s schema inválido: %v", node.Label, schemaErr)
				}
			} else {
				outputs[id] = out
				if parsed != nil {
					structured[id] = parsed
				}
				lastOutput = out
			}
		}
		statesByID[id] = st
		orderedStates = append(orderedStates, st)
		if opts.OnStep != nil {
			opts.OnStep(st, outputs, structured)
		}
	}

	status := "succeeded"
	if fatalErr != "" {
		status = "failed"
	}
	suppressed, _, _ := EvaluateQuietRules(lastOutput, def.QuietRules)
	return RunResult{
		Status:            status,
		NodeStates:        orderedStates,
		OutputText:        lastOutput,
		Error:             fatalErr,
		SuppressedByQuiet: suppressed && status == "succeeded",
		Checkpoint: map[string]any{
			"outputs":    outputs,
			"structured": structured,
			"states":     orderedStates,
		},
	}
}
