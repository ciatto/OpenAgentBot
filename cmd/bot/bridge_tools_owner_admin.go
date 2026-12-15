package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"io"
	"strings"
)

func ownerBridgeAllowed(who actor, t task, bot Bot) bool {
	return who.role == "owner" && who.workspace != "" && who.workspace == t.Workspace &&
		bot.ID == "ciatto" && t.BotID == "ciatto" && t.ID != "" && !t.Callback
}

func decodeOwnerTool[T any](raw json.RawMessage, out *T) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || len(trimmed) > 8192 || trimmed[0] != '{' {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(out) == nil && d.Decode(new(any)) == io.EOF
}

func ownerToolDenied() mcpbridge.ToolResult {
	return mcpbridge.TextResult("Operação não executada: argumentos ou autorização inválidos.", nil, true)
}

func ownerBotSummary(b Bot, dedup bool) map[string]any {
	return map[string]any{"persisted": true, "existing": dedup, "bot_id": b.ID,
		"name": b.Name, "nickname": b.Nickname, "role": b.Role, "status": b.Status,
		"revision": b.Revision, "provider_id": b.ProviderID, "model_id": b.ModelID,
		"permissions_added": false, "source": "workspace_database"}
}

func ownerNickname(name string) string {
	var b strings.Builder
	sep := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			sep = false
		} else if b.Len() > 0 && !sep && (r == ' ' || r == '-' || r == '_') {
			b.WriteByte('_')
			sep = true
		}
	}
	return strings.TrimSuffix(b.String(), "_")
}

