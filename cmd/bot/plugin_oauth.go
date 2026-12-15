package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type pluginOAuthStartInput struct {
	PluginID   string   `json:"plugin_id"`
	Name       string   `json:"name"`
	Endpoint   string   `json:"endpoint"`
	Scope      string   `json:"scope"`
	TargetBots []string `json:"target_bots"`
}

type pluginOAuthDiscovery struct {
	AuthorizationEndpoint string
	TokenEndpoint         string
	RegistrationEndpoint  string
	Issuer                string
	Resource              string
	Scope                 string
	CIMD                  bool
	RequireIssuerResponse bool
}

type pluginOAuthState struct {
	PluginID              string   `json:"plugin_id"`
	Name                  string   `json:"name"`
	Endpoint              string   `json:"endpoint"`
	Verifier              string   `json:"verifier"`
	ClientID              string   `json:"client_id"`
	ClientSecret          string   `json:"client_secret"`
	TokenAuthMethod       string   `json:"token_auth_method"`
	TokenEndpoint         string   `json:"token_endpoint"`
	Issuer                string   `json:"issuer"`
	Resource              string   `json:"resource"`
	Scope                 string   `json:"scope"`
	RequireIssuerResponse bool     `json:"require_issuer_response"`
	TargetBots            []string `json:"target_bots,omitempty"`
}

type pluginOAuthCredential struct {
	AccessToken     string    `json:"access_token"`
	RefreshToken    string    `json:"refresh_token"`
	TokenType       string    `json:"token_type"`
	Scope           string    `json:"scope"`
	ClientID        string    `json:"client_id"`
	ClientSecret    string    `json:"client_secret"`
	TokenEndpoint   string    `json:"token_endpoint"`
	TokenAuthMethod string    `json:"token_auth_method"`
	Resource        string    `json:"resource"`
	Issuer          string    `json:"issuer"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type pluginOAuthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
	ExpiresIn    int64  `json:"expires_in"`
}

type pluginPermissionsInput struct {
	Name   string              `json:"name"`
	Grants map[string][]string `json:"grants"`
}

type protectedResourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

type authorizationServerMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RegistrationEndpoint                       string   `json:"registration_endpoint"`
	ScopesSupported                            []string `json:"scopes_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	ClientIDMetadataDocumentSupported          bool     `json:"client_id_metadata_document_supported"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
}

type dynamicClientRegistrationResponse struct {
	ClientID                string `json:"client_id"`
	ClientSecret            string `json:"client_secret"`
	TokenEndpointAuthMethod string `json:"token_endpoint_auth_method"`
}

var bearerParamPattern = regexp.MustCompile(`(?i)([a-zA-Z_][a-zA-Z0-9_-]*)=(?:"([^"]*)"|([^, ]+))`)

// A loopback OAuth client must be registered by the official identity owner.
// Reject production callbacks, arbitrary hosts, ports, paths and empty client IDs
// rather than silently borrowing the public client from the cloud environment.
func localPluginOAuthClient(cfg config) (clientID, callback string, ok bool) {
	if !cfg.isLocalOrHybrid() {
		return "", "", false
	}
	clientID = cfg.pluginOAuthClientID
	callback = cfg.pluginOAuthRedirectURL
	if len(clientID) == 0 || len(clientID) > 512 ||
		strings.TrimSpace(clientID) != clientID || strings.ContainsAny(clientID, " \t\r\n\x00") {
		return "", "", false
	}
	u, err := url.Parse(callback)
	if err != nil || u.Scheme != "http" || u.User != nil ||
		(u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") ||
		u.Port() == "" || u.Path != "/api/plugins/oauth/callback" ||
		u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" ||
		u.Host != net.JoinHostPort(u.Hostname(), u.Port()) {
		return "", "", false
	}
	_, listenPort, err := net.SplitHostPort(cfg.addr)
	if err != nil || listenPort != u.Port() {
		return "", "", false
	}
	return clientID, callback, true
}

func localPluginOAuthStateValid(cfg config, saved pluginOAuthState) bool {
	if !cfg.isLocalOrHybrid() {
		return true
	}
	id, _, ok := localPluginOAuthClient(cfg)
	return ok && saved.ClientID == id &&
		saved.ClientSecret == "" && saved.TokenAuthMethod == "none"
}

func pluginPublicBase(cfg config) string {
	if cfg.isLocalOrHybrid() {
		_, callback, ok := localPluginOAuthClient(cfg)
		if !ok {
			return ""
		}
		u, _ := url.Parse(callback)
		return u.Scheme + "://" + u.Host
	}
	u, e := url.Parse(cfg.coreRedirectURL)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "/api/auth/callback" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func pluginOAuthCallbackURL(cfg config) string {
	if cfg.isLocalOrHybrid() {
		_, callback, ok := localPluginOAuthClient(cfg)
		if !ok {
			return ""
		}
		return callback
	}
	base := pluginPublicBase(cfg)
	if base == "" {
		return ""
	}
	return base + "/api/plugins/oauth/callback"
}

func pluginClientMetadataURL(cfg config) string {
	base := pluginPublicBase(cfg)
	if base == "" {
		return ""
	}
	return base + "/oauth/client-metadata.json"
}

func pluginClientMetadataHTTP(cfg config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cfg.isLocalOrHybrid() {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "Local OAuth uses a separately registered static client.")
			return
		}
		base := pluginPublicBase(cfg)
		if base == "" {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "OAuth callback is not configured.")
			return
		}
		writeJSON(w, 200, map[string]any{
			"client_id":                  pluginClientMetadataURL(cfg),
			"client_name":                "AgentBot",
			"client_uri":                 base,
			"redirect_uris":              []string{pluginOAuthCallbackURL(cfg)},
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
			"token_endpoint_auth_method": "none",
			"application_type":           "web",
		})
	}
}

