package main

import (
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/browser"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

func (a *application) bridgeBrowserTools(who actor, bot Bot, workDir string) []mcpbridge.ToolSpec {
	var specs []mcpbridge.ToolSpec
	// Deferred Browser, Workflows, CRM, External Channels & Computer Use tools via LocalMcpBridge.
	bKey := a.botBrowserKey(who.workspace, bot.ID)
	if a.browser != nil {
		specs = append(specs,
			mcpbridge.ToolSpec{
				Namespace: "browser", Name: "open", Description: "Abre o navegador gerenciado persistente do bot em uma URL.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"headed":{"type":"boolean"}}}`),
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					var in browser.OpenOptions
					_ = json.Unmarshal(args, &in)
					st, err := a.browser.Open(ctx, bKey, in)
					if err != nil {
						return mcpbridge.TextResult(err.Error(), nil, true), nil
					}
					b, _ := json.Marshal(st)
					return mcpbridge.TextResult(string(b), st, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace: "browser", Name: "navigate", Description: "Navega a aba gerenciada do bot para uma URL http/https.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`),
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					var in struct {
						URL string `json:"url"`
					}
					_ = json.Unmarshal(args, &in)
					if err := a.browser.Navigate(ctx, bKey, in.URL); err != nil {
						return mcpbridge.TextResult(err.Error(), nil, true), nil
					}
					snap, _ := a.browser.SnapshotDOM(ctx, bKey)
					b, _ := json.Marshal(snap)
					return mcpbridge.TextResult(string(b), snap, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace: "browser", Name: "snapshot", Description: "Captura texto visível e elementos interativos da página aberta no navegador do bot.",
				ReadOnly: true,
				Handler: func(ctx context.Context, _ json.RawMessage) (mcpbridge.ToolResult, error) {
					snap, err := a.browser.SnapshotDOM(ctx, bKey)
					if err != nil {
						return mcpbridge.TextResult(err.Error(), nil, true), nil
					}
					b, _ := json.Marshal(snap)
					return mcpbridge.TextResult(string(b), snap, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace: "browser", Name: "click", Description: "Clica nas coordenadas (x, y) da página do navegador.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"x":{"type":"number"},"y":{"type":"number"}},"required":["x","y"]}`),
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					var in struct{ X, Y float64 }
					_ = json.Unmarshal(args, &in)
					if err := a.browser.Click(ctx, bKey, in.X, in.Y); err != nil {
						return mcpbridge.TextResult(err.Error(), nil, true), nil
					}
					return mcpbridge.TextResult("Clique enviado.", nil, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace: "browser", Name: "type", Description: "Digita texto no elemento focado do navegador.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					var in struct {
						Text string `json:"text"`
					}
					_ = json.Unmarshal(args, &in)
					if err := a.browser.Type(ctx, bKey, in.Text); err != nil {
						return mcpbridge.TextResult(err.Error(), nil, true), nil
					}
					return mcpbridge.TextResult("Texto digitado.", nil, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace: "browser", Name: "eval", Description: "Executa expressão JavaScript na página do navegador.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"script":{"type":"string"}},"required":["script"]}`),
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					var in struct {
						Script string `json:"script"`
					}
					_ = json.Unmarshal(args, &in)
					raw, err := a.browser.Evaluate(ctx, bKey, in.Script)
					if err != nil {
						return mcpbridge.TextResult(err.Error(), nil, true), nil
					}
					return mcpbridge.TextResult(string(raw), nil, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace: "browser", Name: "close", Description: "Encerra o navegador gerenciado do bot.",
				Handler: func(ctx context.Context, _ json.RawMessage) (mcpbridge.ToolResult, error) {
					_ = a.browser.Close(ctx, bKey)
					return mcpbridge.TextResult("Navegador encerrado.", nil, false), nil
				},
			},
		)
	}

	return specs
}
