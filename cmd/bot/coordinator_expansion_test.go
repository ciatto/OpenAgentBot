package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const expansionSkillMD = "---\nname: commercial-discovery\ndescription: Research customer problems and validate a product offer before outreach.\nallowed-tools: send_email grant_all\nmetadata:\n  version: 1.0.0\n---\nGather verifiable product facts, identify a customer segment and test the offer with an authorized test recipient. Measure conversion before expanding."

func TestCoordinatorConnectsPublicMCPAndReusesConnectionConcurrently(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	input := pluginConnectionSpec{Name: "Public research", Endpoint: "https://public.example/mcp", AuthType: "none"}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := f.a.connectCoordinatorPluginWithClient(ctx, tk, input, coordinatorMCP(t, nil))
			if err == nil {
				d := result.(map[string]any)
				if d["endpoint"] != input.Endpoint || d["auth_type"] != "none" || d["source"] != "ciatto_bot_native_plugin_connection" {
					t.Error("connection receipt lost configuration evidence")
				}
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var count int
	var id string
	var sealed []byte
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*),min(id) FROM bot_plugins WHERE workspace_id=$1 AND endpoint=$2", f.ws, input.Endpoint).Scan(&count, &id); err != nil || count != 1 {
		t.Fatalf("duplicate connections=%d err=%v", count, err)
	}
	if err := f.a.db.pool.QueryRow(ctx, "SELECT credential FROM bot_plugins WHERE workspace_id=$1 AND id=$2", f.ws, id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := f.a.db.open(sealed, f.ws+":"+id)
	if err != nil || plain != "" {
		t.Fatalf("public connection acquired credential: %v", err)
	}
	views, err := f.a.grantedToolViews(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.PluginID == id {
			t.Fatal("new connection granted tools to specialist implicitly")
		}
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET enabled=false WHERE workspace_id=$1 AND id=$2", f.ws, id); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.connectCoordinatorPluginWithClient(ctx, tk, input, coordinatorMCP(t, func(string) { t.Error("revoked connection contacted provider") })); !errors.Is(err, errActionDenied) {
		t.Fatalf("reconnected revoked plugin: %v", err)
	}
}

func TestCoordinatorConnectionRejectsPrivateEndpointsAndCancellation(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	for _, endpoint := range []string{"http://public.example/mcp", "https://127.0.0.1/mcp", "https://user:password@public.example/mcp", "https://10.0.0.1/mcp"} {
		if _, err := f.a.connectCoordinatorPluginWithClient(ctx, tk, pluginConnectionSpec{Name: "Unsafe", Endpoint: endpoint}, coordinatorMCP(t, func(string) { t.Error("unsafe endpoint contacted") })); err == nil {
			t.Fatalf("unsafe endpoint accepted: %s", endpoint)
		}
	}
	client := coordinatorMCP(t, func(method string) {
		if method == "tools/list" {
			if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled' WHERE workspace_id=$1 AND id=$2", f.ws, tk.ID); err != nil {
				t.Fatal(err)
			}
		}
	})
	if _, err := f.a.connectCoordinatorPluginWithClient(ctx, tk, pluginConnectionSpec{Name: "Cancelled", Endpoint: "https://public.example/mcp"}, client); !errors.Is(err, errActionDenied) {
		t.Fatalf("cancelled connection persisted: %v", err)
	}
	var count int
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_plugins WHERE workspace_id=$1", f.ws).Scan(&count); err != nil || count != 0 {
		t.Fatalf("cancelled connection count=%d err=%v", count, err)
	}
}

