package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The reserved coordinator acts with the current owner's delegated authority.
// The model cannot supply an owner ID, session, endpoint or credential here.
func (a *application) coordinatorOwner(ctx context.Context, t task) (actor, error) {
	if t.BotID != "ciatto" || t.Callback || t.ID == "" {
		return actor{}, errActionDenied
	}
	var stored task
	stored.ID, stored.Workspace = t.ID, t.Workspace
	var active bool
	err := a.db.pool.QueryRow(ctx, `SELECT session_id,bot_id,
 status='running' AND revision=$3 AND lease_until>now() AND NOT is_callback
 AND EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id='ciatto' AND status='active')
FROM bot_tasks WHERE workspace_id=$1 AND id=$2`, t.Workspace, t.ID, t.Revision).
		Scan(&stored.Session, &stored.BotID, &active)
	if err != nil || !active || stored.BotID != "ciatto" {
		return actor{}, errActionDenied
	}
	who, err := a.actorForTaskSession(ctx, stored)
	if err != nil || who.workspace != t.Workspace || who.role != "owner" {
		return actor{}, errActionDenied
	}
	return who, nil
}

func (a *application) checkCoordinatorOwnerTx(ctx context.Context, tx pgx.Tx, who actor, t task) error {
	if who.workspace != t.Workspace || who.role != "owner" {
		return errActionDenied
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT status='running' AND revision=$3 AND lease_until>now() AND NOT is_callback AND bot_id='ciatto' AND EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id='ciatto' AND status='active')
FROM bot_tasks WHERE workspace_id=$1 AND id=$2 FOR SHARE`, t.Workspace, t.ID, t.Revision).Scan(&active); err != nil || !active {
		return errActionDenied
	}
	var role string
	if err := tx.QueryRow(ctx, `SELECT role FROM bot_workspace_members WHERE workspace_id=$1 AND subject=$2 AND issuer=$3 AND status='active' FOR SHARE`,
		who.workspace, who.subject, a.cfg.coreIssuer).Scan(&role); err != nil || role != "owner" {
		return errActionDenied
	}
	return nil
}

func coordinatorAdminCatalog() string {
	return `
ADMINISTRAÇÃO DO COORDENADOR: você tem acesso a todas as ferramentas anunciadas pelos plugins conectados e habilitados quando trabalha para o dono deste workspace. Esse acesso não amplia os privilégios do provedor, não revela credenciais e respeita políticas deny/confirm do dono. Outros bots recebem somente ferramentas explicitamente concedidas.
- Manutenção: para preferência de revisão de memória (0 a 200 turnos) e cota de referência de armazenamento (128 a 102400 MiB), use {"action":"update_workspace_maintenance","arguments":{"memory_review_interval":60}} e envie somente os campos solicitados. Não há certificação do agendamento automático da revisão; a cota é usada somente em relatórios de ocupação. Retenção de dados continua no painel.\n- Modelo padrão: somente com pedido do proprietário use {"action":"update_workspace_default_model","arguments":{"provider_id":"codex","model_id":"MODELO_EXATO"}}. Exige sessão CLI autenticada e modelo listado na sessão atual; não altera os agentes existentes.\n- Preferências gerais: inspect_workspace informa as preferências efetivas e se existe configuração persistida. Para alterar apenas tema e idioma a pedido do proprietário, use {"action":"update_workspace_appearance","arguments":{"theme":"dark","locale":"pt-BR"}}. Envie somente os campos solicitados. Outros ajustes gerais continuam na interface Configurações. Não afirme alterações sem recibo.
- Inventariar recursos, permissões e catálogo: {"action":"inspect_workspace","plugin_id":"opcional: id real","offset":0}. Sem plugin_id retorna contagens completas e páginas de até 10 bots, grupos, plugins e políticas; avance por next_offset enquanto has_more=true. Com plugin_id pagina ferramentas de 40 em 40. Para comprovar as permissões de um bot específico, use target com seu id real ou @nickname, sem plugin_id; retorna contagens completas de concessões e ferramentas anunciadas, estado e grupos. Políticas allow/confirm/deny controlam aprovação, não concedem acesso a plugins. Se um especialista tem zero concessões, uma política global allow não lhe dá acesso; não altere políticas globais para revogar uma concessão inexistente.
- Diagnosticar uma tarefa real deste workspace: {"action":"inspect_task","target":"task_id real","offset":0}. Retorna estado, responsável, vínculo com a cadeia e receipts paginados com horário de execução e origem nativa/externa. Novas leituras Coolify podem conter read_observation com commits, estado e datas preservados pelo servidor, mesmo que o resumo/handoff esteja abreviado. Use o task_id real do worker e a paginação para recuperar esses fatos antes de pedir que repita consultas; complete_selected_records_via_inspect_task indica essa disponibilidade. São campos selecionados da resposta observada, não relatório privado nem prova do commit em execução. Dados antigos sem esse campo continuam incompletos. Não revela sessões, argumentos ou memória privada; avance por next_offset enquanto has_more=true.
- Excluir de forma recuperável um bot ou grupo: {"action":"delete_bot|delete_group","target":"id real ou @nickname para bot","expected_revision":1}. Consulte a revisão atual primeiro. Bots/equipes saem do workspace operacional sem apagar histórico. O coordenador ciatto nunca pode excluir a si mesmo. Exclusão de bot pausa o bot, remove concessões e arquiva rotinas; equipes que ficarem vazias são arquivadas. Reorganize setores com equipes vinculadas antes de excluir o setor/último membro.
- Inspecionar excluídos e restaurar: {"action":"inspect_archived","offset":0}; depois {"action":"restore_bot|restore_group","target":"id real","expected_revision":2}. Bots restaurados retornam pausados, sem reativação automática de ferramentas/rotinas. Restaure membros/setores antes dos grupos dependentes. Não exclua recursos como teste sem escopo explícito de laboratório/fixture.
- Conceder/revogar/substituir permissões: {"action":"set_plugin_permissions","plugin_id":"id real","target":"self ou @nickname ou id real","permission_operation":"grant|revoke|replace","tools":["nome exato"],"all_tools":false}. all_tools=true seleciona todas as ferramentas atuais desse plugin. Preserve concessões dos outros bots.
- Atualizar catálogo de uma conexão existente: {"action":"refresh_plugin","plugin_id":"id real"}. Usa a credencial já autorizada, sem criar conexão nem ampliar escopos no provedor.
- Conectar um MCP público ou iniciar OAuth: {"action":"connect_plugin","connection":{"name":"Nome real","endpoint":"https://host/mcp","auth_type":"none|oauth","scope":"somente escopos necessários"}}. Reutilize conexões existentes. OAuth retorna um link de consentimento do provedor; não afirme conexão concluída enquanto faltar esse consentimento. Nunca solicite ou invente credenciais.
- Importar uma habilidade: {"action":"import_skill","skill_import":{"bot_id":"self|workspace|id real","url":"https://fonte-publica/SKILL.md"}}. Pode enviar skill_md no lugar de url. A fonte precisa ser identificada; código e scripts externos não são executados. A importação conserva origem e confiança community, sem conceder ferramentas.
- Consultar limites e datas de renovação do Ciatto AI: {"action":"inspect_ai_quota"}. A cota pertence ao aplicativo de serviço, não é saldo OpenAI nem consumo exclusivo deste workspace. A consulta não altera limites nem concede analytics.
- Consultar modelos efetivamente disponíveis no Ciatto AI: {"action":"inspect_models"}. O catálogo vem do gateway autenticado, não da memória. Para candidatos descobertos na OpenAI, ainda não promovidos: {"action":"inspect_models","catalog":"discovered","offset":0}. Paginação em ambos os catálogos usa next_offset enquanto has_more=true; candidato não comprova inferência, preço ou qualidade.
Use ações nativas para administrar bots, setores, equipes, rotinas, memórias, skills e políticas. Para delegar, conceda as ferramentas necessárias antes; confira o manifesto atualizado. Reutilize os recursos existentes, valide o efeito e evolua com as lições. Criar equipes e conceder ferramentas não autoriza campanhas, gastos, publicações ou implantação sem a política correspondente. Uma política allow não remove deny/confirm explícitos do dono.`
}

func coordinatorAdminAction(name string) bool {
	return name == "update_workspace_appearance" || name == "update_workspace_default_model" || name == "update_workspace_maintenance" || name == "inspect_ai_quota" || name == "delete_bot" || name == "restore_bot" || name == "delete_group" || name == "restore_group" || name == "inspect_archived" || name == "inspect_task" || name == "connect_plugin" || name == "import_skill" || name == "inspect_models" || name == "inspect_workspace" || name == "set_plugin_permissions" || name == "refresh_plugin" || name == "set_policy"
}

func teamContextChanged(name string) bool {
	switch name {
	case "delete_bot", "restore_bot", "delete_group", "restore_group", "connect_plugin", "import_skill", "create_bot", "update_bot", "create_group", "update_group", "set_plugin_permissions", "refresh_plugin", "set_policy":
		return true
	}
	return false
}

// This view is selected only for an owner task. Execution separately validates
// the durable task session and current membership before using this authority.
func (a *application) taskToolViews(ctx context.Context, ws, botID string, who actor) ([]pluginToolView, error) {
	if botID != "ciatto" || who.workspace != ws || who.role != "owner" {
		return a.grantedToolViews(ctx, ws, botID)
	}
	plugins, err := a.plugins(ctx, ws)
	if err != nil {
		return nil, err
	}
	out := builtinToolViews()
	for _, p := range plugins {
		if !p.Enabled {
			continue
		}
		for _, tool := range p.Tools {
			if !safeMCPIdentifier(tool.Name, 128) {
				continue
			}
			out = append(out, pluginToolView{PluginID: p.ID, PluginName: p.Name, Tool: tool.Name, Description: tool.Description, InputSchema: tool.Schema, ReadOnly: tool.Annotations.ReadOnlyHint})
		}
	}
	return out, nil
}

func (a *application) inspectCoordinatorWorkspace(ctx context.Context, t task, act action) (any, error) {
	if _, err := a.coordinatorOwner(ctx, t); err != nil {
		return nil, err
	}
	plugins, err := a.plugins(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(act.Target) != "" {
		if act.PluginID != "" {
			return nil, errInvalid
		}
		return a.inspectCoordinatorBot(ctx, t, act, plugins)
	}
	if act.PluginID != "" {
		for _, p := range plugins {
			if p.ID != act.PluginID || !p.Enabled {
				continue
			}
			if act.Offset < 0 || act.Offset > len(p.Tools) {
				return nil, errInvalid
			}
			end := min(act.Offset+40, len(p.Tools))
			pageGrants := map[string][]string{}
			pageTools := map[string]bool{}
			for _, tool := range p.Tools[act.Offset:end] {
				pageTools[tool.Name] = true
			}
			for bot, names := range p.Grants {
				for _, name := range names {
					if pageTools[name] {
						pageGrants[bot] = append(pageGrants[bot], name)
					}
				}
			}
			return map[string]any{"plugin_id": p.ID, "tools": p.Tools[act.Offset:end], "grants": pageGrants, "total": len(p.Tools), "next_offset": end, "has_more": end < len(p.Tools)}, nil
		}
		return nil, errInvalid
	}
	bots, err := a.bots(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}

	groups, err := a.groups(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}
	policies, err := a.policies(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}
	teams, sectors := 0, 0
	for i := range groups {
		groups[i].Context = ""
		if groups[i].Kind == "sector" {
			sectors++
		} else {
			teams++
		}
	}
	settings, persisted, err := a.readWorkspaceSettings(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}
	// Keep the overview bounded before it reaches the receipt size limit. Counts
	// cover the whole workspace, while rows are paginated independently of tools.
	largest := max(len(bots), len(groups), len(plugins), len(policies))
	if act.Offset < 0 || act.Offset > largest {
		return nil, errInvalid
	}
	end := min(act.Offset+10, largest)
	botRows := []map[string]any{}
	for _, b := range bots[min(act.Offset, len(bots)):min(end, len(bots))] {
		botRows = append(botRows, map[string]any{"id": b.ID, "name": b.Name, "nickname": b.Nickname, "role": b.Role, "status": b.Status, "revision": b.Revision, "plugin_access": coordinatorBotPluginAccess(b.ID, plugins)})
	}
	summaries := []map[string]any{}
	for _, p := range plugins[min(act.Offset, len(plugins)):min(end, len(plugins))] {
		grants := 0
		for _, names := range p.Grants {
			grants += len(names)
		}
		summaries = append(summaries, map[string]any{"id": p.ID, "name": p.Name, "enabled": p.Enabled, "tool_count": len(p.Tools), "explicit_grant_count": grants})
	}
	return map[string]any{
		"source": "workspace_database", "workspace_id": t.Workspace, "observed_at": time.Now().UTC().Format(time.RFC3339),
		"counts": map[string]int{"bots": len(bots), "teams": teams, "sectors": sectors, "plugins": len(plugins), "policies": len(policies)}, "counts_complete": true,
		"bots": botRows, "groups": groups[min(act.Offset, len(groups)):min(end, len(groups))], "plugins": summaries, "policies": policies[min(act.Offset, len(policies)):min(end, len(policies))],
		"offset": act.Offset, "next_offset": end, "has_more": end < largest, "coordinator": "ciatto", "access": "workspace_admin_for_owner",
		"preferences": coordinatorPreferenceOverview(settings, persisted),
		"features":    []string{"bots", "sectors", "teams", "plugin_permissions", "policies", "delegation", "schedules", "memory", "skills", "workspace_appearance", "workspace_maintenance", "workspace_default_model", "after_action_reviews", "native_tools"},
	}, nil
}

// Explicit projection: do not expose local paths, arbitrary theme JSON,
// account identifiers or authentication material in the inventory.
func coordinatorPreferenceOverview(s workspaceSettings, persisted bool) map[string]any {
	return map[string]any{
		"persisted":               persisted,
		"locale":                  s.Locale,
		"theme":                   s.Theme,
		"autonomy_default":        s.AutonomyDefault,
		"memory_review_interval":  s.MemoryReviewInterval,
		"storage_quota_mb":        s.StorageQuotaMB,
		"retention_days":          s.RetentionDays,
		"default_provider_id":     s.DefaultProviderID,
		"default_model_id":        s.DefaultModelID,
		"configuration_interface": "settings",
		"general_preferences_write_available_in_chat": false,
		"appearance_write_fields":                     []string{"theme", "locale"},
		"maintenance_write_fields":                    []string{"memory_review_interval", "storage_quota_mb"},
		"memory_review_unit":                          "turns",
		"memory_review_execution":                     "not_certified",
		"storage_quota_enforcement":                   "reporting_only",
		"default_model_change_requires":               "authenticated_runtime_catalog",
	}
}

func (a *application) setCoordinatorPluginPermissions(ctx context.Context, t task, act action) (any, error) {
	who, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return nil, err
	}
	bots, err := a.bots(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}
	target, err := resolveBotTargetV2(act.Target, bots, "ciatto")
	if err != nil {
		return nil, err
	}
	if act.PermissionOperation != "grant" && act.PermissionOperation != "revoke" && act.PermissionOperation != "replace" {
		return nil, errInvalid
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var rawTools, rawGrants []byte
	if err = tx.QueryRow(ctx, "SELECT tools,grants FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true FOR UPDATE", t.Workspace, act.PluginID).Scan(&rawTools, &rawGrants); err != nil {
		return nil, errInvalid
	}
	if err = a.checkCoordinatorOwnerTx(ctx, tx, who, t); err != nil {
		return nil, err
	}
	var tools []PluginTool
	var grants map[string][]string
	if json.Unmarshal(rawTools, &tools) != nil || json.Unmarshal(rawGrants, &grants) != nil {
		return nil, errInvalid
	}
	if grants == nil {
		grants = map[string][]string{}
	}
	names := act.Tools
	if act.AllTools {
		names = []string{}
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
	}
	validated, err := filterPluginGrants(map[string][]string{target.ID: names}, tools, bots)
	if err != nil {
		return nil, err
	}
	selected := map[string]bool{}
	if act.PermissionOperation != "replace" {
		for _, name := range grants[target.ID] {
			selected[name] = true
		}
	}
	for _, name := range validated[target.ID] {
		if act.PermissionOperation == "revoke" {
			delete(selected, name)
		} else {
			selected[name] = true
		}
	}
	updated := []string{}
	for name := range selected {
		updated = append(updated, name)
	}
	sort.Strings(updated)
	grants[target.ID] = updated
	raw, _ := json.Marshal(grants)
	if _, err = tx.Exec(ctx, "UPDATE bot_plugins SET grants=$3 WHERE workspace_id=$1 AND id=$2", t.Workspace, act.PluginID, raw); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugin.permissions.updated',$3),($1,'ciatto','coordinator.admin',$4)", t.Workspace, who.subject, act.PluginID, t.ID); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"plugin_id": act.PluginID, "bot_id": target.ID, "tools": updated, "operation": act.PermissionOperation}, nil
}

func (a *application) refreshCoordinatorPlugin(ctx context.Context, t task, pluginID string) (any, error) {
	return a.refreshCoordinatorPluginWithClient(ctx, t, pluginID, safeHTTP())
}

func (a *application) refreshCoordinatorPluginWithClient(ctx context.Context, t task, pluginID string, httpClient *http.Client) (any, error) {
	who, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return nil, err
	}
	var endpoint, authType string
	var sealed, oldTools []byte
	if err = a.db.pool.QueryRow(ctx, "SELECT endpoint,auth_type,credential,tools FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", t.Workspace, pluginID).Scan(&endpoint, &authType, &sealed, &oldTools); err != nil {
		return nil, errInvalid
	}
	if _, err = validateEndpoint(endpoint); err != nil {
		return nil, err
	}
	token, current, err := a.pluginBearerToken(ctx, t.Workspace, pluginID, authType, sealed)
	if err != nil {
		return nil, err
	}
	client := &mcpClient{endpoint: endpoint, token: token, http: httpClient}
	if err = client.initialize(ctx); err != nil {
		return nil, errors.New("não foi possível atualizar o catálogo do plugin")
	}
	raw, err := client.request(ctx, "tools/list", map[string]any{}, false)
	if err != nil {
		return nil, errors.New("não foi possível consultar as ferramentas do plugin")
	}
	tools, err := parsePluginToolCatalog(raw)
	if err != nil {
		return nil, err
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var rawGrants []byte
	if err = tx.QueryRow(ctx, "SELECT grants FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true AND endpoint=$3 AND credential=$4 AND tools=$5::jsonb FOR UPDATE", t.Workspace, pluginID, endpoint, current, oldTools).Scan(&rawGrants); err != nil {
		return nil, errConflict
	}
	if err = a.checkCoordinatorOwnerTx(ctx, tx, who, t); err != nil {
		return nil, err
	}
	var grants map[string][]string
	if json.Unmarshal(rawGrants, &grants) != nil {
		return nil, errInvalid
	}
	valid := map[string]bool{}
	for _, tool := range tools {
		valid[tool.Name] = true
	}
	for bot, names := range grants {
		kept := []string{}
		for _, name := range names {
			if valid[name] {
				kept = append(kept, name)
			}
		}
		grants[bot] = kept
	}
	catalog, _ := json.Marshal(tools)
	permissions, _ := json.Marshal(grants)
	if _, err = tx.Exec(ctx, "UPDATE bot_plugins SET tools=$3,grants=$4 WHERE workspace_id=$1 AND id=$2", t.Workspace, pluginID, catalog, permissions); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugin.catalog.refreshed',$3)", t.Workspace, who.subject, pluginID); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"plugin_id": pluginID, "tools": len(tools), "refreshed": true}, nil
}

func (a *application) saveCoordinatorPolicy(ctx context.Context, t task, p ActionPolicy) (ActionPolicy, error) {
	who, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return p, err
	}
	p.BotID = strings.TrimSpace(p.BotID)
	return a.savePolicyWithAdmission(ctx, who, p, "ciatto", &t)
}

// Counts describe the connected-plugin manifest, not permission to execute a
// particular action. Owner policies and provider authorization still apply.
func coordinatorBotPluginAccess(botID string, plugins []Plugin) map[string]any {
	explicit, announced, checked := 0, 0, 0
	for _, p := range plugins {
		checked++
		grants := map[string]bool{}
		for _, name := range p.Grants[botID] {
			grants[name] = true
		}
		explicit += len(grants)
		if !p.Enabled {
			continue
		}
		available := map[string]bool{}
		for _, tool := range p.Tools {
			if safeMCPIdentifier(tool.Name, 128) && (botID == "ciatto" || grants[tool.Name]) {
				available[tool.Name] = true
			}
		}
		announced += len(available)
	}
	return map[string]any{
		"explicit_connected_tool_grant_count": explicit,
		"announced_connected_tool_count":      announced,
		"connected_plugins_checked":           checked, "counts_complete": true,
		"policies_grant_tools": false, "owner_coordinator_access": botID == "ciatto",
		"coordinator_access_requires_current_owner_task": true,
		"native_tools_separate":                          true, "native_tool_count": len(builtinToolViews()),
		"execution_still_subject_to_policies_and_provider_authorization": true,
	}
}

func (a *application) inspectCoordinatorBot(ctx context.Context, t task, act action, plugins []Plugin) (any, error) {
	bots, err := a.bots(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}
	bot, err := resolveBotTargetV2(act.Target, bots, "ciatto")
	if err != nil {
		return nil, err
	}
	groups, err := a.groups(ctx, t.Workspace)
	if err != nil {
		return nil, err
	}
	memberships := []map[string]any{}
	for _, group := range groups {
		for _, member := range group.Members {
			if member == bot.ID {
				memberships = append(memberships, map[string]any{"id": group.ID, "name": group.Name, "kind": group.Kind, "revision": group.Revision})
				break
			}
		}
	}
	if act.Offset < 0 || act.Offset > len(memberships) {
		return nil, errInvalid
	}
	end := min(act.Offset+10, len(memberships))
	return map[string]any{
		"source": "workspace_database", "observed_at": time.Now().UTC().Format(time.RFC3339),
		"bot":              map[string]any{"id": bot.ID, "name": bot.Name, "nickname": bot.Nickname, "role": bot.Role, "status": bot.Status, "revision": bot.Revision, "can_run_tasks": bot.Status == "active"},
		"plugin_access":    coordinatorBotPluginAccess(bot.ID, plugins),
		"membership_count": len(memberships), "memberships": memberships[act.Offset:end],
		"offset": act.Offset, "next_offset": end, "has_more": end < len(memberships),
	}, nil
}
