package main

import (
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

func (a *application) bridgeGrantedTools(ctx context.Context, who actor, t task, bot Bot) []mcpbridge.ToolSpec {
	var specs []mcpbridge.ToolSpec
	// Deferred built-in tools (web_search, web_fetch, run_python) + granted remote MCP plugin tools
	for _, bt := range builtinToolViews() {
		if bt.Tool == "generate_image" {
			continue
		}
		toolName := bt.Tool
		specs = append(specs, mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        toolName,
			Description: bt.Description,
			InputSchema: bt.InputSchema,
			Direct:      false,
			ReadOnly:    bt.ReadOnly,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				raw, err := a.callBuiltin(ctx, who.workspace, toolName, args)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				var res mcpbridge.ToolResult
				_ = json.Unmarshal(raw, &res)
				return res, nil
			},
		})
	}

	tools, err := a.taskToolViews(ctx, who.workspace, bot.ID, who)
	if err == nil {
		for _, pt := range tools {
			if pt.PluginID == builtinPluginID {
				continue
			}
			pluginID := pt.PluginID
			ns := sanitizeNamespace(pt.PluginName, pluginID)
			toolName := pt.Tool
			specs = append(specs, mcpbridge.ToolSpec{
				Namespace:   ns,
				Name:        toolName,
				Description: pt.Description,
				InputSchema: pt.InputSchema,
				Direct:      false,
				ReadOnly:    pt.ReadOnly,
				Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					var authority *task
					if bot.ID == "ciatto" && who.role == "owner" {
						authority = &t
					}
					act := action{Action: "plugin", PluginID: pluginID, Tool: toolName, Arguments: args}
					// The remote catalog hint is not execution authority. Classify the
					// current endpoint and exact arguments; a lookup error must not dispatch.
					isRO, classificationErr := a.pluginActionIsReadOnly(ctx, who.workspace, act)
					if classificationErr != nil {
						return mcpbridge.TextResult("Tool authorization could not be verified.", nil, true), nil
					}
					rawText, _, execErr := a.executeGuardedTool(ctx, who, t, bot, act, isRO, func(callCtx context.Context) (string, error) {
						raw, callErr := a.callPluginWithAuthority(callCtx, who.workspace, bot.ID, pluginID, toolName, args, authority)
						if callErr != nil {
							return "", callErr
						}
						return string(raw), nil
					})
					if execErr != nil {
						return mcpbridge.TextResult(execErr.Error(), nil, true), nil
					}
					var res mcpbridge.ToolResult
					if json.Unmarshal([]byte(rawText), &res) == nil && len(res.Content) > 0 {
						return res, nil
					}
					return mcpbridge.TextResult(rawText, nil, false), nil
				},
			})
		}
	}

	return specs
}