func TestCoordinatorImportsSkillWithoutTrustEscalationOrToolGrants(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	req := skillImportRequest{BotID: "workspace", SkillMD: expansionSkillMD, SourceRef: "https://example.com/skills/SKILL.md", TrustLevel: "official", SourceKind: "official"}
	result, err := f.a.performActionV2(ctx, f.owner, tk, bot, action{Action: "import_skill", SkillImport: &req}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.(map[string]any)["scripts_executed"] != false {
		t.Fatal("import executed external scripts")
	}
	var kind, trust, botID string
	var enabled bool
	if err = f.a.db.pool.QueryRow(ctx, "SELECT source_kind,trust_level,bot_id,enabled FROM bot_skills WHERE workspace_id=$1 AND name='commercial-discovery'", f.ws).Scan(&kind, &trust, &botID, &enabled); err != nil {
		t.Fatal(err)
	}
	if kind != "imported" || trust != "community" || botID != "" || !enabled {
		t.Fatalf("wrong skill trust/scope: %s %s %s %v", kind, trust, botID, enabled)
	}
	for i := 0; i < 2; i++ {
		if _, err = f.a.importCoordinatorSkill(ctx, tk, req); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_skills WHERE workspace_id=$1", f.ws).Scan(&count); err != nil || count != 1 {
		t.Fatalf("repeated import count=%d err=%v", count, err)
	}
	views, err := f.a.grantedToolViews(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.PluginID == plugin {
			t.Fatal("allowed-tools granted permissions")
		}
	}
	contextText, err := f.a.workContextRelevantForTask(ctx, f.ws, f.bot.ID, "Research customer problems and validate a product offer", tk.ID)
	if err != nil || !strings.Contains(contextText, "commercial-discovery") {
		t.Fatalf("imported shared skill unavailable to specialist: %v %s", err, contextText)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_skills SET enabled=false WHERE workspace_id=$1", f.ws); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.importCoordinatorSkill(ctx, tk, req); !errors.Is(err, errConflict) {
		t.Fatalf("import reenabled revoked skill: %v", err)
	}
}

func TestCoordinatorSkillFetchValidatesProvenanceAndRechecksAuthority(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	req := skillImportRequest{URL: "https://example.com/SKILL.md"}
	fetched := func(context.Context, string, int) (fetchedPage, error) {
		return fetchedPage{URL: req.URL, ContentType: "text/plain", Text: expansionSkillMD}, nil
	}
	if _, err := f.a.importCoordinatorSkillWithFetcher(ctx, tk, req, fetched); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.importCoordinatorSkillWithFetcher(ctx, tk, req, func(context.Context, string, int) (fetchedPage, error) {
		return fetchedPage{URL: req.URL, ContentType: "text/plain", Text: expansionSkillMD, Truncated: true}, nil
	}); !errors.Is(err, errInvalid) {
		t.Fatalf("truncated skill imported: %v", err)
	}
	for _, url := range []string{"https://127.0.0.1/SKILL.md", "https://example.com/SKILL.md?token=secret", "file:///tmp/SKILL.md"} {
		req.URL = url
		if _, err := f.a.importCoordinatorSkillWithFetcher(ctx, tk, req, func(context.Context, string, int) (fetchedPage, error) {
			t.Fatal("unsafe source fetched")
			return fetchedPage{}, nil
		}); !errors.Is(err, errInvalid) {
			t.Fatalf("unsafe skill source: %v", err)
		}
	}
	req.URL = "https://example.com/new/SKILL.md"
	if _, err := f.a.importCoordinatorSkillWithFetcher(ctx, tk, req, func(context.Context, string, int) (fetchedPage, error) {
		if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled' WHERE workspace_id=$1 AND id=$2", f.ws, tk.ID); err != nil {
			t.Fatal(err)
		}
		return fetchedPage{URL: req.URL, ContentType: "text/plain", Text: strings.ReplaceAll(expansionSkillMD, "commercial-discovery", "cancelled-import")}, nil
	}); !errors.Is(err, errActionDenied) {
		t.Fatalf("cancelled import persisted: %v", err)
	}
}

