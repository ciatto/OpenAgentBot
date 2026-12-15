package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"os"
	"strings"
	"sync"
)

func (a *application) bridgeDirectTools(who actor, t task, bot Bot, workDir string, isChannel bool, quietMu *sync.Mutex, isQuiet *bool) []mcpbridge.ToolSpec {
	var specs []mcpbridge.ToolSpec
	// Direct collaboration, memory, and workflow-control tools:
	specs = append(specs,
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "list_agents",
			Description: "Lista todos os bots do workspace, seus IDs, nicknames, funções, provedores e status.",
			Direct:      true,
			ReadOnly:    true,
			Handler: func(ctx context.Context, _ json.RawMessage) (mcpbridge.ToolResult, error) {
				bots, err := a.bots(ctx, who.workspace)
				if err != nil {
					return mcpbridge.ToolResult{}, err
				}
				b, _ := json.MarshalIndent(bots, "", "  ")
				return mcpbridge.TextResult(string(b), bots, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "send_message",
			Description: "Envia ou delega diretamente uma tarefa para outro bot do workspace pelo id ou @nickname, com idempotência e dependências opcionais.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"},"task":{"type":"string"},"idempotency_key":{"type":"string"},"depends_on":{"type":"array","items":{"type":"string"}}},"required":["target","task"]}`),
			Direct:      true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Target         string   `json:"target"`
					Task           string   `json:"task"`
					IdempotencyKey string   `json:"idempotency_key"`
					DependsOn      []string `json:"depends_on"`
				}
				if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.Target) == "" || strings.TrimSpace(in.Task) == "" {
					return mcpbridge.TextResult("target e task são obrigatórios.", nil, true), nil
				}
				bots, err := a.bots(ctx, who.workspace)
				if err != nil {
					return mcpbridge.ToolResult{}, err
				}
				rec, err := resolveBotTargetV2(in.Target, bots, "")
				if err != nil {
					return mcpbridge.TextResult("Bot alvo não encontrado.", nil, true), nil
				}
				del, dedup, err := a.createPeerDelegation(ctx, who, t, bot, rec, in.Task, in.IdempotencyKey, in.DependsOn)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				return mcpbridge.TextResult(fmt.Sprintf("Delegação direta para @%s (id=%s status=%s dedup=%v).", rec.Nickname, del.ID, del.Status, dedup), del, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "delegate_parallel",
			Description: "Planeja múltiplas delegações diretas paralelas ou encadeadas via depends_on entre especialistas.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"steps":{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"target":{"type":"string"},"task":{"type":"string"},"depends_on":{"type":"array","items":{"type":"string"}}},"required":["target","task"]}}},"required":["steps"]}`),
			Direct:      true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Steps []struct {
						Key       string   `json:"key"`
						Target    string   `json:"target"`
						Task      string   `json:"task"`
						DependsOn []string `json:"depends_on"`
					} `json:"steps"`
				}
				if json.Unmarshal(args, &in) != nil || len(in.Steps) == 0 {
					return mcpbridge.TextResult("steps é obrigatório.", nil, true), nil
				}
				bots, err := a.bots(ctx, who.workspace)
				if err != nil {
					return mcpbridge.ToolResult{}, err
				}
				out := make([]peerDelegationView, 0, len(in.Steps))
				for idx, st := range in.Steps {
					rec, rErr := resolveBotTargetV2(st.Target, bots, "")
					if rErr != nil {
						return mcpbridge.TextResult("Agente não encontrado: "+st.Target, nil, true), nil
					}
					key := st.Key
					if key == "" {
						key = fmt.Sprintf("par_%d_%s", idx+1, rec.ID)
					}
					del, _, dErr := a.createPeerDelegation(ctx, who, t, bot, rec, st.Task, key, st.DependsOn)
					if dErr != nil {
						return mcpbridge.TextResult(dErr.Error(), nil, true), nil
					}
					out = append(out, del)
				}
				b, _ := json.Marshal(out)
				return mcpbridge.TextResult(string(b), out, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "review_delegation",
			Description: "Registra revisão de entrega (approved ou changes_requested) de uma delegação peer.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"delegation_id":{"type":"string"},"status":{"type":"string","enum":["approved","changes_requested"]},"note":{"type":"string"}},"required":["delegation_id","status"]}`),
			Direct:      true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					DelegationID string `json:"delegation_id"`
					Status       string `json:"status"`
					Note         string `json:"note"`
				}
				if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.DelegationID) == "" {
					return mcpbridge.TextResult("delegation_id inválido.", nil, true), nil
				}
				_, err := a.db.pool.Exec(ctx, `UPDATE bot_peer_delegations SET review_status=$3,updated_at=now() WHERE workspace_id=$1 AND id=$2`,
					who.workspace, in.DelegationID, in.Status)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				return mcpbridge.TextResult("Revisão registrada: "+in.Status, map[string]any{"id": in.DelegationID, "review_status": in.Status}, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "remember",
			Description: "Salva uma memória persistente para este bot ou para o workspace.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"},"content":{"type":"string"},"kind":{"type":"string","enum":["project","decision","pending","delivery","source","note"]},"scope":{"type":"string","enum":["bot","workspace"]}},"required":["title","content"]}`),
			Direct:      true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Title   string `json:"title"`
					Content string `json:"content"`
					Kind    string `json:"kind"`
					Scope   string `json:"scope"`
				}
				if json.Unmarshal(args, &in) != nil {
					return mcpbridge.TextResult("Argumentos inválidos.", nil, true), nil
				}
				if in.Kind == "" {
					in.Kind = "note"
				}
				bid := bot.ID
				if in.Scope == "workspace" {
					bid = ""
				}
				item, err := a.saveMemoryItem(ctx, who, MemoryItem{BotID: bid, Kind: in.Kind, Title: in.Title, Content: in.Content, Status: "open"}, t)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				return mcpbridge.TextResult("Memória salva: "+item.ID, item, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "search_memories",
			Description: "Busca memórias persistentes do bot e do workspace por palavras-chave.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
			Direct:      true,
			ReadOnly:    true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Query string `json:"query"`
				}
				_ = json.Unmarshal(args, &in)
				rows, err := a.db.pool.Query(ctx, `
