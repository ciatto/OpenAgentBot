package main

import (
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/computeruse"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"time"
)

func (a *application) bridgeComputerTools(t task, bot Bot) []mcpbridge.ToolSpec {
	var specs []mcpbridge.ToolSpec

	if a.computer != nil {
		specs = append(specs,
			mcpbridge.ToolSpec{
				Namespace: "computer", Name: "status", Description: "Verifica suporte de Computer Use (captura e entrada no SO).",
				ReadOnly: true,
				Handler: func(ctx context.Context, _ json.RawMessage) (mcpbridge.ToolResult, error) {
					st := a.computer.Status(ctx)
					b, _ := json.Marshal(st)
					return mcpbridge.TextResult(string(b), st, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace: "computer", Name: "action", Description: "Executa ação no desktop local (click, type, key, open_app, active_window).",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"},"x":{"type":"integer"},"y":{"type":"integer"},"text":{"type":"string"},"key":{"type":"string"},"app_name":{"type":"string"}},"required":["action"]}`),
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					var req computeruse.ActionRequest
					_ = json.Unmarshal(args, &req)
					act := action{Action: "plugin", PluginID: "computer", Tool: req.Action, Arguments: args}
					started := time.Now()
					res, err := a.computer.PerformAction(ctx, req)
					status := "succeeded"
					summary := res.Output
					if err != nil {
						status = "failed"
						summary = err.Error()
					}
					_ = a.recordActionReceipt(ctx, t, bot.ID, 0, act, status, summary, time.Since(started), "")
					if err != nil {
						return mcpbridge.TextResult(err.Error(), nil, true), nil
					}
					b, _ := json.Marshal(res)
					return mcpbridge.TextResult(string(b), res, false), nil
				},
			},
		)
	}

	return specs
}
