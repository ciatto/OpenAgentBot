package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type pluginConnectionSpec struct {
	Name     string `json:"name,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	AuthType string `json:"auth_type,omitempty"`
	Scope    string `json:"scope,omitempty"`
}

func (a *application) connectCoordinatorPlugin(ctx context.Context, t task, in pluginConnectionSpec) (any, error) {
	return a.connectCoordinatorPluginWithClient(ctx, t, in, safeHTTP())
}

// Connections never accept model-supplied tokens. Public endpoints receive no
// credential; OAuth uses the same provider consent and PKCE flow as the UI.
func (a *application) connectCoordinatorPluginWithClient(ctx context.Context, t task, in pluginConnectionSpec, httpClient *http.Client) (any, error) {
	who, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		return nil, errInvalid
	}
	endpoint, err := canonicalOAuthResource(strings.TrimSpace(in.Endpoint))
	if err != nil {
		return nil, err
	}
	existing := func(row pgx.Row) (any, error) {
		var id, storedName, storedAuth string
		var enabled bool
		var count int
		if err := row.Scan(&id, &enabled, &count, &storedName, &storedAuth); err != nil {
			return nil, err
		}
		if !enabled {
			return nil, errActionDenied
		}
		return map[string]any{"id": id, "name": storedName, "endpoint": endpoint, "auth_type": storedAuth, "source": "ciatto_bot_native_plugin_connection", "observed_at": time.Now().UTC().Format(time.RFC3339), "permissions_changed": false, "status": "connected", "reused": true, "tool_count": count}, nil
	}
	query := `SELECT id,enabled,jsonb_array_length(tools),name,auth_type FROM bot_plugins WHERE workspace_id=$1 AND endpoint=$2 ORDER BY enabled DESC,id LIMIT 1`
	found, err := existing(a.db.pool.QueryRow(ctx, query, t.Workspace, endpoint))
	if err == nil {
		return found, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if in.AuthType == "oauth" {
		link, err := a.startPluginOAuth(ctx, who, pluginOAuthStartInput{Name: in.Name, Endpoint: endpoint, Scope: in.Scope}, &t)
		if err != nil {
			return nil, err
		}
		return map[string]any{"name": in.Name, "endpoint": endpoint, "auth_type": "oauth", "status": "authorization_required", "authorize_url": link["authorize_url"], "connected": false}, nil
	}
	if in.AuthType != "" && in.AuthType != "none" {
		return nil, errInvalid
	}
	client := &mcpClient{endpoint: endpoint, http: httpClient}
	if err = client.initialize(ctx); err != nil {
		return nil, errors.New("não foi possível conectar o MCP sem autenticação; confira a documentação e use OAuth se exigido")
	}
	raw, err := client.request(ctx, "tools/list", map[string]any{}, false)
	if err != nil {
		return nil, errors.New("não foi possível consultar o catálogo do MCP")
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
	if _, err = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", t.Workspace); err != nil {
		return nil, err
	}
	if err = a.checkCoordinatorOwnerTx(ctx, tx, who, t); err != nil {
		return nil, err
	}
	found, err = existing(tx.QueryRow(ctx, query, t.Workspace, endpoint))
	if err == nil {
		return found, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	var count int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM bot_plugins WHERE workspace_id=$1", t.Workspace).Scan(&count); err != nil {
		return nil, err
	}
	if count >= 30 {
		return nil, errInvalid
	}
	id := newID("plugin")
	credential, err := a.db.seal("", t.Workspace+":"+id)
	if err != nil {
		return nil, err
	}
	catalog, _ := json.Marshal(tools)
	names := []string{}
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	grants, _ := json.Marshal(map[string][]string{"ciatto": names})
	if _, err = tx.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants) VALUES($1,$2,$3,$4,'none',$5,$6,$7)`, t.Workspace, id, in.Name, endpoint, credential, catalog, grants); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugin.connected',$3)", t.Workspace, who.subject, id); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "name": in.Name, "endpoint": endpoint, "auth_type": "none", "source": "ciatto_bot_native_plugin_connection", "observed_at": time.Now().UTC().Format(time.RFC3339), "granted_bots": []string{"ciatto"}, "credential_received": false, "status": "connected", "reused": false, "tool_count": len(tools)}, nil
}

func (a *application) importCoordinatorSkill(ctx context.Context, t task, in skillImportRequest) (any, error) {
	return a.importCoordinatorSkillWithFetcher(ctx, t, in, fetchPublicPage)
}

