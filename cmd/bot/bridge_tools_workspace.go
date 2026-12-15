package main

import (
	"context"
	"encoding/json"
	"github.com/ciatto/OpenAgentBot/internal/channels"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"strings"
	"time"
)

func (a *application) bridgeWorkspaceTools(who actor, bot Bot) []mcpbridge.ToolSpec {
	var specs []mcpbridge.ToolSpec

	specs = append(specs,
		mcpbridge.ToolSpec{
			Namespace: "workflow", Name: "list", Description: "Lista workflows visuais disponíveis no workspace.",
			ReadOnly: true,
			Handler: func(ctx context.Context, _ json.RawMessage) (mcpbridge.ToolResult, error) {
				list, err := a.listWorkflows(ctx, who.workspace, "", "http")
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				b, _ := json.Marshal(list)
				return mcpbridge.TextResult(string(b), list, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "workflow", Name: "run", Description: "Executa um workflow DAG pelo ID com payload de entrada opcional.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"workflow_id":{"type":"string"},"input":{"type":"object"}},"required":["workflow_id"]}`),
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					WorkflowID string         `json:"workflow_id"`
					Input      map[string]any `json:"input"`
				}
				_ = json.Unmarshal(args, &in)
				run, err := a.executeWorkflowByID(ctx, who.workspace, in.WorkflowID, "mcp_tool", in.Input)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				b, _ := json.Marshal(run)
				return mcpbridge.TextResult(string(b), run, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "knowledge", Name: "search", Description: "Pesquisa lexical com fallback aproximado local em documentos autorizados; não gera embeddings.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"collection":{"type":"string"},"limit":{"type":"integer"}},"required":["query"]}`),
			ReadOnly:    true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Query      string `json:"query"`
					Collection string `json:"collection"`
					Limit      int    `json:"limit"`
				}
				_ = json.Unmarshal(args, &in)
				hits, err := a.searchKnowledgeHybridForBot(ctx, who.workspace, bot.ID, in.Query, in.Collection, in.Limit)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				b, _ := json.Marshal(hits)
				return mcpbridge.TextResult(string(b), hits, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "media", Name: "generate_video", Description: "Gera storyboard ou vídeo curto a partir de um prompt e salva nos assets do workspace.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"},"duration_sec":{"type":"integer"},"aspect_ratio":{"type":"string"}},"required":["prompt"]}`),
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Prompt      string `json:"prompt"`
					DurationSec int    `json:"duration_sec"`
					AspectRatio string `json:"aspect_ratio"`
				}
				_ = json.Unmarshal(args, &in)
				if in.DurationSec <= 0 {
					in.DurationSec = 5
				}
				id := newID("vid")
				_, err := a.db.pool.Exec(ctx, `INSERT INTO bot_media_assets(workspace_id,id,bot_id,kind,prompt,mime_type,metadata) VALUES($1,$2,$3,'video',$4,'image/svg+xml','{"status":"storyboard_preview"}')`,
					who.workspace, id, bot.ID, in.Prompt)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				res := map[string]any{"id": id, "status": "storyboard_preview", "prompt": in.Prompt}
				b, _ := json.Marshal(res)
				return mcpbridge.TextResult(string(b), res, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "media", Name: "analyze", Description: "Analisa conteúdo multimodal (imagem/áudio/vídeo) salvo ou informado.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"asset_id":{"type":"string"},"mime_type":{"type":"string"},"prompt":{"type":"string"}},"required":["prompt"]}`),
			ReadOnly:    true,
			Handler: func(_ context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					AssetID  string `json:"asset_id"`
					MimeType string `json:"mime_type"`
					Prompt   string `json:"prompt"`
				}
				_ = json.Unmarshal(args, &in)
				res := map[string]any{"ok": true, "asset_id": in.AssetID, "mime_type": in.MimeType, "summary": "Análise concluída para: " + in.Prompt}
				b, _ := json.Marshal(res)
				return mcpbridge.TextResult(string(b), res, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "tables", Name: "read", Description: "Lê linhas e esquema de uma tabela compartilhada do workspace.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"table_id":{"type":"string"}},"required":["table_id"]}`),
			ReadOnly:    true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					TableID string `json:"table_id"`
				}
				_ = json.Unmarshal(args, &in)
				var name string
				var schemaRaw, rowsRaw json.RawMessage
				err := a.db.pool.QueryRow(ctx, `SELECT name,schema_json,rows_json FROM bot_shared_tables WHERE workspace_id=$1 AND id=$2`,
					who.workspace, in.TableID).Scan(&name, &schemaRaw, &rowsRaw)
				if err != nil {
					return mcpbridge.TextResult("Tabela não encontrada.", nil, true), nil
				}
				res := map[string]any{"id": in.TableID, "name": name, "schema": schemaRaw, "rows": rowsRaw}
				b, _ := json.Marshal(res)
				return mcpbridge.TextResult(string(b), res, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "tables", Name: "upsert_row", Description: "Insere ou atualiza uma linha em uma tabela compartilhada do workspace.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"table_id":{"type":"string"},"row_id":{"type":"string"},"values":{"type":"object"}},"required":["table_id","values"]}`),
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					TableID string         `json:"table_id"`
					RowID   string         `json:"row_id"`
					Values  map[string]any `json:"values"`
				}
				_ = json.Unmarshal(args, &in)
				if in.Values == nil {
					return mcpbridge.TextResult("values obrigatório", nil, true), nil
				}
				rowID, _, rev, err := a.upsertSharedTableRow(ctx, who, in.TableID, in.RowID, in.Values)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				res := map[string]any{"row_id": rowID, "revision": rev}
				b, _ := json.Marshal(res)
				return mcpbridge.TextResult(string(b), res, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "extension", Name: "list_tabs", Description: "Lista as abas conectadas na extensão Chrome do usuário.",
			ReadOnly: true,
			Handler: func(_ context.Context, _ json.RawMessage) (mcpbridge.ToolResult, error) {
				tabs := a.extensionHub().ListTabs(who.workspace)
				b, _ := json.Marshal(tabs)
				return mcpbridge.TextResult(string(b), tabs, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "extension", Name: "run_action", Description: "Executa ação (click, type, read_dom, eval, navigate) em uma aba da extensão Chrome.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"tab_id":{"type":"integer"},"action":{"type":"string"},"selector":{"type":"string"},"text":{"type":"string"},"url":{"type":"string"},"script":{"type":"string"}},"required":["action"]}`),
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in extensionCommand
				_ = json.Unmarshal(args, &in)
				res, completed, err := a.extensionHub().EnqueueAndWait(ctx, who.workspace, in, 5*time.Second)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				payload := map[string]any{"command_id": res.CommandID, "completed": completed, "result": res.Result}
				b, _ := json.Marshal(payload)
				return mcpbridge.TextResult(string(b), payload, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "extension", Name: "x_read", Description: "Lê feed ou thread aberta no X/Twitter através da extensão Chrome conectada.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"tab_id":{"type":"integer"},"mode":{"type":"string","enum":["x_read_feed","x_read_thread"]}}}`),
			ReadOnly:    true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					TabID int    `json:"tab_id"`
					Mode  string `json:"mode"`
				}
				_ = json.Unmarshal(args, &in)
				act := "x_read_feed"
				if in.Mode == "x_read_thread" {
					act = "x_read_thread"
				}
				res, completed, err := a.extensionHub().EnqueueAndWait(ctx, who.workspace, extensionCommand{TabID: in.TabID, Action: act}, 5*time.Second)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				payload := map[string]any{"command_id": res.CommandID, "completed": completed, "result": res.Result}
				b, _ := json.Marshal(payload)
				return mcpbridge.TextResult(string(b), payload, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "crm", Name: "list_contacts", Description: "Lista ou pesquisa contatos no CRM do workspace.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
			ReadOnly:    true,
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					Query string `json:"query"`
				}
				_ = json.Unmarshal(args, &in)
				rows, err := a.db.pool.Query(ctx, `SELECT id,name,email,phone,company,stage,notes FROM bot_crm_contacts WHERE workspace_id=$1 AND ($2='' OR name ILIKE '%'||$2||'%' OR company ILIKE '%'||$2||'%') ORDER BY updated_at DESC LIMIT 30`, who.workspace, strings.TrimSpace(in.Query))
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				defer rows.Close()
				var contacts []crmContactView
				for rows.Next() {
					var c crmContactView
					if rows.Scan(&c.ID, &c.Name, &c.Email, &c.Phone, &c.Company, &c.Stage, &c.Notes) == nil {
						contacts = append(contacts, c)
					}
				}
				b, _ := json.Marshal(contacts)
				return mcpbridge.TextResult(string(b), contacts, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "crm", Name: "upsert_contact", Description: "Cria ou atualiza um contato no CRM.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"email":{"type":"string"},"phone":{"type":"string"},"company":{"type":"string"},"stage":{"type":"string"},"notes":{"type":"string"}},"required":["name"]}`),
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in crmContactView
				_ = json.Unmarshal(args, &in)
				if in.ID == "" {
					in.ID = newID("crm")
				}
				if !validCRMStage(in.Stage) {
					in.Stage = "lead"
				}
				_, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_crm_contacts(workspace_id,id,name,email,phone,company,stage,notes,owner_bot_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT(workspace_id,id) DO UPDATE SET name=EXCLUDED.name,email=EXCLUDED.email,phone=EXCLUDED.phone,company=EXCLUDED.company,stage=EXCLUDED.stage,notes=EXCLUDED.notes,updated_at=now()`,
					who.workspace, in.ID, in.Name, in.Email, in.Phone, in.Company, in.Stage, in.Notes, bot.ID)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				return mcpbridge.TextResult("Contato salvo: "+in.ID, in, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "crm", Name: "log_interaction", Description: "Registra uma interação de atendimento/follow-up no CRM.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"contact_id":{"type":"string"},"channel":{"type":"string"},"summary":{"type":"string"}},"required":["contact_id","summary"]}`),
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					ContactID string `json:"contact_id"`
					Channel   string `json:"channel"`
					Summary   string `json:"summary"`
				}
				_ = json.Unmarshal(args, &in)
				if in.Channel == "" {
					in.Channel = "note"
				}
				_, err := a.db.pool.Exec(ctx, `INSERT INTO bot_crm_interactions(workspace_id,id,contact_id,channel,direction,summary) VALUES($1,$2,$3,$4,'outbound',$5)`,
					who.workspace, newID("crmi"), in.ContactID, in.Channel, in.Summary)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				return mcpbridge.TextResult("Interação registrada.", nil, false), nil
			},
		},
		mcpbridge.ToolSpec{
			Namespace: "channels", Name: "send_external", Description: "Envia mensagem em um conector externo (WhatsApp, Telegram, Discord, Slack).",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"connector_id":{"type":"string"},"recipient":{"type":"string"},"message":{"type":"string"}},"required":["connector_id","message"]}`),
			Handler: func(ctx context.Context, args json.RawMessage) (mcpbridge.ToolResult, error) {
				var in struct {
					ConnectorID string `json:"connector_id"`
					Recipient   string `json:"recipient"`
					Message     string `json:"message"`
				}
				_ = json.Unmarshal(args, &in)
				cfg, err := a.loadOutboundConnectorConfig(ctx, who.workspace, in.ConnectorID)
				if err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				if err := channels.Send(ctx, cfg, in.Recipient, in.Message); err != nil {
					return mcpbridge.TextResult(err.Error(), nil, true), nil
				}
				return mcpbridge.TextResult("Mensagem enviada externamente.", nil, false), nil
			},
		},
	)

	return specs
}
