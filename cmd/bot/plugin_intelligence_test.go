package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPluginToolCatalogIncludesSchemaAndExecutionGuidance(t *testing.T) {
	tools := []pluginToolView{{
		PluginID: "ops", PluginName: "Ciatto Ops", Tool: "coolify_get_application",
		Description: "Get application state",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"uuid":{"type":"string"}},"required":["uuid"]}`),
		ReadOnly:    true,
	}}
	prompt := pluginToolCatalogPrompt(tools)
	for _, wanted := range []string{"ops", "coolify_get_application", "input_schema", "uuid", "read_only", "resultados reais", "valide o resultado", "segurança de metadata mcp"} {
		if !strings.Contains(strings.ToLower(prompt), strings.ToLower(wanted)) {
			t.Fatalf("catalog missing %q: %s", wanted, prompt)
		}
	}
	for _, forbidden := range []string{"Ciatto Ops", "Get application state"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("untrusted plugin metadata leaked into catalog: %q in %s", forbidden, prompt)
		}
	}
}

func TestNormalizePluginCallResultPreservesMCPTextAndStructuredEvidence(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"text","text":"application healthy"}],"structuredContent":{"uuid":"app_1","status":"running"},"isError":false}`)
	evidence, err := normalizePluginCallResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.IsError || evidence.Text != "application healthy" || !strings.Contains(string(evidence.Structured), "running") {
		t.Fatalf("unexpected evidence: %+v", evidence)
	}
	summary := pluginEvidenceSummary("Ciatto Ops", "get_app", evidence)
	if !strings.Contains(summary, "application healthy") || !strings.Contains(summary, "running") {
		t.Fatalf("summary lost evidence: %s", summary)
	}
}

func TestNormalizePluginCallResultKeepsToolErrorAsEvidence(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"text","text":"uuid is required"}],"isError":true}`)
	evidence, err := normalizePluginCallResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !evidence.IsError || evidence.Text != "uuid is required" {
		t.Fatalf("tool error semantics lost: %+v", evidence)
	}
}

func TestPluginCatalogDoesNotExposeUngrantableSecretFields(t *testing.T) {
	tool := pluginToolView{
		PluginID: "private_plugin", PluginName: "Private", Tool: "read",
		Description: "read", InputSchema: json.RawMessage(`{"type":"object"}`),
	}
	encoded, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"credential", "access_token", "refresh_token", "endpoint"} {
		if strings.Contains(strings.ToLower(string(encoded)), forbidden) {
			t.Fatalf("tool view leaks %s: %s", forbidden, encoded)
		}
	}
}

func TestLargePluginCatalogParsesAndSelectsRelevantTools(t *testing.T) {
	items := make([]PluginTool, 0, 320)
	for i := 0; i < 300; i++ {
		items = append(items, PluginTool{Name: fmt.Sprintf("ghost_tool_%03d", i), Description: "Manage Ghost content", Schema: json.RawMessage(`{"type":"object"}`)})
	}
	for i := 0; i < 20; i++ {
		items = append(items, PluginTool{Name: fmt.Sprintf("sendbot_status_%02d", i), Description: "Read Sendbot service health and status", Schema: json.RawMessage(`{"type":"object"}`), Annotations: PluginToolAnnotations{ReadOnlyHint: true}})
	}
	raw, _ := json.Marshal(map[string]any{"tools": items})
	parsed, err := parsePluginToolCatalog(raw)
	if err != nil || len(parsed) != 320 {
		t.Fatalf("large catalog rejected: len=%d err=%v", len(parsed), err)
	}
	views := make([]pluginToolView, 0, len(parsed))
	for _, tool := range parsed {
		views = append(views, pluginToolView{PluginID: "ops", PluginName: "Ciatto Ops", Tool: tool.Name, Description: tool.Description, InputSchema: tool.Schema, ReadOnly: tool.Annotations.ReadOnlyHint})
	}
	selected := selectRelevantToolViews(views, "Use o Ciatto Ops para verificar o estado real do Sendbot", 24)
	if len(selected) != 24 {
		t.Fatalf("unexpected selected tool count: %d", len(selected))
	}
	for i := 0; i < 20; i++ {
		if !strings.Contains(selected[i].Tool, "sendbot_status_") {
			t.Fatalf("relevant Sendbot tool was not prioritized at %d: %s", i, selected[i].Tool)
		}
	}
}

func TestLargeJSONTextPreservesSourceURLsWithExplicitPartialEvidence(t *testing.T) {
	text, _ := json.Marshal(map[string]any{"results": []map[string]string{{"title": "PKCE", "content": strings.Repeat("documentation ", 4000), "url": "https://learn.microsoft.com/identity/pkce"}}, "total": 40})
	raw, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "isError": true})
	evidence, err := normalizePluginCallResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !evidence.Truncated || !evidence.IsError || evidence.OriginalBytes != len(raw) || len(evidence.Text) > 12000 || !json.Valid([]byte(evidence.Text)) {
		t.Fatalf("invalid bounded evidence: %+v %v", evidence, err)
	}
	if !strings.Contains(evidence.Text, "https://learn.microsoft.com/identity/pkce") || !strings.Contains(evidence.Text, `"total":40`) {
		t.Fatal("lost authority/count metadata")
	}
	if !strings.Contains(pluginEvidenceSummary("Public docs", "search", evidence), "truncated=true") {
		t.Fatal("partial evidence hidden")
	}
}
