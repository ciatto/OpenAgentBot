package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type pluginToolView struct {
	PluginID    string          `json:"plugin_id"`
	PluginName  string          `json:"plugin_name"`
	Tool        string          `json:"tool"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	ReadOnly    bool            `json:"read_only"`
}

const maxPluginCallResultBytes = 1 << 20

type pluginCallEvidence struct {
	Observation    *readObservation `json:"-"`
	RawResultBytes int              `json:"-"`
	Truncated      bool             `json:"truncated,omitempty"`
	OriginalBytes  int              `json:"original_bytes,omitempty"`
	Text           string           `json:"text,omitempty"`
	Structured     json.RawMessage  `json:"structured,omitempty"`
	IsError        bool             `json:"is_error"`
}

func (a *application) grantedToolViews(ctx context.Context, ws, bot string) ([]pluginToolView, error) {
	plugins, e := a.plugins(ctx, ws)
	if e != nil {
		return nil, e
	}
	out := []pluginToolView{}
	for _, p := range plugins {
		if !p.Enabled {
			continue
		}
		for _, granted := range p.Grants[bot] {
			for _, tool := range p.Tools {
				if tool.Name != granted || !safeMCPIdentifier(tool.Name, 128) {
					continue
				}
				out = append(out, pluginToolView{
					PluginID: p.ID, PluginName: p.Name, Tool: tool.Name,
					Description: strings.TrimSpace(tool.Description), InputSchema: tool.Schema,
					ReadOnly: tool.Annotations.ReadOnlyHint,
				})
			}
		}
	}
	return append(builtinToolViews(), out...), nil
}

// ensureBuiltinToolViews keeps native tools in the catalog after relevance
// selection trims a large plugin set.
func ensureBuiltinToolViews(tools []pluginToolView) []pluginToolView {
	have := map[string]bool{}
	for _, tool := range tools {
		if tool.PluginID == builtinPluginID {
			have[tool.Tool] = true
		}
	}
	for _, native := range builtinToolViews() {
		if !have[native.Tool] {
			tools = append(tools, native)
		}
	}
	return tools
}

func selectRelevantToolViews(tools []pluginToolView, objective string, limit int) []pluginToolView {
	if limit <= 0 || len(tools) <= limit {
		return tools
	}
	q := strings.ToLower(objective)
	terms := semanticTerms(objective)
	add := func(term string) {
		for _, current := range terms {
			if current == term {
				return
			}
		}
		terms = append(terms, term)
	}
	if strings.Contains(q, "verific") || strings.Contains(q, "estado") || strings.Contains(q, "status") || strings.Contains(q, "saúde") || strings.Contains(q, "saude") {
		for _, term := range []string{"status", "health", "get", "list", "logs"} {
			add(term)
		}
	}
	if strings.Contains(q, "erro") || strings.Contains(q, "falha") || strings.Contains(q, "incidente") {
		for _, term := range []string{"error", "logs", "health", "status", "failed"} {
			add(term)
		}
	}
	if strings.Contains(q, "public") || strings.Contains(q, "criar") || strings.Contains(q, "alterar") || strings.Contains(q, "corrigir") {
		for _, term := range []string{"create", "update", "publish", "write"} {
			add(term)
		}
	}
	type scored struct {
		index, score int
		tool         pluginToolView
	}
	items := make([]scored, 0, len(tools))
	for i, tool := range tools {
		name := strings.ToLower(tool.Tool)
		pluginID := strings.ToLower(tool.PluginID)
		score := 0
		for _, term := range terms {
			if strings.Contains(name, term) {
				score += 12
			}
			if strings.Contains(pluginID, term) {
				score += 2
			}
		}
		if tool.ReadOnly && (strings.Contains(q, "verific") || strings.Contains(q, "estado") || strings.Contains(q, "status")) {
			score++
		}
		if isGlobalSendbotUserObjective(objective) && (name == "sendbot.api_request" || name == "sendbot_api_request") {
			score += 100
		}
		items = append(items, scored{index: i, score: score, tool: tool})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score == items[j].score {
			return items[i].index < items[j].index
		}
		return items[i].score > items[j].score
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]pluginToolView, 0, len(items))
	for _, item := range items {
		out = append(out, item.tool)
	}
	return out
}

func toolSchemaNeedsDetail(schema json.RawMessage) bool {
	safe := plannerSafeSchema(schema)
	if len(safe) == 0 {
		return false
	}
	var doc map[string]any
	if json.Unmarshal(safe, &doc) != nil {
		return false
	}
	props, _ := doc["properties"].(map[string]any)
	required, _ := doc["required"].([]any)
	return len(props) > 0 || len(required) > 0
}

func compactModelSafeToolMap(tool pluginToolView) map[string]any {
	out := map[string]any{
		"plugin_id": tool.PluginID,
		"tool":      tool.Tool,
		"read_only": tool.ReadOnly,
	}
	if toolSchemaNeedsDetail(tool.InputSchema) {
		out["input_schema"] = plannerSafeSchema(tool.InputSchema)
	}
	return out
}

func pluginToolCatalogPrompt(tools []pluginToolView) string {
	if len(tools) == 0 {
		return "Nenhuma ferramenta externa foi concedida a este bot."
	}
	var b strings.Builder
	b.WriteString("Ferramentas externas selecionadas para esta tarefa. Use exatamente plugin_id/tool. input_schema aparece apenas quando há argumentos estruturados relevantes; ausência significa que nenhum schema detalhado é necessário. Não invente ferramentas nem argumentos.\n")
	b.WriteString(toolMetadataTrustPolicy())
	b.WriteByte('\n')
	for _, tool := range tools {
		encoded, _ := json.Marshal(compactModelSafeToolMap(tool))
		fmt.Fprintf(&b, "\nTOOL_CONCEDIDA %s\n", encoded)
	}
	for _, tool := range tools {
		if tool.PluginID == builtinPluginID {
			b.WriteString(builtinToolGuidance())
			break
		}
	}
	b.WriteString("\nEstratégia: para pedidos que dependem de sistemas externos, consulte primeiro ferramentas de leitura/descoberta quando faltar ID, estado ou contexto. Use os resultados reais como entrada das próximas chamadas. Se uma tool retornar erro, leia a mensagem, ajuste argumentos ou escolha outra tool concedida; não repita cegamente a mesma chamada. Para mutações, confirme o estado atual antes e valide o resultado depois com uma leitura quando houver ferramenta adequada. Só responda sem usar plugin quando nenhuma ferramenta concedida for necessária ou aplicável.")
	hasSendbotUniversal := false
	for _, tool := range tools {
		name := strings.ToLower(strings.TrimSpace(tool.Tool))
		if name == "sendbot.api_request" || name == "sendbot_api_request" {
			hasSendbotUniversal = true
			break
		}
	}
	if hasSendbotUniversal {
		b.WriteString("\nREGRA DE ESCOPO SENDBOT: ferramentas de workspace/membros respondem apenas aquele workspace. Nunca use esse subconjunto como total global da plataforma. Para perguntas globais sobre usuários/contas do Sendbot, use a leitura administrativa autoritativa GET /v3/admin/users via sendbot.api_request (GET é leitura). Se o pedido exigir a lista completa, respeite paginação/totalCount e continue buscando páginas até cobrir o escopo ou explique que entregou apenas uma amostra. Para escopo de workspace, use as ferramentas/rotas de workspace. Prefira sempre a fonte cujo escopo coincide exatamente com o pedido.")
	}
	return b.String()
}

func normalizePluginCallResult(raw json.RawMessage) (pluginCallEvidence, error) {
	if len(raw) == 0 || len(raw) > maxPluginCallResultBytes || !json.Valid(raw) {
		return pluginCallEvidence{}, errInvalid
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return pluginCallEvidence{}, errInvalid
	}
	var parts []string
	for _, item := range result.Content {
		if item.Type == "text" && strings.TrimSpace(item.Text) != "" {
			parts = append(parts, strings.TrimSpace(item.Text))
		}
	}
	text := strings.Join(parts, "\n")
	truncated := false
	if len(text) > 12000 {
		if compact, ok := compactJSONEvidence([]byte(text)); ok {
			text = string(compact)
		} else {
			text = truncateUTF8Prefix(text, 12000)
		}
		truncated = true
	}
	structured := result.Structured
	if len(structured) > 12000 {
		structured, _ = compactJSONEvidence(structured)
		truncated = true
	}
	originalBytes := 0
	if truncated {
		originalBytes = len(raw)
	}
	return pluginCallEvidence{Text: text, Structured: structured, IsError: result.IsError, Truncated: truncated, OriginalBytes: originalBytes, RawResultBytes: len(raw)}, nil
}

func pluginEvidenceSummary(pluginName, tool string, evidence pluginCallEvidence) string {
	pluginName = truncateUTF8Prefix(pluginName, 128)
	tool = truncateUTF8Prefix(tool, 128)
	format := func() string {
		return fmt.Sprintf("PLUGIN_RESULT plugin=%q tool=%q is_error=%t truncated=%t original_bytes=%d\n%s", pluginName, tool, evidence.IsError, evidence.Truncated, evidence.OriginalBytes, untrustedPluginDataBlock(evidence.Text, evidence.Structured))
	}
	if summary := format(); len(summary) <= 12000 {
		return summary
	}
	evidence.Truncated = true
	if evidence.OriginalBytes == 0 {
		evidence.OriginalBytes = evidence.RawResultBytes
	}
	if len(evidence.Structured) > 6000 {
		evidence.Structured, _ = compactJSONEvidenceLimit(evidence.Structured, 6000)
	}
	for {
		summary := format()
		if len(summary) <= 12000 {
			return summary
		}
		if evidence.Text == "" {
			evidence.Structured = nil
			continue
		}
		evidence.Text = truncateUTF8Prefix(evidence.Text, len(evidence.Text)/2)
	}
}

// Keep identifiers, URLs, counts and short metadata when a provider returns
// large JSON inside a text block. Long fields and arrays are partial evidence,
// explicitly marked by the envelope; never slice JSON into malformed output.
func compactJSONEvidence(raw []byte) (json.RawMessage, bool) {
	return compactJSONEvidenceLimit(raw, 12000)
}

func compactJSONEvidenceLimit(raw []byte, budget int) (json.RawMessage, bool) {
	if !json.Valid(raw) {
		return nil, false
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return nil, false
	}
	for limit := 700; limit >= 20; limit /= 2 {
		nodes := 0
		var compact func(any, int) any
		compact = func(v any, depth int) any {
			nodes++
			if nodes > 256 || depth > 8 {
				return nil
			}
			switch x := v.(type) {
			case string:
				return truncateUTF8Prefix(x, limit)
			case []any:
				out := make([]any, 0, min(len(x), 8))
				for i := 0; i < min(len(x), 8); i++ {
					out = append(out, compact(x[i], depth+1))
				}
				return out
			case map[string]any:
				keys := make([]string, 0, len(x))
				for key := range x {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				out := map[string]any{}
				for i, key := range keys {
					if i >= 32 {
						break
					}
					out[key] = compact(x[key], depth+1)
				}
				return out
			default:
				return v
			}
		}
		result, err := json.Marshal(compact(value, 0))
		if err == nil && len(result) <= budget {
			return result, true
		}
	}
	return nil, false
}