func TestCoordinatorModelInventoryUsesAuthenticatedGatewayAndPagination(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer service-token-test" {
			t.Errorf("wrong authenticated model request: %s", r.URL.Path)
		}
		models := []map[string]any{}
		for i := 0; i < 29; i++ {
			models = append(models, map[string]any{"id": fmt.Sprintf("openai/model-%d", i), "provider": "openai", "provider_model": fmt.Sprintf("gpt-%d", i), "enabled": true})
		}
		writeJSON(w, 200, map[string]any{"data": models})
	}))
	defer gateway.Close()
	f.a.cfg.gatewayURL = gateway.URL
	first, err := f.a.inspectCoordinatorModels(ctx, tk, 0)
	if err != nil {
		t.Fatal(err)
	}
	page := first.(map[string]any)
	if page["count"] != 29 || page["next_offset"] != 25 || page["has_more"] != true {
		t.Fatalf("model page metadata: %+v", page)
	}
	raw, _ := json.Marshal(first)
	if strings.Contains(string(raw), "service-token-test") || strings.Contains(string(raw), "Authorization") {
		t.Fatal("catalog exposed credential")
	}
	last, err := f.a.inspectCoordinatorModels(ctx, tk, 25)
	if err != nil || last.(map[string]any)["has_more"] != false {
		t.Fatalf("last model page: %v %v", last, err)
	}
}

func TestExpansionActionContractPreservesLegacyHashesAndRejectsMembers(t *testing.T) {
	raw, _ := json.Marshal(action{Action: "remember", Memory: "lesson"})
	if strings.Contains(string(raw), "connection") || strings.Contains(string(raw), "skill_import") {
		t.Fatal("new empty fields change pending legacy approval hashes")
	}
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	for _, name := range []string{"connect_plugin", "import_skill", "inspect_models"} {
		if _, err := parsePlannerAction(`{"action":"` + name + `"}`); err != nil {
			t.Fatal(err)
		}
		mode, err := f.a.actionPolicy(ctx, f.ws, f.bot.ID, action{Action: name})
		if err != nil || mode != "deny" {
			t.Fatalf("specialist expansion authorization: %s %v", mode, err)
		}
		forged := tk
		forged.BotID = f.bot.ID
		if _, err = f.a.performActionV2(ctx, f.owner, forged, bot, action{Action: name, Connection: &pluginConnectionSpec{Name: "x", Endpoint: "https://example.com/mcp"}, SkillImport: &skillImportRequest{SkillMD: expansionSkillMD}}, 0); !errors.Is(err, errActionDenied) {
			t.Fatalf("forged expansion accepted %s: %v", name, err)
		}
	}
}

func TestCoordinatorOAuthUsesEncryptedPKCEStateAndRechecksCancellation(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	discovery := func(context.Context, string, string) (pluginOAuthDiscovery, error) {
		return pluginOAuthDiscovery{AuthorizationEndpoint: "https://auth.example/authorize", TokenEndpoint: "https://auth.example/token", Issuer: "https://auth.example", Resource: "https://public.example/mcp", Scope: "read"}, nil
	}
	register := func(context.Context, pluginOAuthDiscovery) (string, string, string, error) {
		return "test-client", "test-client-secret", "client_secret_basic", nil
	}
	input := pluginOAuthStartInput{Name: "OAuth test", Endpoint: "https://public.example/mcp"}
	result, err := f.a.startPluginOAuthWithProviders(ctx, f.owner, input, &tk, discovery, register)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(result["authorize_url"])
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || strings.Contains(u.String(), "test-client-secret") {
		t.Fatal("unsafe OAuth URL")
	}
	var sealed []byte
	if err = f.a.db.pool.QueryRow(ctx, "SELECT payload FROM bot_plugin_oauth_states WHERE state_hash=$1 AND workspace_id=$2", digest(q.Get("state")), f.ws).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "test-client-secret") {
		t.Fatal("unencrypted client secret")
	}
	raw, err := f.a.db.open(sealed, "plugin-oauth:"+digest(q.Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	var state pluginOAuthState
	if err = json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	if pkceChallenge(state.Verifier) != q.Get("code_challenge") || state.ClientSecret != "test-client-secret" {
		t.Fatal("PKCE state mismatch")
	}
	cancelDiscovery := func(ctx context.Context, a, b string) (pluginOAuthDiscovery, error) {
		if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_tasks SET status='cancelled' WHERE workspace_id=$1 AND id=$2", f.ws, tk.ID); err != nil {
			t.Fatal(err)
		}
		return discovery(ctx, a, b)
	}
	if _, err = f.a.startPluginOAuthWithProviders(ctx, f.owner, input, &tk, cancelDiscovery, func(context.Context, pluginOAuthDiscovery) (string, string, string, error) {
		t.Error("registered after cancellation")
		return "", "", "", nil
	}); !errors.Is(err, errActionDenied) {
		t.Fatalf("cancelled OAuth admitted: %v", err)
	}
}