SELECT id,bot_id,kind,title,content,status FROM bot_memory_items
WHERE workspace_id=$1 AND status='open' AND (bot_id='' OR bot_id=$2)
  AND ($3='' OR title ILIKE '%'||$3||'%' OR content ILIKE '%'||$3||'%')
ORDER BY updated_at DESC LIMIT 12`, who.workspace, bot.ID, strings.TrimSpace(in.Query))
				if err != nil {
					return mcpbridge.ToolResult{}, err
				}
				defer rows.Close()
				var items []MemoryItem
				for rows.Next() {
					var m MemoryItem
					if rows.Scan(&m.ID, &m.BotID, &m.Kind, &m.Title, &m.Content, &m.Status) == nil {
						items = append(items, m)
					}
				}
				b, _ := json.MarshalIndent(items, "", "  ")
				return mcpbridge.TextResult(string(b), items, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "forget_memory",
			Description: "Arquiva uma memória pelo ID.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`),
			Direct:      true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(args, &in)
				_, err := a.db.pool.Exec(ctx, `UPDATE bot_memory_items SET status='archived',updated_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, in.ID)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				return mcpbridge.TextResult("Memória arquivada.", nil, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "attach_files_to_response",
			Description: "Valida arquivos dentro do workspace do bot para anexar à resposta.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"paths":{"type":"array","items":{"type":"string"}}},"required":["paths"]}`),
			Direct:      true,
			ReadOnly:    true,
			Handler: func(_ context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Paths []string `json:"paths"`
				}
				_ = json.Unmarshal(args, &in)
				var attached []string
				for _, p := range in.Paths {
					if abs, err := resolveContainedPath(workDir, p); err == nil {
						if _, stErr := os.Stat(abs); stErr == nil {
							attached = append(attached, p)
						}
					}
				}
				b, _ := json.Marshal(attached)
				return mcpbridge.TextResult("Arquivos prontos: "+string(b), map[string]any{"paths": attached}, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "react_to_user_message",
			Description: "Adiciona uma reação emoji à última mensagem do usuário neste canal.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"emoji":{"type":"string"}},"required":["emoji"]}`),
			Direct:      true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Emoji string `json:"emoji"`
				}
				if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.Emoji) == "" {
					return mcpbridge.TextResult("emoji obrigatório.", nil, true), nil
				}
				var msgID string
				_ = a.db.pool.QueryRow(ctx, `SELECT id FROM bot_messages WHERE workspace_id=$1 AND channel_id=$2 AND role='user' ORDER BY seq DESC LIMIT 1`, who.workspace, t.Channel).Scan(&msgID)
				if msgID != "" {
					b, _ := json.Marshal([]map[string]any{{"emoji": in.Emoji, "users": []string{bot.ID}}})
					_, _ = a.db.pool.Exec(ctx, `UPDATE bot_messages SET reactions=$3 WHERE workspace_id=$1 AND id=$2`, who.workspace, msgID, b)
					a.emitWorkspaceWake(ctx, who.workspace, t.Channel, map[string]any{"message_reacted": msgID})
				}
				return mcpbridge.TextResult("Reação registrada.", nil, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "routine_no_update",
			Description: "Sinaliza que a execução de rotina não encontrou novidades e deve permanecer silenciosa.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string"}}}`),
			Direct:      true,
			Handler: func(_ context.Context, _ json.RawMessage) (mcpbridge.ToolResult, error) {
				quietMu.Lock()
				*isQuiet = true
				quietMu.Unlock()
				return mcpbridge.TextResult("quiet", map[string]any{"status": "quiet"}, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "routine_report_failure",
			Description: "Registra uma falha explícita em execução de rotina.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"error":{"type":"string"}},"required":["error"]}`),
			Direct:      true,
			Handler: func(_ context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Error string `json:"error"`
				}
				_ = json.Unmarshal(args, &in)
				return mcpbridge.TextResult("Falha registrada: "+in.Error, nil, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "ask_user",
			Description: "Formula uma pergunta objetiva ao usuário quando houver dúvida bloqueante.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"question":{"type":"string"}},"required":["question"]}`),
			Direct:      true,
			Handler: func(_ context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Question string `json:"question"`
				}
				_ = json.Unmarshal(args, &in)
				return mcpbridge.TextResult("Pergunta enviada ao usuário: "+in.Question, nil, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace:   "ciatto",
			Name:        "generate_image",
			Description: "Gera uma imagem a partir de prompt detalhado via Ciatto AI quando disponível.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"},"size":{"type":"string"}},"required":["prompt"]}`),
			Direct:      true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				raw, err := a.callBuiltin(ctx, who.workspace, "generate_image", args)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				var res mcpbridge.ToolResult
				_ = json.Unmarshal(raw, &res)
				return res, nil
			},
		},
	)

	if isChannel {
		specs = append(specs,
			mcpbridge.ToolSpec{
				Namespace:   "ciatto",
				Name:        "channel_reply",
				Description: "Envia resposta direcionada ao canal compartilhado.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}},"required":["message"]}`),
				Direct:      true,
				Handler: func(_ context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					return mcpbridge.TextResult("accepted", map[string]any{"accepted": true}, false), nil
				},
			},
			mcpbridge.ToolSpec{
				Namespace:   "ciatto",
				Name:        "channel_result",
				Description: "Entrega o resultado final de tarefa delegada no canal compartilhado.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}`),
				Direct:      true,
				Handler: func(_ context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
					return mcpbridge.TextResult("accepted", map[string]any{"accepted": true}, false), nil
				},
			},
		)
	}

	specs = append(specs, a.bridgeCoordinatorReadTools(who, t, bot)...)
	specs = append(specs, a.bridgeOwnerAdminTools(who, t, bot)...)
	specs = append(specs, a.bridgeOwnerOrganizationTools(who, t, bot)...)

	return specs
}
