package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	maxMCPTools           = 1000
	maxMCPResponseBytes   = 8 << 20
	maxMCPToolSchemaBytes = 64 << 10
)

type PluginToolAnnotations struct {
	ReadOnlyHint bool `json:"readOnlyHint"`
}

type PluginTool struct {
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Schema      json.RawMessage       `json:"inputSchema"`
	Annotations PluginToolAnnotations `json:"annotations,omitempty"`
}
type Plugin struct {
	ID       string              `json:"id"`
	Name     string              `json:"name"`
	Endpoint string              `json:"endpoint"`
	AuthType string              `json:"auth_type"`
	Tools    []PluginTool        `json:"tools"`
	Grants   map[string][]string `json:"grants"`
	Enabled  bool                `json:"enabled"`
}
type pluginInput struct {
	Plugin
	Token      string   `json:"token"`
	TargetBots []string `json:"target_bots"`
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32", "2001::/32", "2002::/16", "64:ff9b::/96", "64:ff9b:1::/48"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}
func validateEndpoint(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") || len(raw) > 2048 {
		return nil, errInvalid
	}
	if ip, e := netip.ParseAddr(u.Hostname()); e == nil && !publicIP(ip) {
		return nil, errInvalid
	}
	return u, nil
}
func safeHTTP() *http.Client {
	return &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{Proxy: nil, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 15 * time.Second, MaxResponseHeaderBytes: 32 << 10, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil || port != "443" {
			return nil, errInvalid
		}
		ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if e != nil || len(ips) == 0 {
			return nil, errors.New("DNS resolution failed")
		}
		for _, ip := range ips {
			if !publicIP(ip) {
				return nil, errors.New("private endpoint blocked")
			}
		}
		var last error
		for _, ip := range ips {
			conn, e := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return conn, nil
			}
			last = e
		}
		return nil, last
	}}}
}

type mcpClient struct {
	endpoint, token, session, protocol string
	http                               *http.Client
	modern                             bool
}