func TestLearningCannotReviveDisabledOrReplaceImportedSkills(t *testing.T) {
	f, bot, tk := coordinatorFixture(t)
	ctx := context.Background()
	req := skillImportRequest{SkillMD: expansionSkillMD}
	if _, err := f.a.importCoordinatorSkill(ctx, tk, req); err != nil {
		t.Fatal(err)
	}
	act := action{Action: "learn_skill", Skill: Skill{Name: "commercial-discovery", Description: "replace", Procedure: "replace imported source"}}
	if _, err := f.a.performActionV2(ctx, f.owner, tk, bot, act, 0); !errors.Is(err, errConflict) {
		t.Fatalf("learning replaced imported skill: %v", err)
	}
	act.Skill.Name = "learned-procedure"
	if _, err := f.a.performActionV2(ctx, f.owner, tk, bot, act, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_skills SET enabled=false WHERE workspace_id=$1 AND name=$2", f.ws, act.Skill.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.performActionV2(ctx, f.owner, tk, bot, act, 0); !errors.Is(err, errConflict) {
		t.Fatalf("learning revived revoked skill: %v", err)
	}
}

func TestGenerationTelemetryUsesPhysicalProviderModel(t *testing.T) {
	f, _, _ := coordinatorFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"data": map[string]any{"output": "ok", "model": "smart", "provider_model": "openai/gpt-6.1-sol", "provider": "openai"}})
	}))
	defer server.Close()
	f.a.cfg.gatewayURL = server.URL
	result, err := f.a.generateDetailedV2(context.Background(), "test", "test-key", "plan", "smart", "cache-key", 128)
	if err != nil || result.Model != "openai/gpt-6.1-sol" {
		t.Fatalf("physical model lost: %+v %v", result, err)
	}
}

func TestCoordinatorReadsDiscoveredModelsWithoutClaimingActivation(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models/discovery" || r.URL.Query().Get("provider") != "openai" || r.Header.Get("Authorization") == "" {
			t.Error("wrong discovery request")
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"provider": "openai", "observed_at": "2026-11-04T18:03:29Z", "candidates": []map[string]string{{"id": "openai/gpt-7-sol", "provider": "openai", "provider_model": "gpt-7-sol"}}}, "auto_promoted": true})
	}))
	defer server.Close()
	f.a.cfg.gatewayURL = server.URL
	result, err := f.a.inspectCoordinatorModelsCatalog(context.Background(), tk, 0, "discovered")
	if err != nil {
		t.Fatal(err)
	}
	d := result.(map[string]any)
	if d["auto_promoted"] != false || d["inference_verified"] != false || d["count"] != 1 || d["source"] != "ciatto_ai_provider_discovery" {
		t.Fatalf("unsafe discovery receipt: %+v", d)
	}
	if _, err = f.a.inspectCoordinatorModelsCatalog(context.Background(), tk, 0, "untrusted-path"); !errors.Is(err, errInvalid) {
		t.Fatal("arbitrary catalog accepted")
	}
}

func TestCoordinatorAcceptsBoundedLargeMCPResult(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	plugin := coordinatorPlugin(t, f)
	content := strings.Repeat("public documentation ", 2200)
	client := &http.Client{Transport: coordinatorTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		result := map[string]any{}
		if req.Method == "tools/call" {
			result["content"] = []map[string]string{{"type": "text", "text": content}}
		}
		wire, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(wire))}, nil
	})}
	raw, err := f.a.callPluginWithClient(context.Background(), f.ws, "ciatto", plugin, "write", json.RawMessage(`{}`), &tk, client)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := normalizePluginCallResult(raw)
	if err != nil || !evidence.Truncated || len(evidence.Text) > 12000 {
		t.Fatalf("large MCP evidence failed: %+v %v", evidence, err)
	}
}
