package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func coordinatorFixture(t *testing.T) (tenancyFixture, Bot, task) {
	t.Helper()
	f := newTenancyFixture(t)
	ctx := context.Background()
	if _, err := f.a.db.pool.Exec(ctx, `INSERT INTO bots(workspace_id,id,name,nickname,role,instructions) VALUES($1,'ciatto','Ciatto','ciatto','Coordenador','Coordene o workspace')`, f.ws); err != nil {
		t.Fatal(err)
	}
	bots, err := f.a.bots(ctx, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	var coordinator Bot
	for _, b := range bots {
		if b.ID == "ciatto" {
			coordinator = b
		}
	}
	ids, err := f.a.enqueue(ctx, f.owner, "ciatto", "/goal Organize setores, equipes e permissões de ferramentas", "", []Bot{coordinator}, newID("request"), "", 0, false)
	if err != nil || len(ids) != 1 {
		t.Fatalf("enqueue: %v %v", ids, err)
	}
	tk, ok, err := f.a.claimWorkspaceTask(ctx, f.ws)
	if err != nil || !ok || tk.ID != ids[0] {
		t.Fatalf("claim: %v %v", ok, err)
	}
	return f, coordinator, tk
}

func coordinatorPlugin(t *testing.T, f tenancyFixture) string {
	t.Helper()
	id := newID("plugin")
	_, err := f.a.db.pool.Exec(context.Background(), `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants) VALUES($1,$2,'Business tools','https://example.com/mcp','none',''::bytea,'[{"name":"read","inputSchema":{"type":"object"}},{"name":"write","inputSchema":{"type":"object"}}]'::jsonb,'{}'::jsonb)`, f.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := f.a.db.seal("", f.ws+":"+id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(context.Background(), "UPDATE bot_plugins SET credential=$3 WHERE workspace_id=$1 AND id=$2", f.ws, id, sealed); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCoordinatorAdminOwnerAuthorityAndPolicyAttribution(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	act := action{Action: "set_plugin_permissions", PluginID: plugin, Target: f.bot.ID, PermissionOperation: "grant", Tools: []string{"read"}}
	if _, err := f.a.performActionV2(ctx, f.owner, tk, bot, act, 0); err != nil {
		t.Fatal(err)
	}
	act.Target = "self"
	act.AllTools = true
	if _, err := f.a.performActionV2(ctx, f.owner, tk, bot, act, 1); err != nil {
		t.Fatal(err)
	}
	var grants map[string][]string
	var raw []byte
	if err := f.a.db.pool.QueryRow(ctx, "SELECT grants FROM bot_plugins WHERE workspace_id=$1 AND id=$2", f.ws, plugin).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &grants) != nil || len(grants[f.bot.ID]) != 1 || len(grants["ciatto"]) != 2 {
		t.Fatalf("grants=%s", raw)
	}
	result, err := f.a.performActionV2(ctx, f.owner, tk, bot, action{Action: "set_policy", Policy: ActionPolicy{BotID: "self", Action: "plugin", PluginID: plugin, Tool: "read", Mode: "allow"}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	policy := result.(ActionPolicy)
	if policy.CreatedBy != f.owner.subject || policy.BotID != "ciatto" {
		t.Fatalf("policy=%+v", policy)
	}
	if _, err = f.a.savePolicy(ctx, f.owner, ActionPolicy{Action: "plugin", PluginID: plugin, Mode: "confirm"}, "ciatto"); err != nil {
		t.Fatal(err)
	}
	mode, err := f.a.actionPolicy(ctx, f.ws, "ciatto", action{Action: "plugin", PluginID: plugin, Tool: "read"})
	if err != nil || mode != "confirm" {
		t.Fatalf("coordinator weakened owner policy: %s %v", mode, err)
	}
	if _, err = f.a.inspectCoordinatorWorkspace(ctx, tk, action{PluginID: plugin, Offset: -1}); !errors.Is(err, errInvalid) {
		t.Fatalf("negative page: %v", err)
	}
	inventory, err := f.a.inspectCoordinatorWorkspace(ctx, tk, action{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(inventory)
	if strings.Contains(string(data), "owner-private") || strings.Contains(string(data), "credential") || strings.Contains(string(data), "https://example.com") {
		t.Fatalf("inventory leaked private data: %s", data)
	}
}

func TestCoordinatorAdminRejectsSpoofedStaleMemberAndCallbackAuthority(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	spoof := f.bot
	spoof.Nickname = "ciatto"
	resolved, resolveErr := resolveBotTargetV2("self", []Bot{spoof, bot}, "ciatto")
	if resolveErr != nil || resolved.ID != "ciatto" {
		t.Fatalf("nickname intercepted self permission: %+v %v", resolved, resolveErr)
	}
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	act := action{Action: "set_plugin_permissions", PluginID: plugin, Target: f.bot.ID, PermissionOperation: "grant", AllTools: true}
	for name, mutate := range map[string]func(task) task{
		"specialist":        func(t task) task { t.BotID = f.bot.ID; return t },
		"stale revision":    func(t task) task { t.Revision++; return t },
		"callback":          func(t task) task { t.Callback = true; return t },
		"foreign workspace": func(t task) task { t.Workspace = newID("ws"); return t },
		"fabricated task":   func(t task) task { t.ID = newID("task"); return t },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := f.a.setCoordinatorPluginPermissions(ctx, mutate(tk), act); !errors.Is(err, errActionDenied) {
				t.Fatalf("authority accepted: %v", err)
			}
		})
	}
	mode, err := f.a.actionPolicy(ctx, f.ws, f.bot.ID, act)
	if err != nil || mode != "deny" {
		t.Fatalf("specialist admin policy: %s %v", mode, err)
	}
	// A valid coordinator task issued by a member must not inherit the owner's powers.
	memberSubject := newID("usr")
	if _, err = f.a.db.pool.Exec(ctx, `INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,added_by) VALUES($1,$2,$3,$4,'member',$5)`, f.ws, newID("member"), f.a.cfg.coreIssuer, memberSubject, f.owner.subject); err != nil {
		t.Fatal(err)
	}
	session, _ := f.login(t, memberSubject, nil)
	sealed, err := f.a.db.seal(session, f.ws+":"+tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET session_id=$3 WHERE workspace_id=$1 AND id=$2", f.ws, tk.ID, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.performActionV2(ctx, f.owner, tk, bot, act, 0); !errors.Is(err, errActionDenied) {
		t.Fatalf("model supplied owner bypassed persisted member session: %v", err)
	}
	ownerSealed, err := f.a.db.seal(f.owner.session, f.ws+":"+tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET session_id=$3,status='cancelled' WHERE workspace_id=$1 AND id=$2", f.ws, tk.ID, ownerSealed); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.performActionV2(ctx, f.owner, tk, bot, act, 1); !errors.Is(err, errActionDenied) {
		t.Fatalf("cancelled task accepted: %v", err)
	}
}

func TestCoordinatorPermissionChangesMergeConcurrentlyAndValidateCatalog(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, tool := range []string{"read", "write"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			_, err := f.a.setCoordinatorPluginPermissions(ctx, tk, action{PluginID: plugin, Target: f.bot.ID, PermissionOperation: "grant", Tools: []string{name}})
			errs <- err
		}(tool)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	tools, err := f.a.grantedToolViews(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range tools {
		if tool.PluginID == plugin {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("concurrent grant lost a tool: %v", tools)
	}
	for _, act := range []action{
		{PluginID: plugin, Target: f.bot.ID, PermissionOperation: "grant", Tools: []string{"invented"}},
		{PluginID: plugin, Target: "foreign-bot", PermissionOperation: "grant", AllTools: true},
		{PluginID: plugin, Target: f.bot.ID, PermissionOperation: "delete", AllTools: true},
	} {
		if _, err = f.a.setCoordinatorPluginPermissions(ctx, tk, act); err == nil {
			t.Fatalf("invalid grant accepted: %+v", act)
		}
	}
	if _, err = f.a.setCoordinatorPluginPermissions(ctx, tk, action{PluginID: plugin, Target: f.bot.ID, PermissionOperation: "revoke", Tools: []string{"read"}}); err != nil {
		t.Fatal(err)
	}
	tools, err = f.a.grantedToolViews(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.PluginID == plugin && tool.Tool == "read" {
			t.Fatal("revoke did not remove permission")
		}
	}
	if _, err = f.a.setCoordinatorPluginPermissions(ctx, tk, action{PluginID: plugin, Target: f.bot.ID, PermissionOperation: "replace", Tools: []string{}}); err != nil {
		t.Fatal(err)
	}
	tools, err = f.a.grantedToolViews(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.PluginID == plugin {
			t.Fatal("empty replace failed to revoke all")
		}
	}
}

type coordinatorTransport func(*http.Request) (*http.Response, error)

func (f coordinatorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func coordinatorMCP(t *testing.T, hook func(string)) *http.Client {
	t.Helper()
	return &http.Client{Transport: coordinatorTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if hook != nil {
			hook(req.Method)
		}
		result := `{}`
		if req.Method == "tools/list" {
			result = `{"tools":[{"name":"write","inputSchema":{"type":"object"}},{"name":"new_tool","inputSchema":{"type":"object"}}]}`
		}
		if req.Method == "tools/call" {
			result = `{"content":[{"type":"text","text":"verified"}]}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))}, nil
	})}
}

func TestCoordinatorAllToolsExecutionAndRefreshRevalidateBeforeEffects(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	tools, err := f.a.taskToolViews(ctx, f.ws, "ciatto", f.owner)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range tools {
		if tool.PluginID == plugin {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("coordinator catalog missing tools: %v", tools)
	}
	specialist, err := f.a.taskToolViews(ctx, f.ws, f.bot.ID, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range specialist {
		if tool.PluginID == plugin {
			t.Fatal("specialist inherited coordinator tools")
		}
	}
	calls := 0
	client := coordinatorMCP(t, func(method string) {
		if method == "tools/call" {
			calls++
		}
	})
	if _, err = f.a.callPluginWithClient(ctx, f.ws, "ciatto", plugin, "read", nil, &tk, client); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("coordinator could not call ungranted connected tool")
	}
	if _, err = f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, "read", nil, nil, client); err == nil {
		t.Fatal("specialist called ungranted tool")
	}
	if _, err = f.a.setCoordinatorPluginPermissions(ctx, tk, action{PluginID: plugin, Target: f.bot.ID, PermissionOperation: "grant", AllTools: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.refreshCoordinatorPluginWithClient(ctx, tk, plugin, client); err != nil {
		t.Fatal(err)
	}
	tools, err = f.a.taskToolViews(ctx, f.ws, "ciatto", f.owner)
	if err != nil {
		t.Fatal(err)
	}
	newTool := false
	for _, tool := range tools {
		if tool.PluginID == plugin && tool.Tool == "new_tool" {
			newTool = true
		}
	}
	if !newTool {
		t.Fatal("refreshed tools not available to coordinator")
	}
	specialist, err = f.a.grantedToolViews(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range specialist {
		if tool.PluginID == plugin && tool.Tool != "write" {
			t.Fatal("refresh granted new or removed tools to specialist")
		}
	}
	client = coordinatorMCP(t, func(method string) {
		if method == "server/discover" {
			if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled' WHERE workspace_id=$1 AND id=$2", f.ws, tk.ID); err != nil {
				t.Fatal(err)
			}
		}
		if method == "tools/call" {
			t.Fatal("external effect executed after task cancellation")
		}
	})
	if _, err = f.a.callPluginWithClient(ctx, f.ws, "ciatto", plugin, "write", nil, &tk, client); !errors.Is(err, errPluginNotExecuted) {
		t.Fatalf("revoked task call: %v", err)
	}
}

func TestSectorHierarchyPersistsAcrossLegacyUpdatesAndRejectsInvalidParents(t *testing.T) {
	f, _, _ := coordinatorFixture(t)
	ctx := context.Background()
	sector, err := f.a.saveGroup(ctx, f.owner, Group{Name: "Tecnologia", Kind: "sector", Members: []string{"ciatto"}})
	if err != nil {
		t.Fatal(err)
	}
	team, err := f.a.saveGroup(ctx, f.owner, Group{Name: "Engenharia", Kind: "team", ParentID: &sector.ID, Members: []string{f.bot.ID}})
	if err != nil {
		t.Fatal(err)
	}
	legacy := Group{ID: team.ID, Revision: team.Revision, Name: "Produto", Members: team.Members}
	team, err = f.a.saveGroup(ctx, f.owner, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if team.Kind != "team" || team.ParentID == nil || *team.ParentID != sector.ID {
		t.Fatalf("legacy update lost hierarchy: %+v", team)
	}
	groups, err := f.a.groups(ctx, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 || groups[1].ParentID == nil || *groups[1].ParentID != sector.ID {
		t.Fatalf("snapshot lost hierarchy: %+v", groups)
	}
	for _, parent := range []string{team.ID, newID("foreign-sector")} {
		if _, err = f.a.saveGroup(ctx, f.owner, Group{Name: "Bad parent", ParentID: &parent, Members: team.Members}); !errors.Is(err, errInvalid) {
			t.Fatalf("invalid parent accepted: %v", err)
		}
	}
	sector.Kind = "team"
	if _, err = f.a.saveGroup(ctx, f.owner, sector); !errors.Is(err, errInvalid) {
		t.Fatalf("parent sector converted with children: %v", err)
	}
	empty := ""
	team.ParentID = &empty
	if _, err = f.a.saveGroup(ctx, f.owner, team); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.saveGroup(ctx, f.owner, sector); err != nil {
		t.Fatalf("detached parent cannot be converted: %v", err)
	}
}

func TestCoordinatorPlannerRefreshesCapabilitiesAndDelegatesInSameTask(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	var plans atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			writeJSON(w, 200, map[string]any{"data": []any{}})
			return
		}
		if r.URL.Path == "/v1/generate/stream" {
			t.Error("pending handoff must not spend a final model call")
			http.Error(w, "unexpected inference", 500)
			return
		}
		var req struct {
			Input    string            `json:"input"`
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		output := `{}`
		switch req.Metadata["phase"] {
		case "plan":
			for _, marker := range []string{"server_execution_controls", "current_execution", "root_chain", "RECUPERAÇÃO DE LEITURAS"} {
				if !strings.Contains(req.Input, marker) {
					t.Errorf("planner missing current controls: %s", marker)
				}
			}

			switch plans.Add(1) {
			case 1:
				output = `{"action":"inspect_workspace"}`
			case 2:
				if !strings.Contains(req.Input, "ADMINISTRAÇÃO DO COORDENADOR") {
					t.Error("coordinator admin contract missing")
				}
				raw, _ := json.Marshal(action{Action: "set_plugin_permissions", PluginID: plugin, Target: f.bot.ID, PermissionOperation: "grant", Tools: []string{"read"}})
				output = string(raw)
			case 3:
				_, catalog, ok := strings.Cut(req.Input, "Manifesto atualizado da equipe: ")
				if !ok {
					t.Error("updated team manifest missing")
				}
				catalog, _, _ = strings.Cut(catalog, "\n")
				var manifests []capabilityManifest
				if err := json.Unmarshal([]byte(catalog), &manifests); err != nil {
					t.Error(err)
				}
				found := false
				for _, m := range manifests {
					if m.BotID == f.bot.ID && manifestHasTool(m, plugin, "read") {
						found = true
					}
				}
				if !found {
					t.Error("grant not visible to next planner step")
				}
				raw, _ := json.Marshal(action{Action: "delegate", Target: f.bot.ID, Task: "Consulte os registros usando a ferramenta read do plugin " + plugin + " e retorne a contagem verificada."})
				output = string(raw)
			default:
				output = `{"action":"respond"}`
			}
		case "context_update":
			t.Error("pending handoff must not summarize unfinished work")
		case "answer_readiness", "answer_readiness_retry":
			t.Error("pending delegation must yield without polling readiness")
			output = `{"ready":true,"reason":"consulta delegada com receipt","missing":"","next_step":""}`
		case "verify":
			t.Error("pending delegation has authoritative waiting state")
			output = `{"outcome":"waiting","summary":"Consulta delegada em andamento."}`
		case "brief":
			output = `{"objective":"Conceder acesso e delegar consulta","acceptance_criteria":["Permissão e delegação registradas"],"plan":["Conceder","Delegar"]}`
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"output": output}})
	}))
	defer gateway.Close()
	f.a.cfg.gatewayURL = gateway.URL
	verification, err := f.a.runTaskV2(ctx, tk)
	if err != nil {
		t.Fatal(err)
	}
	if plans.Load() < 4 || verification.Outcome != "waiting" {
		t.Fatalf("plans=%d verification=%+v", plans.Load(), verification)
	}
	var child int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2 AND sender_id='ciatto' AND bot_id=$3 AND status='queued'", f.ws, tk.RootID, f.bot.ID).Scan(&child); err != nil || child != 1 {
		t.Fatalf("delegated tasks=%d err=%v", child, err)
	}
}

func TestCoordinatorRefreshRejectsConnectionRevokedDuringDiscovery(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	client := coordinatorMCP(t, func(method string) {
		if method == "tools/list" {
			if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET enabled=false WHERE workspace_id=$1 AND id=$2", f.ws, plugin); err != nil {
				t.Fatal(err)
			}
		}
	})
	if _, err := f.a.refreshCoordinatorPluginWithClient(ctx, tk, plugin, client); !errors.Is(err, errConflict) {
		t.Fatalf("connection revoked during refresh: %v", err)
	}
	var newTool bool
	if err := f.a.db.pool.QueryRow(ctx, "SELECT tools @> '[{\"name\":\"new_tool\"}]'::jsonb FROM bot_plugins WHERE workspace_id=$1 AND id=$2", f.ws, plugin).Scan(&newTool); err != nil || newTool {
		t.Fatalf("revoked connection changed catalog: %v %v", newTool, err)
	}
}

func TestCoordinatorInventoryCountsRemainCompleteAcrossBoundedPages(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	for i := 0; i < 11; i++ {
		if _, err := f.a.saveBot(ctx, f.owner, Bot{Name: fmt.Sprintf("Worker %d", i), Nickname: fmt.Sprintf("worker_%d", i), Instructions: strings.Repeat("private-instructions", 500), Memory: strings.Repeat("private-memory", 500)}); err != nil {
			t.Fatal(err)
		}
	}
	sector, err := f.a.saveGroup(ctx, f.owner, Group{Name: "Marketing", Kind: "sector", Members: []string{"ciatto"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.saveGroup(ctx, f.owner, Group{Name: "Conteúdo", Kind: "team", ParentID: &sector.ID, Members: []string{f.bot.ID}}); err != nil {
		t.Fatal(err)
	}
	first, err := f.a.inspectCoordinatorWorkspace(ctx, tk, action{})
	if err != nil {
		t.Fatal(err)
	}
	page := first.(map[string]any)
	counts := page["counts"].(map[string]int)
	if counts["bots"] != 13 || counts["teams"] != 1 || counts["sectors"] != 1 || page["counts_complete"] != true || page["has_more"] != true || page["next_offset"] != 10 {
		t.Fatalf("inventory metadata: %+v", page)
	}
	raw, _ := json.Marshal(page)
	if len(raw) > 12000 || strings.Contains(string(raw), "private-instructions") || strings.Contains(string(raw), "private-memory") {
		t.Fatalf("inventory not bounded or private data exposed: %d bytes", len(raw))
	}
	second, err := f.a.inspectCoordinatorWorkspace(ctx, tk, action{Offset: 10})
	if err != nil {
		t.Fatal(err)
	}
	last := second.(map[string]any)
	if len(last["bots"].([]map[string]any)) != 3 || last["has_more"] != false || last["counts"].(map[string]int)["bots"] != 13 {
		t.Fatalf("last inventory page: %+v", last)
	}
	if _, err = f.a.inspectCoordinatorWorkspace(ctx, tk, action{Offset: 14}); !errors.Is(err, errInvalid) {
		t.Fatalf("offset past inventory accepted: %v", err)
	}
	if !objectiveRequiresLocalAdministration("Inspecione somente o inventário local com inspect_workspace") {
		t.Fatal("local inventory routed to external discovery")
	}
}

func TestCoordinatorBotInspectionDistinguishesGrantsFromApproval(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	created, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "create_bot", Bot: Bot{Name: "Temporary", Nickname: "temporary", Role: "Test", Instructions: "private-instruction-sentinel", Status: "paused"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	bot := created.(Bot)
	if bot.Status != "paused" {
		t.Fatalf("created active: %+v", bot)
	}
	if _, err = f.a.savePolicy(ctx, f.owner, ActionPolicy{Action: "plugin", PluginID: plugin, Mode: "allow"}, "ciatto"); err != nil {
		t.Fatal(err)
	}
	mode, err := f.a.actionPolicy(ctx, f.ws, bot.ID, action{Action: "plugin", PluginID: plugin, Tool: "read"})
	if err != nil || mode != "allow" {
		t.Fatalf("approval=%s %v", mode, err)
	}
	if _, err = f.a.saveGroup(ctx, f.owner, Group{Name: "Temporary team", Kind: "team", Members: []string{bot.ID}}); err != nil {
		t.Fatal(err)
	}
	result, err := f.a.inspectCoordinatorWorkspace(ctx, tk, action{Target: "@temporary"})
	if err != nil {
		t.Fatal(err)
	}
	data := result.(map[string]any)
	access := data["plugin_access"].(map[string]any)
	if access["explicit_connected_tool_grant_count"] != 0 || access["announced_connected_tool_count"] != 0 || access["policies_grant_tools"] != false || data["membership_count"] != 1 || data["bot"].(map[string]any)["can_run_tasks"] != false {
		t.Fatalf("inspection=%#v", data)
	}
	raw, _ := json.Marshal(data)
	for _, forbidden := range []string{"private-instruction-sentinel", "owner-private", "credential", "https://example.com", "instructions", "memory"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("leaked %s: %s", forbidden, raw)
		}
	}
	// An allow policy cannot bypass the executor's independent grant check.
	if _, err = f.a.callPlugin(ctx, f.ws, bot.ID, plugin, "read", json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "plugin permission denied") {
		t.Fatalf("ungranted plugin allowed: %v", err)
	}
	ownerView, err := f.a.inspectCoordinatorWorkspace(ctx, tk, action{Target: "self"})
	if err != nil {
		t.Fatal(err)
	}
	ownerAccess := ownerView.(map[string]any)["plugin_access"].(map[string]any)
	if ownerAccess["owner_coordinator_access"] != true || ownerAccess["announced_connected_tool_count"] != 2 {
		t.Fatalf("coordinator access=%#v", ownerAccess)
	}
	for _, invalid := range []action{{Target: bot.ID, PluginID: plugin}, {Target: bot.ID, Offset: -1}, {Target: bot.ID, Offset: 2}, {Target: newID("foreign")}} {
		if _, err = f.a.inspectCoordinatorWorkspace(ctx, tk, invalid); !errors.Is(err, errInvalid) {
			t.Fatalf("invalid target inspection: %v", err)
		}
	}
	for _, unauthorized := range []task{{ID: tk.ID, Workspace: f.ws, BotID: bot.ID}, {ID: tk.ID, Workspace: f.ws, BotID: "ciatto", Callback: true}, {ID: tk.ID, Workspace: newID("foreign"), BotID: "ciatto"}} {
		if _, err = f.a.inspectCoordinatorWorkspace(ctx, unauthorized, action{Target: bot.ID}); !errors.Is(err, errActionDenied) {
			t.Fatalf("unauthorized inspection: %v", err)
		}
	}
}

func TestCoordinatorBotPluginCountsIgnoreDisabledAndUnadvertisedGrants(t *testing.T) {
	access := coordinatorBotPluginAccess("worker", []Plugin{
		{Enabled: true, Tools: []PluginTool{{Name: "read"}, {Name: "write"}}, Grants: map[string][]string{"worker": {"read", "read", "obsolete"}}},
		{Enabled: false, Tools: []PluginTool{{Name: "read"}}, Grants: map[string][]string{"worker": {"read"}}},
	})
	if access["explicit_connected_tool_grant_count"] != 3 || access["announced_connected_tool_count"] != 1 || access["connected_plugins_checked"] != 2 {
		t.Fatalf("counts=%#v", access)
	}
}

func TestWaitingHandoffSkipsLearningBeforeDatabaseOrInference(t *testing.T) {
	a := &application{}
	verification := taskVerification{Outcome: "waiting"}
	a.scheduleAfterActionReview(task{}, verification, "succeeded")
	if err := a.runAfterActionReview(context.Background(), task{}, verification, "succeeded"); err != nil {
		t.Fatal(err)
	}
}

func TestCoordinatorPendingInternalReviewStaysQuietWithoutExtraInference(t *testing.T) {
	f, coordinator, parent := coordinatorFixture(t)
	ctx := context.Background()
	first := reviewWorker(t, f, parent, coordinator, 0)
	if err := f.a.deliverSuccessfulHandoff(ctx, f.owner, first, f.bot, []Bot{coordinator, f.bot}, "Critério inicial entregue", taskVerification{Outcome: "completed"}); err != nil {
		t.Fatal(err)
	}
	review := returnedReview(t, f, first)
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='succeeded' WHERE workspace_id=$1 AND id=$2", f.ws, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='running',revision=1,lease_until=now()+interval '5 minutes' WHERE workspace_id=$1 AND id=$2", f.ws, review.ID); err != nil {
		t.Fatal(err)
	}
	review.Revision = 1
	var plans atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			writeJSON(w, 200, map[string]any{"data": []any{}})
			return
		}
		if r.URL.Path == "/v1/generate/stream" {
			t.Error("unfinished internal review must not generate final text")
			http.Error(w, "unexpected inference", 500)
			return
		}
		var req struct {
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		output := `{}`
		switch req.Metadata["phase"] {
		case "brief":
			output = `{"objective":"Refinar o critério recebido","acceptance_criteria":["Entrega refinada"],"plan":["Delegar refinamento"]}`
		case "plan":
			if plans.Add(1) == 1 {
				raw, _ := json.Marshal(action{Action: "delegate", Target: f.bot.ID, Task: "Refine o critério inicial recebido e devolva uma versão mais clara."})
				output = string(raw)
			} else {
				output = `{"action":"respond"}`
			}
		default:
			t.Errorf("unfinished internal review spent phase %s", req.Metadata["phase"])
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"output": output}})
	}))
	defer gateway.Close()
	f.a.cfg.gatewayURL = gateway.URL
	verification, err := f.a.runTaskV2(ctx, review)
	if err != nil || verification.Outcome != "waiting" {
		t.Fatalf("review=%+v %v", verification, err)
	}
	var publicReply int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND task_id=$2 AND sender_id='ciatto' AND role='bot'", f.ws, review.ID).Scan(&publicReply); err != nil || publicReply != 0 {
		t.Fatalf("interim replies=%d %v", publicReply, err)
	}
}
