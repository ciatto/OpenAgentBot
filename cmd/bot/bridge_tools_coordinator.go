package main

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

// Expose only an owner-scoped read operation to the provider's MCP bridge.
// The model cannot supply identity, workspace or task authority. Those are
// captured from the actual admitted task and revalidated for every call.
func (a *application) bridgeCoordinatorReadTools(who actor, t task, bot Bot) []mcpbridge.ToolSpec {
	if who.role != "owner" || who.workspace == "" || who.workspace != t.Workspace || bot.ID != "ciatto" || t.BotID != "ciatto" || t.ID == "" || t.Callback {
		return nil
	}
	return []mcpbridge.ToolSpec{{
		Namespace: "ciatto", Name: "inspect_workspace",
		Description: "Consulta somente leitura do inventário real deste workspace para o coordenador autorizado: preferências efetivas, agentes, grupos, políticas e ferramentas cadastradas. Paginação por offset; não modifica configurações e não revela credenciais.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"offset":{"type":"integer","minimum":0,"maximum":10000}},"additionalProperties":false}`),
		Direct:      true, ReadOnly: true,
		Handler: func(ctx context.Context, raw json.RawMessage) (mcpbridge.ToolResult, error) {
			// Recheck the current owner, task lease, revision and live session before
			// accessing anything. Tool registration is not a durable grant.
			if _, err := a.coordinatorOwner(ctx, t); err != nil {
				return mcpbridge.TextResult("Consulta indisponível: sessão ou autorização do proprietário inválida.", nil, true), nil
			}
			in := struct {
				Offset int `json:"offset"`
			}{}
			if len(raw) > 1024 {
				return mcpbridge.TextResult("Argumentos inválidos.", nil, true), nil
			}
			if len(strings.TrimSpace(string(raw))) > 0 && string(raw) != "null" {
				var fields map[string]json.RawMessage
				if json.Unmarshal(raw, &fields) != nil || len(fields) > 1 {
					return mcpbridge.TextResult("Argumentos inválidos.", nil, true), nil
				}
				for key := range fields {
					if key != "offset" {
						return mcpbridge.TextResult("Argumentos inválidos.", nil, true), nil
					}
				}
				if json.Unmarshal(raw, &in) != nil {
					return mcpbridge.TextResult("Argumentos inválidos.", nil, true), nil
				}
			}
			if in.Offset < 0 || in.Offset > 10000 {
				return mcpbridge.TextResult("Offset inválido.", nil, true), nil
			}
			result, err := a.inspectCoordinatorWorkspace(ctx, t, action{Offset: in.Offset})
			if err != nil {
				return mcpbridge.TextResult("Inventário indisponível ou sessão sem autorização.", nil, true), nil
			}
			payload, err := json.Marshal(result)
			if err != nil {
				return mcpbridge.TextResult("Erro ao preparar inventário.", nil, true), nil
			}
			return mcpbridge.TextResult(string(payload), result, false), nil
		},
	}}
}