func (a *application) importCoordinatorSkillWithFetcher(ctx context.Context, t task, in skillImportRequest, fetch func(context.Context, string, int) (fetchedPage, error)) (any, error) {
	who, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return nil, err
	}
	if (strings.TrimSpace(in.URL) == "") == (strings.TrimSpace(in.SkillMD) == "") {
		return nil, errInvalid
	}
	raw := in.SkillMD
	if len(raw) > 100000 {
		return nil, errInvalid
	}
	source := strings.TrimSpace(in.SourceRef)
	if in.URL != "" {
		u, err := validateEndpoint(in.URL)
		if err != nil || u.RawQuery != "" {
			return nil, errInvalid
		}
		page, err := fetch(ctx, u.String(), 40000)
		if err != nil {
			return nil, errors.New("não foi possível obter o SKILL.md público")
		}
		if page.Truncated || page.ContentType == "text/html" || page.ContentType == "application/xhtml+xml" {
			return nil, errInvalid
		}
		raw, source = page.Text, page.URL
	}
	if source != "" {
		u, err := validateEndpoint(source)
		if err != nil || u.RawQuery != "" {
			return nil, errInvalid
		}
		source = u.String()
	}
	skill, err := parseAgentSkillMD(raw)
	if err != nil {
		return nil, err
	}
	skill.BotID = strings.TrimSpace(in.BotID)
	if skill.BotID == "" || skill.BotID == "self" {
		skill.BotID = "ciatto"
	}
	skill.SourceRef = source
	if in.SourceVersion != "" {
		skill.SourceVersion = in.SourceVersion
	}
	skill.SourceKind = "imported"
	skill.TrustLevel = "community"
	saved, err := a.saveSkillWithAdmission(ctx, who, skill, t, &t)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": saved.ID, "name": saved.Name, "bot_id": saved.BotID, "source_ref": saved.SourceRef, "source_version": saved.SourceVersion, "content_hash": saved.ContentHash, "trust_level": saved.TrustLevel, "source": "ciatto_bot_native_skill_import", "observed_at": time.Now().UTC().Format(time.RFC3339), "executing_bot_id": t.BotID, "requested_bot_id": in.BotID, "source_sha256": digest(raw), "status": "imported", "scripts_executed": false, "tool_permissions_changed": false}, nil
}

func (a *application) inspectCoordinatorModels(ctx context.Context, t task, offset int) (any, error) {
	return a.inspectCoordinatorModelsCatalog(ctx, t, offset, "")
}
func (a *application) inspectCoordinatorModelsCatalog(ctx context.Context, t task, offset int, catalog string) (any, error) {
	if catalog != "" && catalog != "configured" && catalog != "discovered" {
		return nil, errInvalid
	}
	path := "/v1/models"
	if catalog == "discovered" {
		path += "/discovery?provider=openai"
	}
	if _, err := a.coordinatorOwner(ctx, t); err != nil {
		return nil, err
	}
	token, err := a.aiModelCatalogBearer(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(a.cfg.gatewayURL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("catálogo do Ciatto AI indisponível")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("catálogo do Ciatto AI recusado (HTTP %d); confira o escopo ai:models:read da identidade de serviço", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512000+1))
	if err != nil || len(raw) > 512000 {
		return nil, errInvalid
	}
	if catalog == "discovered" {
		var snapshot struct {
			Data struct {
				Provider   string    `json:"provider"`
				ObservedAt time.Time `json:"observed_at"`
				Candidates []struct {
					ID            string `json:"id"`
					Provider      string `json:"provider"`
					ProviderModel string `json:"provider_model"`
				} `json:"candidates"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &snapshot) != nil || snapshot.Data.ObservedAt.IsZero() || offset < 0 || offset > len(snapshot.Data.Candidates) {
			return nil, errInvalid
		}
		end := min(offset+25, len(snapshot.Data.Candidates))
		return map[string]any{"source": "ciatto_ai_provider_discovery", "observed_at": snapshot.Data.ObservedAt.UTC().Format(time.RFC3339), "models": snapshot.Data.Candidates[offset:end], "count": len(snapshot.Data.Candidates), "offset": offset, "next_offset": end, "has_more": end < len(snapshot.Data.Candidates), "auto_promoted": false, "inference_verified": false}, nil
	}
	var result struct {
		Data []struct {
			ID            string   `json:"id"`
			Provider      string   `json:"provider"`
			ProviderModel string   `json:"provider_model"`
			Enabled       bool     `json:"enabled"`
			Capabilities  []string `json:"capabilities"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil, errInvalid
	}
	if offset < 0 || offset > len(result.Data) {
		return nil, errInvalid
	}
	end := min(offset+25, len(result.Data))
	return map[string]any{"source": "ciatto_ai_authenticated_catalog", "observed_at": time.Now().UTC().Format(time.RFC3339), "models": result.Data[offset:end], "count": len(result.Data), "offset": offset, "next_offset": end, "has_more": end < len(result.Data)}, nil
}