func (c *mcpClient) request(ctx context.Context, method string, params any, notification bool) (json.RawMessage, error) {
	wireParams := params
	if c.modern {
		base := map[string]any{}
		if current, ok := params.(map[string]any); ok {
			for k, v := range current {
				base[k] = v
			}
		}
		base["_meta"] = map[string]any{
			"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "ciatto-bot", "version": version},
		}
		wireParams = base
	}
	obj := map[string]any{"jsonrpc": "2.0", "method": method, "params": wireParams}
	if !notification {
		obj["id"] = 1
	}
	b, _ := json.Marshal(obj)
	req, e := http.NewRequestWithContext(ctx, "POST", c.endpoint, bytes.NewReader(b))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.modern {
		req.Header.Set("MCP-Protocol-Version", "2026-07-28")
		req.Header.Set("Mcp-Method", method)
		if current, ok := wireParams.(map[string]any); ok {
			if name, ok := current["name"].(string); ok && name != "" && (method == "tools/call" || method == "prompts/get" || method == "resources/read") {
				req.Header.Set("Mcp-Name", name)
			}
		}
	} else {
		if c.session != "" {
			req.Header.Set("Mcp-Session-Id", c.session)
		}
		if c.protocol != "" {
			req.Header.Set("MCP-Protocol-Version", c.protocol)
		}
	}
	resp, e := c.http.Do(req)
	if e != nil {
		return nil, errors.New("plugin connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("plugin HTTP %d", resp.StatusCode)
	}
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		if len(s) > 512 {
			return nil, errInvalid
		}
		c.session = s
	}
	if notification {
		return json.RawMessage(`{}`), nil
	}
	var raw []byte
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		scan := bufio.NewScanner(io.LimitReader(resp.Body, maxMCPResponseBytes))
		scan.Buffer(make([]byte, 4096), maxMCPResponseBytes)
		for scan.Scan() {
			line := scan.Text()
			if strings.HasPrefix(line, "data:") {
				candidate := []byte(strings.TrimSpace(line[5:]))
				var v struct {
					ID int `json:"id"`
				}
				if json.Unmarshal(candidate, &v) == nil && v.ID == 1 {
					raw = candidate
					break
				}
			}
		}
		if e := scan.Err(); e != nil {
			return nil, e
		}
	} else {
		raw, e = io.ReadAll(io.LimitReader(resp.Body, maxMCPResponseBytes+1))
		if e != nil {
			return nil, e
		}
	}
	if len(raw) > maxMCPResponseBytes {
		return nil, errInvalid
	}
	var out struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Error) > 0 || len(out.Result) == 0 {
		return nil, errors.New("plugin protocol error")
	}
	return out.Result, nil
}
func (c *mcpClient) initialize(ctx context.Context) error {
	// MCP 2026-07-28 is stateless: probe server/discover first and fall back
	// to the handshake era for existing servers.
	c.modern = true
	c.protocol = "2026-07-28"
	c.session = ""
	if _, e := c.request(ctx, "server/discover", map[string]any{}, false); e == nil {
		return nil
	}
	c.modern = false
	c.protocol = ""
	c.session = ""

	r, e := c.request(ctx, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "ciatto-bot", "version": version}}, false)
	if e != nil {
		return e
	}
	var info struct {
		Version string `json:"protocolVersion"`
	}
	if json.Unmarshal(r, &info) != nil {
		return errInvalid
	}
	switch info.Version {
	case "2025-11-25", "2025-06-18", "2025-03-26":
		c.protocol = info.Version
	default:
		return errors.New("unsupported MCP protocol")
	}
	_, e = c.request(ctx, "notifications/initialized", map[string]any{}, true)
	return e
}
func (a *application) plugins(ctx context.Context, ws string) ([]Plugin, error) {
	rows, e := a.db.pool.Query(ctx, "SELECT id,name,endpoint,auth_type,tools,grants,enabled FROM bot_plugins WHERE workspace_id=$1 ORDER BY created_at", ws)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Plugin{}
	for rows.Next() {
		var p Plugin
		var t, g []byte
		if e = rows.Scan(&p.ID, &p.Name, &p.Endpoint, &p.AuthType, &t, &g, &p.Enabled); e != nil {
			return nil, e
		}
		if json.Unmarshal(t, &p.Tools) != nil || json.Unmarshal(g, &p.Grants) != nil {
			return nil, errInvalid
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func parsePluginToolCatalog(raw json.RawMessage) ([]PluginTool, error) {
	var catalog struct {
		Tools []PluginTool `json:"tools"`
	}
	if json.Unmarshal(raw, &catalog) != nil || len(catalog.Tools) > maxMCPTools {
		return nil, errInvalid
	}
	seen := map[string]bool{}
	for i := range catalog.Tools {
		tool := &catalog.Tools[i]
		tool.Name = strings.TrimSpace(tool.Name)
		if !safeMCPIdentifier(tool.Name, 128) || len(tool.Schema) > maxMCPToolSchemaBytes || seen[tool.Name] {
			return nil, errInvalid
		}
		seen[tool.Name] = true
		tool.Description = truncateUTF8Prefix(tool.Description, 2000)
	}
	return catalog.Tools, nil
}

func (a *application) savePluginHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in pluginInput
	if readBody(w, r, &in) != nil {
		apiError(w, errInvalid)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if strings.EqualFold(strings.TrimSpace(in.ID), builtinPluginID) {
		writeError(w, 400, "RESERVED_PLUGIN_ID", "Este identificador é reservado para as ferramentas nativas do Ciatto.")
		return
	}
	if in.Name == "" || len(in.Name) > 80 || len(in.Token) > 8192 {
		apiError(w, errInvalid)
		return
	}
	if _, e := validateEndpoint(in.Endpoint); e != nil {
		apiError(w, e)
		return
	}
	if in.AuthType != "token" && in.AuthType != "none" {
		writeError(w, 400, "AUTH_UNSUPPORTED", "Esta versão aceita token pessoal ou endpoint sem autenticação. OAuth requer o próximo adaptador de consentimento.")
		return
	}
	if in.AuthType == "token" && strings.TrimSpace(in.Token) == "" {
		apiError(w, errInvalid)
		return
	}
	if in.AuthType == "none" && in.Token != "" {
		apiError(w, errInvalid)
		return
	}
	client := &mcpClient{endpoint: in.Endpoint, token: in.Token, http: safeHTTP()}
	if e := client.initialize(r.Context()); e != nil {
		writeError(w, 400, "PLUGIN_CONNECTION_FAILED", "Não foi possível autenticar e consultar esse MCP. Confira o endpoint e a credencial.")
		return
	}
	raw, e := client.request(r.Context(), "tools/list", map[string]any{}, false)
	if e != nil {
		apiError(w, e)
		return
	}
	catalogTools, e := parsePluginToolCatalog(raw)
	if e != nil {
		apiError(w, e)
		return
	}
	valid := map[string]bool{}
	for _, tool := range catalogTools {
		valid[tool.Name] = true
	}
	bots, e := a.bots(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	validBots := map[string]bool{}
	for _, b := range bots {
		validBots[b.ID] = true
	}
	if in.ID == "" && len(in.Grants) == 0 {
		in.Grants, e = pluginGrantsForTargets(in.TargetBots, catalogTools, bots)
		if e != nil {
			apiError(w, e)
			return
		}
	} else if in.Grants == nil {
		in.Grants = map[string][]string{}
	}
	for id, names := range in.Grants {
		if !validBots[id] || len(names) > maxMCPTools {
			apiError(w, errInvalid)
			return
		}
		for _, name := range names {
			if !valid[name] {
				apiError(w, errInvalid)
				return
			}
		}
	}
	isNew := in.ID == ""
	if isNew {
		in.ID = newID("plugin")
	}
	secret, e := a.db.seal(in.Token, who.workspace+":"+in.ID)
	if e != nil {
		apiError(w, e)
		return
	}
	toolsJSON, _ := json.Marshal(catalogTools)
	grantsJSON, _ := json.Marshal(in.Grants)
	tx, e := a.db.pool.Begin(r.Context())
	if e != nil {
		apiError(w, e)
		return
	}
	defer tx.Rollback(r.Context())
	if _, e = tx.Exec(r.Context(), "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); e != nil {
		apiError(w, e)
		return
	}
	if isNew {
		var count int
		if e = tx.QueryRow(r.Context(), "SELECT count(*) FROM bot_plugins WHERE workspace_id=$1", who.workspace).Scan(&count); e != nil || count >= 30 {
			apiError(w, errInvalid)
			return
		}
		_, e = tx.Exec(r.Context(), "INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants) SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE (SELECT count(*) FROM bot_plugins WHERE workspace_id=$1)<30", who.workspace, in.ID, in.Name, in.Endpoint, in.AuthType, secret, toolsJSON, grantsJSON)
	} else {
		tag, err := tx.Exec(r.Context(), "UPDATE bot_plugins SET name=$3,endpoint=$4,auth_type=$5,credential=$6,tools=$7,grants=$8,enabled=true WHERE workspace_id=$1 AND id=$2", who.workspace, in.ID, in.Name, in.Endpoint, in.AuthType, secret, toolsJSON, grantsJSON)
		e = err
		if e == nil && tag.RowsAffected() != 1 {
			e = errInvalid
		}
	}
	if e == nil {
		_, e = tx.Exec(r.Context(), "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugin.connected',$3)", who.workspace, who.subject, in.ID)
	}
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		apiError(w, e)
		return
	}
	in.Plugin.Tools = catalogTools
	in.Plugin.Enabled = true
	writeJSON(w, 200, in.Plugin)
}
func (a *application) revokePluginHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	ctx := r.Context()
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		apiError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	tag, e := tx.Exec(ctx, "UPDATE bot_plugins SET enabled=false,credential=''::bytea,grants='{}'::jsonb WHERE workspace_id=$1 AND id=$2", who.workspace, r.PathValue("id"))
	if e == nil && tag.RowsAffected() != 1 {
		e = errInvalid
	}
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugin.revoked',$3)", who.workspace, who.subject, r.PathValue("id"))
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"revoked": true})
}
func (a *application) grantedTools(ctx context.Context, ws, bot string) ([]map[string]any, error) {
	plugins, e := a.plugins(ctx, ws)
	if e != nil {
		return nil, e
	}
	out := []map[string]any{}
	for _, p := range plugins {
		if !p.Enabled {
			continue
		}
		for _, name := range p.Grants[bot] {
			for _, t := range p.Tools {
				if t.Name == name {
					out = append(out, map[string]any{"plugin_id": p.ID, "tool": t.Name, "description": t.Description, "inputSchema": t.Schema})
				}
			}
		}
	}
	if len(out) > 30 {
		out = out[:30]
	}
	return out, nil
}