func (a *application) bridgeOwnerAdminTools(who actor, t task, bot Bot) []mcpbridge.ToolSpec {
	if !ownerBridgeAllowed(who, t, bot) {
		return nil
	}
	return []mcpbridge.ToolSpec{
		{
			Namespace: "ciatto", Name: "create_bot", Direct: true,
			Description: "Cria um colega/bot REAL no workspace para o proprietário. Informe name; nickname, role, instructions, status, capabilities e responsibilities opcionais. Retorna ID persistido. Não peça a interface visual nem afirme sucesso sem recibo. O novo bot usa o provedor/modelo do coordenador, sem permissões de plugins.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":80},"nickname":{"type":"string"},"role":{"type":"string"},"instructions":{"type":"string"},"status":{"type":"string","enum":["active","paused"]},"capabilities":{"type":"array","items":{"type":"string"}},"responsibilities":{"type":"array","items":{"type":"string"}}},"required":["name"],"additionalProperties":false}`),
			Handler: func(ctx context.Context, raw json.RawMessage) (mcpbridge.ToolResult, error) {
				owner, err := a.coordinatorOwner(ctx, t)
				if err != nil {
					return ownerToolDenied(), nil
				}
				var in struct {
					Name             string   `json:"name"`
					Nickname         string   `json:"nickname"`
					Role             string   `json:"role"`
					Instructions     string   `json:"instructions"`
					Status           string   `json:"status"`
					Capabilities     []string `json:"capabilities"`
					Responsibilities []string `json:"responsibilities"`
				}
				if !decodeOwnerTool(raw, &in) {
					return ownerToolDenied(), nil
				}
				in.Name = strings.TrimSpace(in.Name)
				if in.Nickname == "" {
					in.Nickname = ownerNickname(in.Name)
				}
				in.Nickname = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(in.Nickname), "@"))
				if in.Role == "" {
					in.Role = "Assistente operacional"
				}
				if in.Status == "" {
					in.Status = "active"
				}
				if in.Name == "" || in.Nickname == "" {
					return ownerToolDenied(), nil
				}
				known, err := a.bots(ctx, t.Workspace)
				if err != nil {
					return ownerToolDenied(), nil
				}
				for _, b := range known {
					if b.Nickname != in.Nickname {
						continue
					}
					if !strings.EqualFold(b.Name, in.Name) {
						return mcpbridge.TextResult("Nickname indisponível: outro bot já usa esse identificador.", nil, true), nil
					}
					return mcpbridge.TextResult("Colega existente: cadastro não duplicado.", ownerBotSummary(b, true), false), nil
				}
				create := Bot{Name: in.Name, Nickname: in.Nickname, Role: in.Role,
					Instructions: in.Instructions, Status: in.Status, Capabilities: in.Capabilities,
					Responsibilities: in.Responsibilities, ProviderID: bot.ProviderID,
					ProviderAccountID: bot.ProviderAccountID, ModelID: bot.ModelID,
					ReasoningEffort: bot.ReasoningEffort, AutonomyMode: bot.AutonomyMode}
				out, err := a.performActionV2(ctx, owner, t, bot, action{Action: "create_bot", Bot: create}, 0)
				if err != nil {
					return ownerToolDenied(), nil
				}
				created, ok := out.(Bot)
				if !ok || created.ID == "" {
					return ownerToolDenied(), nil
				}
				current, err := a.bots(ctx, t.Workspace)
				if err != nil {
					return ownerToolDenied(), nil
				}
				for _, b := range current {
					if b.ID == created.ID && b.Nickname == in.Nickname {
						a.emitWorkspaceWake(ctx, t.Workspace, "", map[string]any{"bots_updated": true})
						return mcpbridge.TextResult("Colega criado e confirmado: @"+b.Nickname, ownerBotSummary(b, false), false), nil
					}
				}
				return ownerToolDenied(), nil
			},
		},
		{
			Namespace: "ciatto", Name: "update_bot", Direct: true,
			Description: "Altera nome, nickname, role ou status de um bot por id ou @nickname preservando identidade e histórico. expected_revision opcional; retorno contém revisão persistida. Não concede permissões.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"},"expected_revision":{"type":"integer","minimum":0},"name":{"type":"string"},"nickname":{"type":"string"},"role":{"type":"string"},"status":{"type":"string","enum":["active","paused"]}},"required":["target"],"additionalProperties":false}`),
			Handler: func(ctx context.Context, raw json.RawMessage) (mcpbridge.ToolResult, error) {
				owner, err := a.coordinatorOwner(ctx, t)
				if err != nil {
					return ownerToolDenied(), nil
				}
				var in struct {
					Target           string `json:"target"`
					ExpectedRevision int64  `json:"expected_revision"`
					Name             string `json:"name"`
					Nickname         string `json:"nickname"`
					Role             string `json:"role"`
					Status           string `json:"status"`
				}
				if !decodeOwnerTool(raw, &in) || in.Target == "" ||
					(in.Name == "" && in.Nickname == "" && in.Role == "" && in.Status == "") {
					return ownerToolDenied(), nil
				}
				known, err := a.bots(ctx, t.Workspace)
				if err != nil {
					return ownerToolDenied(), nil
				}
				b, err := resolveBotTargetV2(in.Target, known, "ciatto")
				if err != nil {
					return ownerToolDenied(), nil
				}
				if in.ExpectedRevision > 0 && in.ExpectedRevision != b.Revision {
					return mcpbridge.TextResult("Revisão obsoleta; consulte o bot novamente.", nil, true), nil
				}
				if in.Name != "" {
					b.Name = in.Name
				}
				if in.Nickname != "" {
					b.Nickname = in.Nickname
				}
				if in.Role != "" {
					b.Role = in.Role
				}
				if in.Status != "" {
					b.Status = in.Status
				}
				saved, err := a.saveBot(ctx, owner, b)
				if err != nil {
					return ownerToolDenied(), nil
				}
				a.emitWorkspaceWake(ctx, t.Workspace, "", map[string]any{"bots_updated": true})
				return mcpbridge.TextResult("Perfil atualizado e versionado.", ownerBotSummary(saved, false), false), nil
			},
		},
	}
}

func ownerAdminGuidance(who actor, t task, bot Bot) string {
	if !ownerBridgeAllowed(who, t, bot) {
		return ""
	}
	return "\nADMINISTRAÇÃO REAL: você tem ferramentas MCP ciatto.create_bot, ciatto.update_bot, ciatto.create_group, ciatto.inspect_task e ciatto.inspect_workspace. Quando pedirem criar um colega, use create_bot (name é suficiente), veja o recibo persistido e informe o ID; não peça URL nem interface administrativa. Cadastros não concedem acesso a ferramentas. Se ferramenta retornar erro, não diga que concluiu.\n"
}
