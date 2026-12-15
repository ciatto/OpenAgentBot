package main

import (
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"strings"
)

// A narrow administrative extension: no generic SQL, shell, web access,
// secret transport, or client-supplied workspace/actor authority.
func (a *application) bridgeOwnerOrganizationTools(who actor, t task, bot Bot) []mcpbridge.ToolSpec {
	if !ownerBridgeAllowed(who, t, bot) {
		return nil
	}
	return []mcpbridge.ToolSpec{
		{
			Namespace: "ciatto", Name: "inspect_task", Direct: true, ReadOnly: true,
			Description: "Leia estado e recibos REAIS de uma tarefa deste workspace antes de afirmar conclusão. Use task_id exato e offset para paginação. Não fornece credenciais nem outros tenants.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"task_id":{"type":"string","minLength":1},"offset":{"type":"integer","minimum":0,"maximum":10000}},"required":["task_id"],"additionalProperties":false}`),
			Handler: func(ctx context.Context, raw json.RawMessage) (mcpbridge.ToolResult, error) {
				if _, err := a.coordinatorOwner(ctx, t); err != nil {
					return ownerToolDenied(), nil
				}
				var in struct {
					TaskID string `json:"task_id"`
					Offset int    `json:"offset"`
				}
				if !decodeOwnerTool(raw, &in) || strings.TrimSpace(in.TaskID) == "" || in.Offset < 0 || in.Offset > 10000 {
					return ownerToolDenied(), nil
				}
				result, err := a.inspectCoordinatorTask(ctx, t, in.TaskID, in.Offset)
				if err != nil {
					return ownerToolDenied(), nil
				}
				encoded, err := json.Marshal(result)
				if err != nil {
					return ownerToolDenied(), nil
				}
				return mcpbridge.TextResult(string(encoded), result, false), nil
			},
		},
		{
			Namespace: "ciatto", Name: "create_group", Direct: true,
			Description: "Cria equipe ou setor no workspace com membros existentes. name obrigatório, kind=team/sector, members usa IDs reais ou @nickname; sem membros, inclui somente coordenador. Nenhuma ferramenta ou permissão é concedida. Retorna ID e revisão persistidos.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1},"kind":{"type":"string","enum":["team","sector"]},"members":{"type":"array","items":{"type":"string"}},"context":{"type":"string"}},"required":["name"],"additionalProperties":false}`),
			Handler: func(ctx context.Context, raw json.RawMessage) (mcpbridge.ToolResult, error) {
				owner, err := a.coordinatorOwner(ctx, t)
				if err != nil {
					return ownerToolDenied(), nil
				}
				var in struct {
					Name    string   `json:"name"`
					Kind    string   `json:"kind"`
					Members []string `json:"members"`
					Context string   `json:"context"`
				}
				if !decodeOwnerTool(raw, &in) {
					return ownerToolDenied(), nil
				}
				in.Name = strings.TrimSpace(in.Name)
				if in.Name == "" {
					return ownerToolDenied(), nil
				}
				if in.Kind == "" {
					in.Kind = "team"
				}
				if len(in.Members) == 0 {
					in.Members = []string{"ciatto"}
				}
				bots, err := a.bots(ctx, t.Workspace)
				if err != nil {
					return ownerToolDenied(), nil
				}
				members := make([]string, 0, len(in.Members))
				seen := map[string]bool{}
				for _, target := range in.Members {
					b, e := resolveBotTargetV2(target, bots, "")
					if e != nil || seen[b.ID] {
						return ownerToolDenied(), nil
					}
					seen[b.ID] = true
					members = append(members, b.ID)
				}
				// Repeated agent turns must not duplicate an existing matching team.
				groups, err := a.groups(ctx, t.Workspace)
				if err != nil {
					return ownerToolDenied(), nil
				}
				for _, g := range groups {
					if !strings.EqualFold(g.Name, in.Name) {
						continue
					}
					if g.Kind != in.Kind || len(g.Members) != len(members) {
						return mcpbridge.TextResult("Já existe um grupo com esse nome e configuração diferente.", nil, true), nil
					}
					matched := true
					for _, m := range members {
						found := false
						for _, gm := range g.Members {
							if m == gm {
								found = true
								break
							}
						}
						if !found {
							matched = false
						}
					}
					if !matched {
						return mcpbridge.TextResult("O nome de grupo já existe com outros membros.", nil, true), nil
					}
					return mcpbridge.TextResult("Equipe/setor já cadastrado.", map[string]any{"persisted": true, "existing": true, "group_id": g.ID, "name": g.Name, "kind": g.Kind, "revision": g.Revision}, false), nil
				}
				created, err := a.saveGroup(ctx, owner, Group{Name: in.Name, Kind: in.Kind, Members: members, Context: in.Context})
				if err != nil {
					return ownerToolDenied(), nil
				}
				readback, err := a.groups(ctx, t.Workspace)
				if err != nil {
					return ownerToolDenied(), nil
				}
				for _, g := range readback {
					if g.ID == created.ID {
						a.emitWorkspaceWake(ctx, t.Workspace, "", map[string]any{"groups_updated": true})
						return mcpbridge.TextResult("Equipe/setor criado e confirmado no banco.", map[string]any{
							"persisted": true, "existing": false, "group_id": g.ID, "name": g.Name, "kind": g.Kind,
							"members": g.Members, "revision": g.Revision, "permissions_added": false,
						}, false), nil
					}
				}
				return ownerToolDenied(), nil
			},
		},
	}
}
