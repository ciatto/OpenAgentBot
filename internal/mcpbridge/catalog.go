package mcpbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ContentItem represents an MCP text or image content item returned by a tool.
type ContentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"imageUrl,omitempty"`
}

// ToolResult is the structured result returned by an MCP tool handler.
type ToolResult struct {
	Content           []ContentItem `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

// TextResult constructs a standard MCP text tool result.
func TextResult(text string, structured any, isError bool) ToolResult {
	return ToolResult{
		Content:           []ContentItem{{Type: "text", Text: text}},
		StructuredContent: structured,
		IsError:           isError,
	}
}

// ToolHandler executes a tool call with JSON arguments.
type ToolHandler func(ctx context.Context, args json.RawMessage) (ToolResult, error)

// ToolSpec defines a single tool exposed through the LocalMcpBridge.
// Direct tools appear directly in tools/list; deferred tools are discovered
// through tool_search and tool_describe and invoked via tool_call.
type ToolSpec struct {
	Namespace   string
	Name        string
	Description string
	InputSchema json.RawMessage
	Guidance    string
	Direct      bool
	ReadOnly    bool
	Handler     ToolHandler
}

// QualifiedName returns "<namespace>.<name>" (or "<name>" if Namespace is empty).
func (t ToolSpec) QualifiedName() string {
	ns := strings.TrimSpace(t.Namespace)
	name := strings.TrimSpace(t.Name)
	if ns == "" {
		return name
	}
	return ns + "." + name
}

type catalog struct {
	all         []ToolSpec
	byQualified map[string]ToolSpec
	direct      []ToolSpec
	deferred    []ToolSpec
}

func newCatalog(specs []ToolSpec) *catalog {
	c := &catalog{
		byQualified: make(map[string]ToolSpec, len(specs)),
	}
	for _, s := range specs {
		s.Namespace = strings.TrimSpace(s.Namespace)
		s.Name = strings.TrimSpace(s.Name)
		if s.Name == "" {
			continue
		}
		if len(s.InputSchema) == 0 || !json.Valid(s.InputSchema) {
			s.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		q := s.QualifiedName()
		c.all = append(c.all, s)
		c.byQualified[q] = s
		if s.Direct {
			c.direct = append(c.direct, s)
		} else {
			c.deferred = append(c.deferred, s)
		}
	}
	return c
}

func (c *catalog) mcpToolList() []map[string]any {
	out := make([]map[string]any, 0, len(c.direct)+3)
	for _, t := range c.direct {
		entry := map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": json.RawMessage(t.InputSchema),
		}
		if t.ReadOnly {
			entry["annotations"] = map[string]any{"readOnlyHint": true}
		}
		out = append(out, entry)
	}
	out = append(out,
		map[string]any{
			"name":        "tool_search",
			"description": fmt.Sprintf("Search deferred tools across connected plugins and built-in capabilities (%d deferred tools available). Accepts queries (array) or query (string). Up to 3 strong matches include full schemas so you can call tool_call immediately without tool_describe.", len(c.deferred)),
			"inputSchema": json.RawMessage(`{"type":"object","properties":{"queries":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":8},"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":10}},"additionalProperties":false}`),
		},
		map[string]any{
			"name":        "tool_describe",
			"description": "Return full JSON input schemas and usage guidance for up to 10 qualified deferred tool names (e.g. 'ciatto.web_search'). Only needed when tool_search did not already return the schema.",
			"inputSchema": json.RawMessage(`{"type":"object","properties":{"names":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":10},"name":{"type":"string"}},"additionalProperties":false}`),
		},
		map[string]any{
			"name":        "tool_call",
			"description": "Execute a deferred tool by qualified name (namespace.tool) with JSON arguments. Cannot call tool_search, tool_describe, or tool_call.",
			"inputSchema": json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Qualified tool name, e.g. ciatto.web_search"},"tool":{"type":"string","description":"Alias for name"},"arguments":{"type":"object","description":"Tool arguments matching inputSchema"}},"additionalProperties":true}`),
		},
	)
	return out
}