func randomURLSafe(size int) (string, error) {
	buf := make([]byte, size)
	if _, e := rand.Read(buf); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func canonicalOAuthResource(raw string) (string, error) {
	u, e := validateEndpoint(raw)
	if e != nil {
		return "", e
	}
	u.Fragment = ""
	if u.Port() == "443" {
		u.Host = u.Hostname()
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func sameOriginURL(a, b string) bool {
	ua, ea := url.Parse(a)
	ub, eb := url.Parse(b)
	if ea != nil || eb != nil {
		return false
	}
	normalize := func(u *url.URL) string {
		host := strings.ToLower(u.Hostname())
		port := u.Port()
		if port == "" {
			if u.Scheme == "https" {
				port = "443"
			} else if u.Scheme == "http" {
				port = "80"
			}
		}
		return strings.ToLower(u.Scheme) + "://" + host + ":" + port
	}
	return normalize(ua) == normalize(ub)
}

func oauthPRMURL(resource string) (string, error) {
	u, e := url.Parse(resource)
	if e != nil {
		return "", e
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if path == "" || path == "/" {
		u.Path = "/.well-known/oauth-protected-resource"
		u.RawPath = ""
	} else {
		u.Path = "/.well-known/oauth-protected-resource" + path
		u.RawPath = ""
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func oauthASMetadataURL(issuer string) (string, error) {
	u, e := url.Parse(issuer)
	if e != nil {
		return "", e
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if path == "" || path == "/" {
		u.Path = "/.well-known/oauth-authorization-server"
		u.RawPath = ""
	} else {
		u.Path = "/.well-known/oauth-authorization-server" + path
		u.RawPath = ""
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func parseBearerChallenge(raw string) map[string]string {
	out := map[string]string{}
	if !strings.Contains(strings.ToLower(raw), "bearer") {
		return out
	}
	for _, match := range bearerParamPattern.FindAllStringSubmatch(raw, -1) {
		value := match[2]
		if value == "" {
			value = match[3]
		}
		out[strings.ToLower(match[1])] = value
	}
	return out
}

func oauthProbeChallenge(ctx context.Context, endpoint string) (map[string]string, error) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "server/discover",
		"params": map[string]any{
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
				"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "ciatto-bot", "version": version},
			},
		},
	})
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "server/discover")
	resp, e := safeHTTP().Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return map[string]string{}, nil
	}
	return parseBearerChallenge(resp.Header.Get("WWW-Authenticate")), nil
}

func oauthFetchJSON(ctx context.Context, rawURL string, dst any) error {
	if _, e := validateEndpoint(rawURL); e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if e != nil {
		return e
	}
	req.Header.Set("Accept", "application/json")
	resp, e := safeHTTP().Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("oauth metadata HTTP %d", resp.StatusCode)
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if e != nil {
		return e
	}
	if len(data) == 128<<10 {
		return errInvalid
	}
	if json.Unmarshal(data, dst) != nil {
		return errInvalid
	}
	return nil
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (a *application) discoverPluginOAuth(ctx context.Context, endpoint, requestedScope string) (pluginOAuthDiscovery, error) {
	resource, e := canonicalOAuthResource(endpoint)
	if e != nil {
		return pluginOAuthDiscovery{}, e
	}
	challenge, _ := oauthProbeChallenge(ctx, resource)

	var prm protectedResourceMetadata
	prmURL := strings.TrimSpace(challenge["resource_metadata"])
	if prmURL == "" {
		prmURL, e = oauthPRMURL(resource)
		if e != nil {
			return pluginOAuthDiscovery{}, e
		}
	} else if !sameOriginURL(resource, prmURL) {
		return pluginOAuthDiscovery{}, errors.New("oauth protected resource metadata must stay on MCP origin")
	}
	prmErr := oauthFetchJSON(ctx, prmURL, &prm)

	issuer := ""
	if prmErr == nil {
		prmResource, err := canonicalOAuthResource(prm.Resource)
		if err != nil || prmResource != resource {
			return pluginOAuthDiscovery{}, errors.New("oauth protected resource mismatch")
		}
		if len(prm.AuthorizationServers) == 0 {
			return pluginOAuthDiscovery{}, errors.New("oauth authorization server missing")
		}
		issuer = strings.TrimSpace(prm.AuthorizationServers[0])
	} else {
		// Legacy OAuth-enabled MCP servers may not yet expose RFC 9728 metadata.
		u, err := url.Parse(resource)
		if err != nil {
			return pluginOAuthDiscovery{}, err
		}
		issuer = u.Scheme + "://" + u.Host
	}

	asURL, e := oauthASMetadataURL(issuer)
	if e != nil {
		return pluginOAuthDiscovery{}, e
	}
	var meta authorizationServerMetadata
	metaErr := oauthFetchJSON(ctx, asURL, &meta)
	if metaErr != nil {
		// Conservative legacy fallback: same-origin conventional endpoints.
		issuerURL, err := validateEndpoint(issuer)
		if err != nil {
			return pluginOAuthDiscovery{}, err
		}
		base := issuerURL.Scheme + "://" + issuerURL.Host
		meta = authorizationServerMetadata{
			Issuer:                base,
			AuthorizationEndpoint: base + "/authorize",
			TokenEndpoint:         base + "/token",
			RegistrationEndpoint:  base + "/register",
		}
	}
	if strings.TrimSpace(meta.Issuer) == "" {
		meta.Issuer = issuer
	}
	if _, e = validateEndpoint(meta.Issuer); e != nil {
		return pluginOAuthDiscovery{}, errors.New("invalid oauth issuer")
	}
	if _, e = validateEndpoint(meta.AuthorizationEndpoint); e != nil {
		return pluginOAuthDiscovery{}, errors.New("invalid authorization endpoint")
	}
	if _, e = validateEndpoint(meta.TokenEndpoint); e != nil {
		return pluginOAuthDiscovery{}, errors.New("invalid token endpoint")
	}
	if meta.RegistrationEndpoint != "" {
		if _, e = validateEndpoint(meta.RegistrationEndpoint); e != nil {
			return pluginOAuthDiscovery{}, errors.New("invalid registration endpoint")
		}
	}
	if len(meta.CodeChallengeMethodsSupported) > 0 && !containsString(meta.CodeChallengeMethodsSupported, "S256") {
		return pluginOAuthDiscovery{}, errors.New("oauth server does not support PKCE S256")
	}

	scope := strings.TrimSpace(requestedScope)
	if scope == "" {
		scope = strings.TrimSpace(challenge["scope"])
	}
	if scope == "" && len(prm.ScopesSupported) > 0 {
		scope = strings.Join(prm.ScopesSupported, " ")
	}
	if scope == "" && len(meta.ScopesSupported) > 0 {
		scope = strings.Join(meta.ScopesSupported, " ")
	}

	return pluginOAuthDiscovery{
		AuthorizationEndpoint: meta.AuthorizationEndpoint,
		TokenEndpoint:         meta.TokenEndpoint,
		RegistrationEndpoint:  meta.RegistrationEndpoint,
		Issuer:                meta.Issuer,
		Resource:              resource,
		Scope:                 scope,
		CIMD:                  meta.ClientIDMetadataDocumentSupported,
		RequireIssuerResponse: meta.AuthorizationResponseIssParameterSupported,
	}, nil
}

func (a *application) registerPluginOAuthClient(ctx context.Context, discovery pluginOAuthDiscovery) (clientID, clientSecret, tokenAuth string, e error) {
	if pluginOAuthCallbackURL(a.cfg) == "" {
		return "", "", "", errInvalid
	}
	if discovery.CIMD {
		return pluginClientMetadataURL(a.cfg), "", "none", nil
	}
	if discovery.RegistrationEndpoint == "" {
		return "", "", "", errors.New("oauth server supports neither client metadata documents nor dynamic registration")
	}
	payload := map[string]any{
		"client_name":                "AgentBot",
		"client_uri":                 pluginPublicBase(a.cfg),
		"redirect_uris":              []string{pluginOAuthCallbackURL(a.cfg)},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"application_type":           "web",
		"software_id":                "ciatto-bot",
		"software_version":           version,
	}
	body, _ := json.Marshal(payload)
	req, e := http.NewRequestWithContext(ctx, "POST", discovery.RegistrationEndpoint, bytes.NewReader(body))
	if e != nil {
		return "", "", "", e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, e := safeHTTP().Do(req)
	if e != nil {
		return "", "", "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", "", fmt.Errorf("dynamic client registration HTTP %d", resp.StatusCode)
	}
	var registered dynamicClientRegistrationResponse
	if json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&registered) != nil {
		return "", "", "", errInvalid
	}
	if strings.TrimSpace(registered.ClientID) == "" || len(registered.ClientID) > 4096 || len(registered.ClientSecret) > 8192 {
		return "", "", "", errInvalid
	}
	method := strings.TrimSpace(registered.TokenEndpointAuthMethod)
	if method == "" {
		if registered.ClientSecret == "" {
			method = "none"
		} else {
			method = "client_secret_basic"
		}
	}
	switch method {
	case "none", "client_secret_basic", "client_secret_post":
	default:
		return "", "", "", errors.New("unsupported token endpoint authentication method")
	}
	return registered.ClientID, registered.ClientSecret, method, nil
}

type pluginOAuthStartFailure struct {
	status        int
	code, message string
}

func (e *pluginOAuthStartFailure) Error() string { return e.message }
func (a *application) pluginOAuthStartHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in pluginOAuthStartInput
	if readBody(w, r, &in) != nil {
		apiError(w, errInvalid)
		return
	}
	result, err := a.startPluginOAuth(r.Context(), who, in, nil)
	if err != nil {
		var failure *pluginOAuthStartFailure
		if errors.As(err, &failure) {
			writeError(w, failure.status, failure.code, failure.message)
		} else {
			apiError(w, err)
		}
		return
	}
	writeJSON(w, 200, result)
}
func (a *application) startPluginOAuth(ctx context.Context, who actor, in pluginOAuthStartInput, admission *task) (map[string]string, error) {
	// A local or hybrid instance may only use its separately registered
	// loopback client. Never use dynamic registration or the cloud callback.
	if a.cfg.isLocalOrHybrid() {
		clientID, _, ok := localPluginOAuthClient(a.cfg)
		if !ok {
			return nil, &pluginOAuthStartFailure{409, "LOCAL_OAUTH_CLIENT_REQUIRED", "Configure um cliente OAuth oficial para este ambiente local."}
		}
		return a.startPluginOAuthWithProviders(ctx, who, in, admission, a.discoverPluginOAuth,
			func(context.Context, pluginOAuthDiscovery) (string, string, string, error) {
				return clientID, "", "none", nil
			})
	}
	return a.startPluginOAuthWithProviders(ctx, who, in, admission, a.discoverPluginOAuth, a.registerPluginOAuthClient)
}

func (a *application) startPluginOAuthWithProviders(ctx context.Context, who actor, in pluginOAuthStartInput, admission *task, discover func(context.Context, string, string) (pluginOAuthDiscovery, error), register func(context.Context, pluginOAuthDiscovery) (string, string, string, error)) (map[string]string, error) {
	if pluginOAuthCallbackURL(a.cfg) == "" {
		return nil, &pluginOAuthStartFailure{409, "OAUTH_CALLBACK_REQUIRED", "Configure an explicit OAuth callback for this installation."}
	}
	in.PluginID = strings.TrimSpace(in.PluginID)
	in.Name = strings.TrimSpace(in.Name)
	in.Endpoint = strings.TrimSpace(in.Endpoint)
	in.Scope = strings.TrimSpace(in.Scope)
	if in.Name == "" || len(in.Name) > 80 || len(in.Scope) > 2048 {
		return nil, errInvalid
	}
	resource, e := canonicalOAuthResource(in.Endpoint)
	if e != nil {
		return nil, e
	}
	if in.PluginID != "" {
		var existingEndpoint string
		if e = a.db.pool.QueryRow(ctx, "SELECT endpoint FROM bot_plugins WHERE workspace_id=$1 AND id=$2", who.workspace, in.PluginID).Scan(&existingEndpoint); e != nil {
			return nil, errInvalid
		}
		existingResource, err := canonicalOAuthResource(existingEndpoint)
		if err != nil || existingResource != resource {
			return nil, &pluginOAuthStartFailure{409, "PLUGIN_ENDPOINT_CHANGED", "Para trocar o endpoint, conecte como um novo plugin."}
		}
	}

	discovery, e := discover(ctx, resource, in.Scope)
	if e != nil {
		return nil, &pluginOAuthStartFailure{400, "OAUTH_DISCOVERY_FAILED", "Não foi possível descobrir a autorização OAuth desse MCP."}
	}
	if admission != nil {
		if _, err := a.coordinatorOwner(ctx, *admission); err != nil {
			return nil, err
		}
	}
	clientID, clientSecret, authMethod, e := register(ctx, discovery)
	if e != nil {
		return nil, &pluginOAuthStartFailure{400, "OAUTH_CLIENT_REGISTRATION_FAILED", "O servidor MCP não permitiu registrar o Ciatto Bot com segurança."}
	}
	state, e := randomURLSafe(32)
	if e != nil {
		return nil, e
	}
	verifier, e := randomURLSafe(64)
	if e != nil {
		return nil, e
	}
	oauthState := pluginOAuthState{
		PluginID: in.PluginID, Name: in.Name, Endpoint: resource, Verifier: verifier, TargetBots: in.TargetBots,
		ClientID: clientID, ClientSecret: clientSecret, TokenAuthMethod: authMethod,
		TokenEndpoint: discovery.TokenEndpoint, Issuer: discovery.Issuer, Resource: discovery.Resource,
		Scope: discovery.Scope, RequireIssuerResponse: discovery.RequireIssuerResponse,
	}
	raw, _ := json.Marshal(oauthState)
	stateHash := digest(state)
	sealed, e := a.db.seal(string(raw), "plugin-oauth:"+stateHash)
	if e != nil {
		return nil, e
	}
	if _, e = a.db.pool.Exec(ctx, "DELETE FROM bot_plugin_oauth_states WHERE expires_at<now()"); e != nil {
		return nil, e
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); err != nil {
		return nil, err
	}
	if admission != nil {
		if err = a.checkCoordinatorOwnerTx(ctx, tx, who, *admission); err != nil {
			return nil, err
		}
	}
	var pending int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM bot_plugin_oauth_states WHERE workspace_id=$1 AND expires_at>now()", who.workspace).Scan(&pending); err != nil {
		return nil, err
	}
	if pending >= 10 {
		return nil, errConflict
	}
	if _, err = tx.Exec(ctx, `INSERT INTO bot_plugin_oauth_states(state_hash,workspace_id,payload,expires_at) VALUES($1,$2,$3,now()+interval '10 minutes')`, stateHash, who.workspace, sealed); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugin.oauth.start',$3)", who.workspace, who.subject, resource); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}

	authorize, _ := url.Parse(discovery.AuthorizationEndpoint)
	query := authorize.Query()
	query.Set("response_type", "code")
	query.Set("client_id", clientID)
	query.Set("redirect_uri", pluginOAuthCallbackURL(a.cfg))
	query.Set("code_challenge", pkceChallenge(verifier))
	query.Set("code_challenge_method", "S256")
	query.Set("state", state)
	query.Set("resource", discovery.Resource)
	if discovery.Scope != "" {
		query.Set("scope", discovery.Scope)
	}
	authorize.RawQuery = query.Encode()

	return map[string]string{"authorize_url": authorize.String()}, nil
}

func oauthTokenRequest(ctx context.Context, tokenEndpoint string, form url.Values, clientID, clientSecret, authMethod string) (pluginOAuthTokenResponse, error) {
	if _, e := validateEndpoint(tokenEndpoint); e != nil {
		return pluginOAuthTokenResponse{}, e
	}
	form.Set("client_id", clientID)
	switch authMethod {
	case "", "none":
	case "client_secret_post":
		form.Set("client_secret", clientSecret)
	case "client_secret_basic":
	default:
		return pluginOAuthTokenResponse{}, errors.New("unsupported token auth method")
	}
	req, e := http.NewRequestWithContext(ctx, "POST", tokenEndpoint, strings.NewReader(form.Encode()))
	if e != nil {
		return pluginOAuthTokenResponse{}, e
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if authMethod == "client_secret_basic" {
		req.SetBasicAuth(clientID, clientSecret)
	}
	resp, e := safeHTTP().Do(req)
	if e != nil {
		return pluginOAuthTokenResponse{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return pluginOAuthTokenResponse{}, fmt.Errorf("oauth token HTTP %d", resp.StatusCode)
	}
	var out pluginOAuthTokenResponse
	if json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&out) != nil {
		return out, errInvalid
	}
	if strings.TrimSpace(out.AccessToken) == "" || len(out.AccessToken) > 16384 || len(out.RefreshToken) > 16384 {
		return out, errInvalid
	}
	if out.TokenType != "" && !strings.EqualFold(out.TokenType, "Bearer") {
		return out, errors.New("unsupported oauth token type")
	}
	return out, nil
}

func oauthCredentialFromToken(state pluginOAuthState, token pluginOAuthTokenResponse) pluginOAuthCredential {
	credential := pluginOAuthCredential{
		AccessToken: token.AccessToken, RefreshToken: token.RefreshToken, TokenType: token.TokenType,
		Scope: token.Scope, ClientID: state.ClientID, ClientSecret: state.ClientSecret,
		TokenEndpoint: state.TokenEndpoint, TokenAuthMethod: state.TokenAuthMethod,
		Resource: state.Resource, Issuer: state.Issuer,
	}
	if credential.Scope == "" {
		credential.Scope = state.Scope
	}
	if token.ExpiresIn > 0 {
		credential.ExpiresAt = time.Now().UTC().Add(time.Duration(token.ExpiresIn) * time.Second)
	}
	return credential
}

func discoverPluginTools(ctx context.Context, endpoint, token string) ([]PluginTool, error) {
	client := &mcpClient{endpoint: endpoint, token: token, http: safeHTTP()}
	if e := client.initialize(ctx); e != nil {
		return nil, e
	}
	raw, e := client.request(ctx, "tools/list", map[string]any{}, false)
	if e != nil {
		return nil, e
	}
	return parsePluginToolCatalog(raw)
}

func filterPluginGrants(grants map[string][]string, tools []PluginTool, bots []Bot) (map[string][]string, error) {
	if grants == nil {
		return map[string][]string{}, nil
	}
	toolSet := map[string]bool{}
	for _, tool := range tools {
		toolSet[tool.Name] = true
	}
	botSet := map[string]bool{}
	for _, bot := range bots {
		botSet[bot.ID] = true
	}
	out := map[string][]string{}
	for botID, names := range grants {
		if !botSet[botID] || len(names) > maxMCPTools {
			return nil, errInvalid
		}
		seen := map[string]bool{}
		for _, name := range names {
			if !toolSet[name] || seen[name] {
				return nil, errInvalid
			}
			seen[name] = true
			out[botID] = append(out[botID], name)
		}
	}
	return out, nil
}

// Discovering a catalog and authorizing a gateway must not silently
// assign the entire catalog to an agent. Existing grants are preserved
// on reconnect; new connections without targets start unassigned.
func initialPluginOAuthGrants(targets []string, tools []PluginTool, bots []Bot) (map[string][]string, error) {
	if len(targets) == 0 {
		return map[string][]string{}, nil
	}
	return pluginGrantsForTargets(targets, tools, bots)
}

func pluginGrantsForTargets(targets []string, tools []PluginTool, bots []Bot) (map[string][]string, error) {
	botSet := map[string]bool{}
	for _, bot := range bots {
		botSet[bot.ID] = true
	}
	if len(targets) == 0 {
		if botSet["ciatto"] {
			targets = []string{"ciatto"}
		} else if len(bots) > 0 {
			targets = []string{bots[0].ID}
		}
	}
	if len(targets) == 0 {
		return nil, errInvalid
	}
	toolNames := make([]string, 0, len(tools))
	for _, tool := range tools {
		toolNames = append(toolNames, tool.Name)
	}
	out := map[string][]string{}
	seen := map[string]bool{}
	for _, botID := range targets {
		botID = strings.TrimSpace(botID)
		if !botSet[botID] || seen[botID] {
			return nil, errInvalid
		}
		seen[botID] = true
		out[botID] = append([]string(nil), toolNames...)
	}
	return out, nil
}

func defaultPluginGrants(grants map[string][]string, tools []PluginTool, bots []Bot) map[string][]string {
	if len(grants) != 0 {
		return grants
	}
	out, err := pluginGrantsForTargets(nil, tools, bots)
	if err != nil {
		return map[string][]string{}
	}
	return out
}

func (a *application) pluginOAuthCallbackHTTP(w http.ResponseWriter, r *http.Request) {
	if a.cfg.isLocalOrHybrid() {
		_, callback, ok := localPluginOAuthClient(a.cfg)
		if !ok {
			http.Redirect(w, r, "/?plugin_oauth=local_client_required", http.StatusFound)
			return
		}
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if !sameOriginURL(callback, scheme+"://"+r.Host+r.URL.Path) ||
			r.URL.Path != "/api/plugins/oauth/callback" {
			http.Redirect(w, r, "/?plugin_oauth=invalid_state", http.StatusFound)
			return
		}
	}
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	redirectBase := pluginPublicBase(a.cfg)
	if redirectBase == "" {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "OAuth callback is not configured.")
		return
	}
	fail := func(code string) {
		http.Redirect(w, r, redirectBase+"/?plugin_oauth="+url.QueryEscape(code), http.StatusFound)
	}
	if state == "" {
		fail("missing_state")
		return
	}
	stateHash := digest(state)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		fail("state_error")
		return
	}
	defer tx.Rollback(ctx)

	var workspace string
	var sealed []byte
	var expires time.Time
	e = tx.QueryRow(ctx, "SELECT workspace_id,payload,expires_at FROM bot_plugin_oauth_states WHERE state_hash=$1 FOR UPDATE", stateHash).Scan(&workspace, &sealed, &expires)
	if e != nil {
		fail("invalid_state")
		return
	}
	if _, e = tx.Exec(ctx, "DELETE FROM bot_plugin_oauth_states WHERE state_hash=$1", stateHash); e != nil {
		fail("state_error")
		return
	}
	if e = tx.Commit(ctx); e != nil {
		fail("state_error")
		return
	}
	if time.Now().After(expires) {
		fail("expired_state")
		return
	}
	if oauthError := strings.TrimSpace(r.URL.Query().Get("error")); oauthError != "" {
		fail("authorization_denied")
		return
	}
	if code == "" {
		fail("missing_code")
		return
	}

	plain, e := a.db.open(sealed, "plugin-oauth:"+stateHash)
	if e != nil {
		fail("invalid_state")
		return
	}
	var saved pluginOAuthState
	if json.Unmarshal([]byte(plain), &saved) != nil {
		fail("invalid_state")
		return
	}
	if !localPluginOAuthStateValid(a.cfg, saved) {
		fail("local_client_required")
		return
	}
	if returnedIssuer := strings.TrimSpace(r.URL.Query().Get("iss")); returnedIssuer != "" {
		if returnedIssuer != saved.Issuer {
			fail("issuer_mismatch")
			return
		}
	} else if saved.RequireIssuerResponse {
		fail("issuer_missing")
		return
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", pluginOAuthCallbackURL(a.cfg))
	form.Set("code_verifier", saved.Verifier)
	if saved.Resource != "" {
		form.Set("resource", saved.Resource)
	}
	token, e := oauthTokenRequest(ctx, saved.TokenEndpoint, form, saved.ClientID, saved.ClientSecret, saved.TokenAuthMethod)
	if e != nil {
		fail("token_exchange_failed")
		return
	}
	credential := oauthCredentialFromToken(saved, token)
	tools, e := discoverPluginTools(ctx, saved.Endpoint, credential.AccessToken)
	if e != nil {
		fail("mcp_connection_failed")
		return
	}
	bots, e := a.bots(ctx, workspace)
	if e != nil {
		fail("workspace_error")
		return
	}

	pluginID := saved.PluginID
	isNew := pluginID == ""
	var grants map[string][]string
	if isNew {
		pluginID = newID("plugin")
		grants, e = initialPluginOAuthGrants(saved.TargetBots, tools, bots)
		if e != nil {
			fail("permission_state_invalid")
			return
		}
	} else {
		var raw []byte
		if e = a.db.pool.QueryRow(ctx, "SELECT grants FROM bot_plugins WHERE workspace_id=$1 AND id=$2", workspace, pluginID).Scan(&raw); e != nil {
			fail("plugin_missing")
			return
		}
		_ = json.Unmarshal(raw, &grants)
	}
	if grants == nil {
		grants = map[string][]string{}
	}
	grants, e = filterPluginGrants(grants, tools, bots)
	if e != nil {
		fail("permission_state_invalid")
		return
	}

	credentialJSON, _ := json.Marshal(credential)
	encrypted, e := a.db.seal(string(credentialJSON), workspace+":"+pluginID)
	if e != nil {
		fail("credential_store_failed")
		return
	}
	toolsJSON, _ := json.Marshal(tools)
	grantsJSON, _ := json.Marshal(grants)

	saveTx, e := a.db.pool.Begin(ctx)
	if e != nil {
		fail("save_failed")
		return
	}
	defer saveTx.Rollback(ctx)
	if _, e = saveTx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", workspace); e != nil {
		fail("workspace_error")
		return
	}
	if isNew {
		var count int
		if e = saveTx.QueryRow(ctx, "SELECT count(*) FROM bot_plugins WHERE workspace_id=$1", workspace).Scan(&count); e != nil || count >= 30 {
			fail("plugin_limit")
			return
		}
		_, e = saveTx.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants,enabled)
VALUES($1,$2,$3,$4,'oauth',$5,$6,$7,true)`, workspace, pluginID, saved.Name, saved.Endpoint, encrypted, toolsJSON, grantsJSON)
	} else {
		// Keep operator-controlled disabled state and reject stale callbacks.
		updated, updateErr := saveTx.Exec(ctx, `UPDATE bot_plugins
SET name=$3,credential=$5,tools=$6,grants=$7
WHERE workspace_id=$1 AND id=$2 AND endpoint=$4 AND auth_type='oauth'`,
			workspace, pluginID, saved.Name, saved.Endpoint, encrypted, toolsJSON, grantsJSON)
		e = updateErr
		if e == nil && updated.RowsAffected() != 1 {
			e = errConflict
		}
	}
	if e == nil {
		_, e = saveTx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,'oauth','plugin.oauth.connected',$2)", workspace, pluginID)
	}
	if e == nil {
		e = saveTx.Commit(ctx)
	}
	if e != nil {
		fail("save_failed")
		return
	}
	http.Redirect(w, r, redirectBase+"/?plugin_oauth=connected", http.StatusFound)
}

func (a *application) pluginBearerToken(ctx context.Context, workspace, pluginID, authType string, sealed []byte) (string, []byte, error) {
	plain, e := a.db.open(sealed, workspace+":"+pluginID)
	if e != nil {
		return "", sealed, e
	}
	if authType != "oauth" {
		return plain, sealed, nil
	}
	var credential pluginOAuthCredential
	if json.Unmarshal([]byte(plain), &credential) != nil || credential.AccessToken == "" {
		return "", sealed, errInvalid
	}
	if credential.ExpiresAt.IsZero() || time.Until(credential.ExpiresAt) > 60*time.Second {
		return credential.AccessToken, sealed, nil
	}
	return a.refreshPluginBearerToken(ctx, workspace, pluginID, oauthTokenRequest)
}

type pluginTokenRefresher func(context.Context, string, url.Values, string, string, string) (pluginOAuthTokenResponse, error)

// Lock the authoritative credential before redeeming a rotating refresh token.
// A compare-and-swap after the HTTP request alone cannot prevent token reuse.
func (a *application) refreshPluginBearerToken(ctx context.Context, workspace, pluginID string, refresh pluginTokenRefresher) (string, []byte, error) {
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return "", nil, e
	}
	defer tx.Rollback(ctx)
	var sealed []byte
	var authType string
	if e = tx.QueryRow(ctx, "SELECT credential,auth_type FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true FOR UPDATE", workspace, pluginID).Scan(&sealed, &authType); e != nil {
		return "", nil, e
	}
	plain, e := a.db.open(sealed, workspace+":"+pluginID)
	if e != nil {
		return "", sealed, e
	}
	if authType != "oauth" {
		return plain, sealed, tx.Commit(ctx)
	}
	var credential pluginOAuthCredential
	if json.Unmarshal([]byte(plain), &credential) != nil || credential.AccessToken == "" {
		return "", sealed, errInvalid
	}
	if credential.ExpiresAt.IsZero() || time.Until(credential.ExpiresAt) > 60*time.Second {
		return credential.AccessToken, sealed, tx.Commit(ctx)
	}
	if credential.RefreshToken == "" {
		return "", sealed, errors.New("oauth authorization expired")
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", credential.RefreshToken)
	if credential.Scope != "" {
		form.Set("scope", credential.Scope)
	}
	if credential.Resource != "" {
		form.Set("resource", credential.Resource)
	}
	refreshed, e := refresh(ctx, credential.TokenEndpoint, form, credential.ClientID, credential.ClientSecret, credential.TokenAuthMethod)
	if e != nil {
		return "", sealed, e
	}
	if refreshed.RefreshToken == "" {
		refreshed.RefreshToken = credential.RefreshToken
	}
	state := pluginOAuthState{
		ClientID: credential.ClientID, ClientSecret: credential.ClientSecret,
		TokenAuthMethod: credential.TokenAuthMethod, TokenEndpoint: credential.TokenEndpoint,
		Resource: credential.Resource, Issuer: credential.Issuer, Scope: credential.Scope,
	}
	nextCredential := oauthCredentialFromToken(state, refreshed)
	if nextCredential.Scope == "" {
		nextCredential.Scope = credential.Scope
	}
	raw, _ := json.Marshal(nextCredential)
	nextSealed, e := a.db.seal(string(raw), workspace+":"+pluginID)
	if e != nil {
		return "", sealed, e
	}
	tag, e := tx.Exec(ctx, "UPDATE bot_plugins SET credential=$4 WHERE workspace_id=$1 AND id=$2 AND credential=$3 AND enabled=true", workspace, pluginID, sealed, nextSealed)
	if e != nil {
		return "", sealed, e
	}
	if tag.RowsAffected() != 1 {
		return "", sealed, errConflict
	}
	if _, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,'oauth','plugin.oauth.refreshed',$2)", workspace, pluginID); e != nil {
		return "", sealed, e
	}
	if e = tx.Commit(ctx); e != nil {
		return "", sealed, e
	}
	return nextCredential.AccessToken, nextSealed, nil
}

func (a *application) pluginPermissionsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in pluginPermissionsInput
	if readBody(w, r, &in) != nil {
		apiError(w, errInvalid)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		apiError(w, errInvalid)
		return
	}
	pluginID := r.PathValue("id")
	var toolsRaw []byte
	if e := a.db.pool.QueryRow(r.Context(), "SELECT tools FROM bot_plugins WHERE workspace_id=$1 AND id=$2", who.workspace, pluginID).Scan(&toolsRaw); e != nil {
		apiError(w, errInvalid)
		return
	}
	var tools []PluginTool
	if json.Unmarshal(toolsRaw, &tools) != nil {
		apiError(w, errInvalid)
		return
	}
	bots, e := a.bots(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	grants, e := filterPluginGrants(in.Grants, tools, bots)
	if e != nil {
		apiError(w, e)
		return
	}
	grantsJSON, _ := json.Marshal(grants)
	ctx := r.Context()
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		apiError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	tag, e := tx.Exec(ctx, "UPDATE bot_plugins SET name=$3,grants=$4 WHERE workspace_id=$1 AND id=$2 AND tools=$5::jsonb", who.workspace, pluginID, in.Name, grantsJSON, toolsRaw)
	if e == nil && tag.RowsAffected() != 1 {
		e = errConflict
	}
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugin.permissions.updated',$3)", who.workspace, who.subject, pluginID)
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"updated": true})
}