var errPluginNotExecuted = errors.New("plugin tool was not executed")

func (a *application) callPlugin(ctx context.Context, ws, bot, id, tool string, args json.RawMessage) (result json.RawMessage, err error) {
	return a.callPluginWithAuthority(ctx, ws, bot, id, tool, args, nil)
}

func (a *application) callPluginWithAuthority(ctx context.Context, ws, bot, id, tool string, args json.RawMessage, authority *task, resultQuery ...string) (result json.RawMessage, err error) {
	return a.callPluginWithClient(ctx, ws, bot, id, tool, args, authority, safeHTTP(), resultQuery...)
}

func (a *application) callPluginWithClient(ctx context.Context, ws, bot, id, tool string, args json.RawMessage, authority *task, httpClient *http.Client, resultQuery ...string) (result json.RawMessage, err error) {
	callStarted := false
	defer func() {
		if err != nil && !callStarted {
			err = fmt.Errorf("%w: %v", errPluginNotExecuted, err)
		}
	}()
	privileged := authority != nil
	if privileged {
		if authority.Workspace != ws || bot != "ciatto" {
			return nil, errActionDenied
		}
		if _, err = a.coordinatorOwner(ctx, *authority); err != nil {
			return nil, err
		}
	}
	if id == builtinPluginID {
		if len(resultQuery) > 0 && resultQuery[0] != "" {
			return nil, errInvalid
		}
		if !isBuiltinTool(tool) {
			return nil, errors.New("native tool not found")
		}
		result, err = a.callBuiltin(ctx, ws, tool, args)
		callStarted = err == nil
		return result, err
	}
	var endpoint, authType string
	var sealed, grants, catalog []byte
	e := a.db.pool.QueryRow(ctx, "SELECT endpoint,auth_type,credential,grants,tools FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", ws, id).Scan(&endpoint, &authType, &sealed, &grants, &catalog)
	if e != nil {
		return nil, errInvalid
	}
	var g map[string][]string
	if json.Unmarshal(grants, &g) != nil {
		return nil, errInvalid
	}
	allowed := false
	for _, t := range g[bot] {
		if t == tool {
			allowed = true
		}
	}
	if !allowed && !privileged {
		return nil, errors.New("plugin permission denied")
	}
	if _, e = validateEndpoint(endpoint); e != nil {
		return nil, e
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if !json.Valid(args) || len(args) > 32000 {
		return nil, errInvalid
	}
	var tools []PluginTool
	if json.Unmarshal(catalog, &tools) != nil {
		return nil, errInvalid
	}
	found := false
	for _, advertised := range tools {
		if advertised.Name != tool {
			continue
		}
		found = true
		if e = validatePluginArguments(advertised.Schema, args); e != nil {
			return nil, e
		}
		break
	}
	if !found {
		return nil, errors.New("plugin tool not advertised")
	}
	query, inventory, e := inventoryResultSelection(endpoint, tool, args, resultQuery)
	if e != nil {
		return nil, e
	}
	token, currentSealed, e := a.pluginBearerToken(ctx, ws, id, authType, sealed)
	if e != nil {
		return nil, e
	}
	client := &mcpClient{endpoint: endpoint, token: token, http: httpClient}
	if e = client.initialize(ctx); e != nil {
		return nil, e
	}
	var stillAllowed bool
	if e = a.db.pool.QueryRow(ctx, "SELECT enabled AND ($8 OR grants->$3 ? $4) AND credential=$5 AND endpoint=$6 AND tools=$7::jsonb FROM bot_plugins WHERE workspace_id=$1 AND id=$2", ws, id, bot, tool, currentSealed, endpoint, catalog, privileged).Scan(&stillAllowed); e != nil || !stillAllowed {
		return nil, errors.New("plugin permission revoked")
	}
	if privileged {
		if _, e = a.coordinatorOwner(ctx, *authority); e != nil {
			return nil, e
		}
	}
	callStarted = true
	result, e = client.request(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, false)
	if e != nil {
		return nil, e
	}
	if inventory {
		return projectApplicationInventory(result, query)
	}
	if len(result) > maxPluginCallResultBytes {
		return nil, errors.New("plugin result too large")
	}
	return result, e
}