func tokenizeIdent(s string) []string {
	s = strings.ToLower(s)
	replacer := strings.NewReplacer(".", " ", "_", " ", "-", " ", "/", " ", ":", " ")
	fields := strings.Fields(replacer.Replace(s))
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if len(f) < 2 {
			continue
		}
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			out = append(out, f)
		}
	}
	return out
}

var sharedGenericVerbs = map[string]bool{
	"get": true, "list": true, "read": true, "set": true, "run": true,
	"send": true, "create": true, "update": true, "delete": true, "search": true,
}

func (c *catalog) handleSearch(rawArgs json.RawMessage) ToolResult {
	var in struct {
		Queries []string `json:"queries"`
		Query   string   `json:"query"`
		Limit   int      `json:"limit"`
	}
	if len(rawArgs) > 0 && json.Unmarshal(rawArgs, &in) != nil {
		return TextResult("Invalid arguments for tool_search.", nil, true)
	}
	if strings.TrimSpace(in.Query) != "" {
		in.Queries = append(in.Queries, in.Query)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}
	if len(in.Queries) == 0 {
		// Return first N deferred tool names cleanly so the caller can browse.
		items := make([]map[string]any, 0, min(limit, len(c.deferred)))
		for i := 0; i < len(c.deferred) && i < limit; i++ {
			t := c.deferred[i]
			items = append(items, map[string]any{
				"name":        t.QualifiedName(),
				"description": t.Description,
			})
		}
		b, _ := json.MarshalIndent(map[string]any{
			"note":    "Deferred tools must be executed via tool_call. Call tool_search with specific keywords or tool_describe with exact names.",
			"total":   len(c.deferred),
			"results": items,
		}, "", "  ")
		return TextResult(string(b), map[string]any{"results": items, "total": len(c.deferred)}, false)
	}

	type scored struct {
		idx    int
		spec   ToolSpec
		score  int
		strong bool
	}
	queryTokens := make([]string, 0, 16)
	queryLower := make([]string, 0, len(in.Queries))
	for _, q := range in.Queries {
		ql := strings.ToLower(strings.TrimSpace(q))
		if ql == "" {
			continue
		}
		queryLower = append(queryLower, ql)
		queryTokens = append(queryTokens, tokenizeIdent(ql)...)
	}

	var ranked []scored
	for idx, spec := range c.deferred {
		qual := strings.ToLower(spec.QualifiedName())
		nameLower := strings.ToLower(spec.Name)
		nsLower := strings.ToLower(spec.Namespace)
		descLower := strings.ToLower(spec.Description)
		nameTokens := tokenizeIdent(spec.Name)

		score := 0
		strong := false
		for _, ql := range queryLower {
			if ql == qual || ql == nameLower {
				score += 1000
				strong = true
			} else if strings.Contains(nameLower, ql) && !sharedGenericVerbs[ql] && len(ql) >= 4 {
				score += 150
			}
		}
		matchedNameTokens := 0
		meaningfulNameTokens := 0
		for _, nt := range nameTokens {
			if !sharedGenericVerbs[nt] {
				meaningfulNameTokens++
			}
			for _, qt := range queryTokens {
				if nt == qt {
					matchedNameTokens++
					score += 40
					break
				}
			}
		}
		if meaningfulNameTokens > 0 && matchedNameTokens == len(nameTokens) {
			score += 200
			strong = true
		}
		for _, qt := range queryTokens {
			if strings.Contains(descLower, qt) {
				score += 8
			}
			if strings.Contains(nsLower, qt) {
				score += 2
			}
		}
		if score > 0 {
			ranked = append(ranked, scored{idx: idx, spec: spec, score: score, strong: strong})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].idx < ranked[j].idx
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}

	results := make([]map[string]any, 0, len(ranked))
	guidanceSet := make(map[string]struct{})
	var guidances []string
	strongWithSchema := 0
	for _, r := range ranked {
		entry := map[string]any{
			"name":        r.spec.QualifiedName(),
			"description": r.spec.Description,
		}
		if r.strong && strongWithSchema < 3 {
			strongWithSchema++
			var schemaObj any
			if json.Unmarshal(r.spec.InputSchema, &schemaObj) == nil {
				entry["inputSchema"] = schemaObj
			}
			if g := strings.TrimSpace(r.spec.Guidance); g != "" {
				if _, seen := guidanceSet[g]; !seen {
					guidanceSet[g] = struct{}{}
					guidances = append(guidances, g)
				}
			}
		}
		results = append(results, entry)
	}
	payload := map[string]any{
		"call_note": "These tools are deferred; invoke them using tool_call(name, arguments).",
		"results":   results,
	}
	if len(guidances) > 0 {
		payload["guidance"] = guidances
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	return TextResult(string(b), payload, false)
}

func (c *catalog) handleDescribe(rawArgs json.RawMessage) ToolResult {
	var in struct {
		Names []string `json:"names"`
		Name  string   `json:"name"`
	}
	if len(rawArgs) > 0 && json.Unmarshal(rawArgs, &in) != nil {
		return TextResult("Invalid arguments for tool_describe.", nil, true)
	}
	if strings.TrimSpace(in.Name) != "" {
		in.Names = append(in.Names, in.Name)
	}
	if len(in.Names) == 0 {
		return TextResult("Provide at least one tool name to describe.", nil, true)
	}
	if len(in.Names) > 10 {
		in.Names = in.Names[:10]
	}
	tools := make([]map[string]any, 0, len(in.Names))
	var missing []string
	guidanceSet := make(map[string]struct{})
	var guidances []string
	for _, rawName := range in.Names {
		name := strings.TrimSpace(rawName)
		spec, ok := c.resolve(name)
		if !ok {
			missing = append(missing, name)
			continue
		}
		var schemaObj any
		_ = json.Unmarshal(spec.InputSchema, &schemaObj)
		tools = append(tools, map[string]any{
			"name":        spec.QualifiedName(),
			"description": spec.Description,
			"inputSchema": schemaObj,
			"readOnly":    spec.ReadOnly,
		})
		if g := strings.TrimSpace(spec.Guidance); g != "" {
			if _, seen := guidanceSet[g]; !seen {
				guidanceSet[g] = struct{}{}
				guidances = append(guidances, g)
			}
		}
	}
	payload := map[string]any{
		"call_note": "Invoke these tools via tool_call(name, arguments).",
		"tools":     tools,
	}
	if len(guidances) > 0 {
		payload["guidance"] = guidances
	}
	if len(missing) > 0 {
		payload["not_found"] = missing
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	return TextResult(string(b), payload, len(tools) == 0)
}

func (c *catalog) resolve(name string) (ToolSpec, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ToolSpec{}, false
	}
	if spec, ok := c.byQualified[name]; ok {
		return spec, true
	}
	// Fallback: unique match on bare tool name if caller omitted namespace.
	var matched ToolSpec
	count := 0
	for _, s := range c.all {
		if s.Name == name {
			matched = s
			count++
		}
	}
	return matched, count == 1
}

func isDiscoveryToolName(name string) bool {
	base := strings.TrimSpace(name)
	if idx := strings.LastIndex(base, "."); idx >= 0 {
		base = base[idx+1:]
	}
	switch base {
	case "tool_search", "tool_describe", "tool_call":
		return true
	}
	return false
}

func (c *catalog) handleToolCall(ctx context.Context, rawArgs json.RawMessage) ToolResult {
	var in struct {
		Name      string          `json:"name"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(rawArgs) > 0 && json.Unmarshal(rawArgs, &in) != nil {
		return TextResult("Invalid arguments for tool_call.", nil, true)
	}
	target := strings.TrimSpace(in.Name)
	if target == "" {
		target = strings.TrimSpace(in.Tool)
	}
	if target == "" {
		return TextResult("tool_call requires 'name' (e.g. 'ciatto.web_search').", nil, true)
	}
	if isDiscoveryToolName(target) {
		return TextResult("Discovery tools cannot be invoked via tool_call.", nil, true)
	}
	spec, ok := c.resolve(target)
	if !ok || spec.Handler == nil {
		return TextResult(fmt.Sprintf("Tool %q not found or unavailable.", target), nil, true)
	}
	args := in.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	res, err := spec.Handler(ctx, args)
	if err != nil {
		return TextResult(err.Error(), nil, true)
	}
	return res
}
