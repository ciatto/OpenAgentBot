package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/plugavel"
	"github.com/jackc/pgx/v5"
)

const unifiedCallback = "https://agentbot.chat/api/plugins/plugavel/oauth/callback"
const unifiedIssuer = "https://id.ciatto.app"
const unifiedStateTTL = 5 * time.Minute

type unifiedPending struct{ Workspace, Subject, Browser, Verifier, Nonce, Client, Fence string }
type unifiedLink struct{ Subject, Organization, Client, Token string }
type unifiedStatus struct {
	Subject      string `json:"subject"`
	Organization string `json:"organization_id"`
	Capabilities struct {
		AI  bool `json:"ai"`
		MCP bool `json:"mcp_read"`
	} `json:"capabilities"`
}

func unifiedLinkKey(workspace string) string { return "agentbot:plugavel:v1:link:" + digest(workspace) }
func unifiedFenceKey(workspace string) string {
	return "agentbot:plugavel:v1:fence:" + digest(workspace)
}
func unifiedStateKey(state string) string { return "agentbot:plugavel:v1:state:" + digest(state) }
func (a *application) unifiedEnabled() bool {
	return a.cfg.mode == "cloud" && agentBotEnv("AGENTBOT_PLUGAVEL_UNIFIED_ENABLED") == "true" &&
		a.cfg.coreIssuer == unifiedIssuer && a.cfg.coreRedirectURL == "https://agentbot.chat/api/auth/callback"
}

func (a *application) registerUnifiedRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/plugins/plugavel", a.protect(a.owner(a.unifiedStatusHTTP)))
	m.HandleFunc("POST /api/plugins/plugavel/oauth/start", a.protect(a.owner(a.unifiedStartHTTP)))
	m.HandleFunc("GET /api/plugins/plugavel/oauth/callback", a.unifiedCallbackHTTP)
	m.HandleFunc("GET /api/plugins/plugavel/models", a.protect(a.owner(a.unifiedModelsHTTP)))
	m.HandleFunc("PUT /api/plugins/plugavel/bots/{id}/model", a.protect(a.owner(a.unifiedBotSelectHTTP)))
	m.HandleFunc("POST /api/plugins/plugavel/test", a.protect(a.owner(a.unifiedTestHTTP)))
	m.HandleFunc("DELETE /api/plugins/plugavel", a.protect(a.owner(a.unifiedDisconnectHTTP)))
}

func unifiedJSON(ctx context.Context, method, endpoint, mime, bearer string, body io.Reader, out any) (int, error) {
	if endpoint != unifiedIssuer+"/oauth/register" && endpoint != unifiedIssuer+"/oauth/token" && endpoint != unifiedIssuer+"/oauth/revoke" && endpoint != plugavel.Resource {
		return 0, errors.New("invalid fixed Plugável destination")
	}
	if (endpoint == plugavel.Resource && (method != http.MethodGet || bearer == "" || body != nil)) ||
		(endpoint != plugavel.Resource && (method != http.MethodPost || bearer != "")) {
		return 0, errors.New("invalid Plugável request")
	}
	r, e := http.NewRequestWithContext(ctx, method, endpoint, body)
	if e != nil {
		return 0, errors.New("invalid Plugável request")
	}
	r.Header.Set("Accept", "application/json")
	if mime != "" {
		r.Header.Set("Content-Type", mime)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(r)
	if e != nil {
		return 0, errors.New("Plugável service unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, errors.New("Plugável request denied")
	}
	if out != nil {
		b, e := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
		if e != nil || len(b) > 64<<10 || json.Unmarshal(b, out) != nil {
			return resp.StatusCode, errors.New("invalid Plugável response")
		}
	}
	return resp.StatusCode, nil
}

func readUnifiedStatus(ctx context.Context, token string) (unifiedStatus, int, error) {
	var s unifiedStatus
	code, e := unifiedJSON(ctx, http.MethodGet, plugavel.Resource, "", token, nil, &s)
	if e == nil && (code != 200 || s.Subject == "" || s.Organization == "" || len(s.Organization) > 255 || !s.Capabilities.AI || !s.Capabilities.MCP) {
		e = errors.New("Plugável capabilities not verified")
	}
	return s, code, e
}

func (a *application) unifiedStatusHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "no-store")
	enabled := a.unifiedEnabled()
	reason := "disabled"
	connected := false
	if enabled {
		reason = "disconnected"
		raw, e := a.db.Get(r.Context(), unifiedLinkKey(who.workspace))
		if e != nil && !errors.Is(e, errSessionNotFound) {
			reason = "upstream_unverified"
		}
		if e == nil {
			reason = "upstream_unverified"
			var link unifiedLink
			if json.Unmarshal([]byte(raw), &link) == nil && link.Subject == who.subject {
				s, code, err := readUnifiedStatus(r.Context(), link.Token)
				if code == 401 {
					reason = "upstream_unverified"
				}
				if err == nil && s.Subject == link.Subject && s.Organization == link.Organization {
					reason = "connected"
					connected = true
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": enabled, "connected": connected, "reason": reason})
}

func (a *application) unifiedStartHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, code string) {
		writeError(w, status, code, "A autorização unificada não foi iniciada.")
	}
	if !a.unifiedEnabled() {
		fail(503, "PLUGAVEL_DISABLED")
		return
	}
	browser, e := r.Cookie(consoleSessionCookie)
	if e != nil || browser.Value == "" || presentedToken(r.Context(), r, a.sessions) == "" {
		fail(403, "BROWSER_SESSION_REQUIRED")
		return
	}
	if _, e = a.db.Get(r.Context(), unifiedLinkKey(who.workspace)); !errors.Is(e, errSessionNotFound) {
		if e == nil {
			fail(409, "PLUGAVEL_DISCONNECT_FIRST")
		} else {
			fail(503, "PLUGAVEL_STORAGE_FAILED")
		}
		return
	}
	fk := unifiedFenceKey(who.workspace)
	fence, ok, e := a.db.AcquireFence(r.Context(), fk, unifiedStateTTL)
	if e != nil {
		fail(503, "PLUGAVEL_STORAGE_FAILED")
		return
	}
	if !ok {
		fail(409, "PLUGAVEL_PENDING")
		return
	}
	committed := false
	defer func() {
		if !committed {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
			defer cancel()
			_, _ = a.db.ReleaseFence(ctx, fk, fence)
		}
	}()
	if _, e = a.db.Get(r.Context(), unifiedLinkKey(who.workspace)); !errors.Is(e, errSessionNotFound) {
		if e == nil {
			fail(409, "PLUGAVEL_DISCONNECT_FIRST")
		} else {
			fail(503, "PLUGAVEL_STORAGE_FAILED")
		}
		return
	}
	state, e1 := randomURLSafe(32)
	nonce, e2 := randomURLSafe(32)
	verifier, e3 := randomURLSafe(48)
	if e1 != nil || e2 != nil || e3 != nil {
		fail(503, "PLUGAVEL_STATE_FAILED")
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"client_name": "AgentBot", "redirect_uris": []string{unifiedCallback}, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code"}, "response_types": []string{"code"}, "scope": plugavel.Scopes,
	})
	var registration struct {
		ID        string   `json:"client_id"`
		Auth      string   `json:"token_endpoint_auth_method"`
		Redirects []string `json:"redirect_uris"`
	}
	_, e = unifiedJSON(r.Context(), http.MethodPost, unifiedIssuer+"/oauth/register", "application/json", "", bytes.NewReader(payload), &registration)
	if e != nil || registration.ID == "" || len(registration.ID) > 512 || registration.Auth != "none" || len(registration.Redirects) != 1 || registration.Redirects[0] != unifiedCallback {
		// Registration may have committed. Do not repeat it automatically.
		committed = true
		fail(503, "PLUGAVEL_REGISTRATION_UNCONFIRMED")
		return
	}
	p := unifiedPending{who.workspace, who.subject, digest(browser.Value), verifier, nonce, registration.ID, fence}
	b, _ := json.Marshal(p)
	if e = a.db.Set(r.Context(), unifiedStateKey(state), string(b), unifiedStateTTL); e != nil {
		fail(503, "PLUGAVEL_STORAGE_FAILED")
		return
	}
	committed = true
	q := url.Values{"response_type": {"code"}, "client_id": {registration.ID}, "redirect_uri": {unifiedCallback}, "scope": {plugavel.Scopes}, "resource": {plugavel.Resource}, "state": {state}, "nonce": {nonce}, "code_challenge": {pkceChallenge(verifier)}, "code_challenge_method": {"S256"}}
	writeJSON(w, http.StatusOK, map[string]string{"authorize_url": unifiedIssuer + "/oauth/authorize?" + q.Encode()})
}

func (a *application) unifiedCallbackHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	back := func(result string) { http.Redirect(w, r, "/overview?plugavel_unified="+result, http.StatusSeeOther) }
	if !a.unifiedEnabled() {
		back("failed")
		return
	}
	q := r.URL.Query()
	if len(q["state"]) != 1 || len(q["code"]) != 1 || len(q.Get("state")) < 32 || len(q.Get("state")) > 100 ||
		len(q.Get("code")) == 0 || len(q.Get("code")) > 4096 || q.Has("error") ||
		(q.Has("iss") && (len(q["iss"]) != 1 || q.Get("iss") != unifiedIssuer)) {
		back("failed")
		return
	}
	browser, e := r.Cookie(consoleSessionCookie)
	if e != nil || browser.Value == "" {
		back("failed")
		return
	}
	k := unifiedStateKey(q.Get("state"))
	initial, e := a.db.Get(r.Context(), k)
	var p unifiedPending
	if e != nil || json.Unmarshal([]byte(initial), &p) != nil || p.Browser != digest(browser.Value) {
		back("failed")
		return
	}
	who, e := a.validateActorToken(r.Context(), presentedToken(r.Context(), r, a.sessions))
	if e != nil || who.Subject != p.Subject || who.Issuer != unifiedIssuer {
		back("failed")
		return
	}
	m, e := a.activeMembership(r.Context(), who, p.Workspace)
	if e != nil || m.Workspace != p.Workspace || m.Role != "owner" {
		back("failed")
		return
	}
	used, e := a.db.GetAndDelete(r.Context(), k)
	if e != nil || used != initial {
		back("failed")
		return
	}
	fk := unifiedFenceKey(p.Workspace)
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		defer cancel()
		_, _ = a.db.ReleaseFence(ctx, fk, p.Fence)
	}()
	q = url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "redirect_uri": {unifiedCallback}, "client_id": {p.Client}, "code_verifier": {p.Verifier}, "resource": {plugavel.Resource}}
	var token struct {
		Access  string `json:"access_token"`
		ID      string `json:"id_token"`
		Type    string `json:"token_type"`
		Scope   string `json:"scope"`
		Expires int    `json:"expires_in"`
	}
	_, e = unifiedJSON(r.Context(), http.MethodPost, unifiedIssuer+"/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(q.Encode()), &token)
	if e != nil || token.Access == "" || len(token.Access) > 16<<10 || !strings.EqualFold(token.Type, "Bearer") || token.Expires <= 15 || token.Expires > 900 ||
		!unifiedScopesMatch(token.Scope) {
		back("failed")
		return
	}
	issued := time.Now()
	saved := false
	defer func() {
		if saved {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
		defer cancel()
		_ = revokeUnifiedToken(ctx, p.Client, token.Access)
	}()
	if plugavel.New().VerifyConsentIdentity(r.Context(), token.ID, p.Client, p.Nonce, p.Subject) != nil {
		back("failed")
		return
	}
	status, _, e := readUnifiedStatus(r.Context(), token.Access)
	if e != nil || status.Subject != p.Subject {
		back("failed")
		return
	}
	m, e = a.activeMembership(r.Context(), who, p.Workspace)
	if e != nil || m.Workspace != p.Workspace || m.Role != "owner" {
		back("failed")
		return
	}
	b, _ := json.Marshal(unifiedLink{p.Subject, status.Organization, p.Client, token.Access})
	ttl := time.Duration(token.Expires)*time.Second - time.Since(issued) - 10*time.Second
	if ttl <= 0 {
		back("failed")
		return
	}
	saved, e = a.db.CommitFence(r.Context(), fk, p.Fence, unifiedLinkKey(p.Workspace), string(b), ttl)
	if !saved || e != nil {
		back("failed")
		return
	}
	back("connected")
}

func unifiedScopesMatch(scope string) bool {
	values := strings.Fields(scope)
	expected := strings.Fields(plugavel.Scopes)
	if len(values) != len(expected) {
		return false
	}
	seen := make(map[string]bool, len(values))
	for _, s := range values {
		seen[s] = true
	}
	for _, s := range expected {
		if !seen[s] {
			return false
		}
	}
	return true
}

func revokeUnifiedToken(ctx context.Context, client, token string) error {
	q := url.Values{"client_id": {client}, "token": {token}, "token_type_hint": {"access_token"}}
	code, e := unifiedJSON(ctx, http.MethodPost, unifiedIssuer+"/oauth/revoke", "application/x-www-form-urlencoded", "", strings.NewReader(q.Encode()), nil)
	if e != nil {
		return e
	}
	if code != 200 {
		return errors.New("Plugável revocation unconfirmed")
	}
	return nil
}

func (a *application) unifiedDisconnectHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "no-store")
	tx, e := a.db.pool.Begin(r.Context())
	fail := func() {
		writeError(w, 503, "PLUGAVEL_STORAGE_FAILED", "Não foi possível confirmar a desconexão local.")
	}
	if e != nil {
		fail()
		return
	}
	defer tx.Rollback(r.Context())
	lk := unifiedLinkKey(who.workspace)
	if _, e = tx.Exec(r.Context(), "DELETE FROM bot_sessions WHERE key=$1", unifiedFenceKey(who.workspace)); e != nil {
		fail()
		return
	}
	var sealed []byte
	e = tx.QueryRow(r.Context(), "DELETE FROM bot_sessions WHERE key=$1 RETURNING value", lk).Scan(&sealed)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		fail()
		return
	}
	if tx.Commit(r.Context()) != nil {
		fail()
		return
	}
	remote := false
	if len(sealed) > 0 {
		v, e := a.db.open(sealed, lk)
		var link unifiedLink
		if e == nil && json.Unmarshal([]byte(v), &link) == nil && link.Client != "" && link.Token != "" {
			if revokeUnifiedToken(r.Context(), link.Client, link.Token) == nil {
				_, code, _ := readUnifiedStatus(r.Context(), link.Token)
				remote = code == 401
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connected": false, "remote_revoked": remote})
}

func (a *application) unifiedTestHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.unifiedEnabled() {
		writeError(w, 503, "PLUGAVEL_DISABLED", "O teste do Plugável está indisponível.")
		return
	}
	linked, status, err := a.verifiedUnifiedLink(r.Context(), who.workspace, who.subject)
	if err != nil {
		writeError(w, 409, "PLUGAVEL_CONNECTION_UNVERIFIED", "Conecte novamente o workspace antes de testar.")
		return
	}
	client := plugavel.New()
	models, err := client.Models(r.Context(), linked.Token)
	if err != nil || len(models) == 0 || strings.TrimSpace(models[0].ID) == "" {
		writeError(w, 503, "PLUGAVEL_NO_ELIGIBLE_MODEL", "Nenhum modelo do workspace está disponível para o teste.")
		return
	}
	output, err := client.Complete(r.Context(), linked.Token, models[0].ID, []plugavel.Message{{Role: "user", Content: "Reply only with: PLUGAVEL_OK"}})
	if err != nil || strings.TrimSpace(output) == "" {
		writeError(w, 502, "PLUGAVEL_INFERENCE_UNVERIFIED", "A resposta do modelo não confirmou o teste.")
		return
	}
	if _, err = client.GatewayStatus(r.Context(), linked.Token); err != nil {
		writeError(w, 502, "PLUGAVEL_MCP_UNVERIFIED", "O teste da ferramenta de leitura não foi confirmado.")
		return
	}
	writeJSON(w, 200, map[string]any{"ai": true, "mcp_read": true, "model": models[0].ID, "organization_id": status.Organization})
}

// verifiedUnifiedLink is consulted server-side. Persisted values are not
// taken as proof that the grant or its organization is still active.
func (a *application) verifiedUnifiedLink(ctx context.Context, workspace, owner string) (unifiedLink, unifiedStatus, error) {
	var link unifiedLink
	raw, err := a.db.Get(ctx, unifiedLinkKey(workspace))
	if err != nil || json.Unmarshal([]byte(raw), &link) != nil || link.Subject != owner {
		return unifiedLink{}, unifiedStatus{}, errors.New("Plugável workspace connection unavailable")
	}
	status, _, err := readUnifiedStatus(ctx, link.Token)
	if err != nil || status.Subject != link.Subject || status.Organization != link.Organization {
		return unifiedLink{}, unifiedStatus{}, errors.New("Plugável workspace connection unverified")
	}
	return link, status, nil
}

const unifiedProviderID = "plugavel"

func unifiedBotAccount(l unifiedLink) string {
	return digest(l.Subject + "\x00" + l.Organization + "\x00" + l.Client)
}

func (a *application) unifiedModelsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.unifiedEnabled() {
		writeError(w, 503, "PLUGAVEL_DISABLED", "Plugável indisponível.")
		return
	}
	link, _, err := a.verifiedUnifiedLink(r.Context(), who.workspace, who.subject)
	if err != nil {
		writeError(w, 409, "PLUGAVEL_CONNECTION_UNVERIFIED", "Conecte o Plugável deste workspace.")
		return
	}
	models, err := plugavel.New().Models(r.Context(), link.Token)
	if err != nil {
		writeError(w, 503, "PLUGAVEL_MODELS_UNAVAILABLE", "Não foi possível confirmar os modelos deste workspace.")
		return
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

func (a *application) unifiedBotSelectHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.unifiedEnabled() {
		writeError(w, 503, "PLUGAVEL_DISABLED", "Plugável indisponível.")
		return
	}
	var in struct {
		Model string `json:"model"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || strings.TrimSpace(in.Model) != in.Model || in.Model == "" || len(in.Model) > 256 || strings.ContainsAny(in.Model, "\x00\r\n") {
		writeError(w, 400, "PLUGAVEL_MODEL_INVALID", "Selecione um modelo do Plugável.")
		return
	}
	ctx := r.Context()
	var revision int64
	err := a.db.pool.QueryRow(ctx, "SELECT revision FROM bots WHERE workspace_id=$1 AND id=$2 AND status='active'", who.workspace, r.PathValue("id")).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "BOT_NOT_FOUND", "Bot ativo não encontrado.")
		return
	}
	if err != nil {
		writeError(w, 503, "PLUGAVEL_SAVE_FAILED", "A seleção do modelo não foi salva.")
		return
	}
	link, _, err := a.verifiedUnifiedLink(ctx, who.workspace, who.subject)
	if err != nil {
		writeError(w, 409, "PLUGAVEL_CONNECTION_UNVERIFIED", "Conecte o Plugável deste workspace.")
		return
	}
	models, err := plugavel.New().Models(ctx, link.Token)
	if err != nil || !eligibleUnifiedModel(models, in.Model) {
		writeError(w, 409, "PLUGAVEL_MODEL_UNAVAILABLE", "Este modelo não está disponível neste workspace.")
		return
	}
	fail := func() { writeError(w, 503, "PLUGAVEL_SAVE_FAILED", "A seleção do modelo não foi salva.") }
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback(ctx)
	key := unifiedLinkKey(who.workspace)
	var sealed []byte
	err = tx.QueryRow(ctx, "SELECT value FROM bot_sessions WHERE key=$1 AND expires_at>now() FOR UPDATE", key).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, "PLUGAVEL_CONNECTION_UNVERIFIED", "Conecte de novo o Plugável deste workspace.")
		return
	}
	if err != nil {
		fail()
		return
	}
	clear, err := a.db.open(sealed, key)
	var current unifiedLink
	if err != nil || json.Unmarshal([]byte(clear), &current) != nil || current != link {
		writeError(w, 409, "PLUGAVEL_CONNECTION_UNVERIFIED", "A conexão mudou durante a seleção. Tente novamente.")
		return
	}
	tag, err := tx.Exec(ctx, `UPDATE bots b SET provider_id=$1,provider_account_id=$2,model_id=$3,runner_id='',revision=revision+1,updated_at=now()
 WHERE b.workspace_id=$4 AND b.id=$5 AND b.status='active' AND b.revision=$6 AND EXISTS(
 SELECT 1 FROM bot_workspace_members m JOIN bot_workspaces w ON w.id=m.workspace_id
 WHERE m.workspace_id=b.workspace_id AND w.status='active' AND m.issuer=$7 AND m.subject=$8 AND m.status='active' AND m.role='owner')`,
		unifiedProviderID, unifiedBotAccount(link), in.Model, who.workspace, r.PathValue("id"), revision, unifiedIssuer, who.subject)
	if err != nil {
		fail()
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, 409, "BOT_VERSION_CONFLICT", "O perfil mudou ou seu acesso não pôde ser confirmado. Reabra o bot antes de tentar novamente.")
		return
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'plugavel.bot_model.selected',$3)", who.workspace, who.subject, r.PathValue("id")); err != nil {
		fail()
		return
	}
	if tx.Commit(ctx) != nil {
		fail()
		return
	}
	writeJSON(w, 200, map[string]string{"provider_id": unifiedProviderID, "model_id": in.Model})
}

func eligibleUnifiedModel(models []plugavel.Model, id string) bool {
	if id == "" {
		return false
	}
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	return false
}

// This pilot executes plain text only, with one explicit fixed read-only
// MCP command. Do not upload internal planner prompts, history, private files,
// or automatically dispatch model-generated tool requests through this lane.
func (a *application) runUnifiedTask(ctx context.Context, t task, bot Bot) (taskVerification, error) {
	invalid := func() (taskVerification, error) {
		return taskVerification{Summary: "Confira a conexão Plugável e o modelo selecionado neste bot."}, errors.New("selected Plugável connection unavailable")
	}
	if !a.unifiedEnabled() || t.ProviderID != unifiedProviderID || bot.ProviderID != unifiedProviderID ||
		bot.ID != t.BotID || t.ModelID == "" || bot.ModelID != t.ModelID || t.Callback || t.Depth != 0 || t.SenderID != "" || t.Goal {
		return invalid()
	}
	raw, err := a.db.open(t.Session, t.Workspace+":"+t.ID)
	if err != nil {
		return invalid()
	}
	who, err := a.actorForWorkspaceSession(ctx, raw, t.Workspace)
	if err != nil || who.role != "owner" {
		return invalid()
	}
	members, _, err := a.channel(ctx, t.Workspace, t.Channel)
	if err != nil || !runtimeV2ChannelAllowsBot(t.Channel, bot.ID, members) {
		return invalid()
	}
	link, _, err := a.verifiedUnifiedLink(ctx, t.Workspace, who.subject)
	if err != nil || unifiedBotAccount(link) != bot.ProviderAccountID {
		return invalid()
	}
	client := plugavel.New()
	var output string
	if strings.TrimSpace(t.Input) == "/plugavel status" {
		if _, err = client.GatewayStatus(ctx, link.Token); err != nil {
			return taskVerification{Summary: "A ferramenta MCP de leitura não confirmou a chamada."}, err
		}
		output = "Plugável: a ferramenta MCP de leitura respondeu."
	} else {
		models, e := client.Models(ctx, link.Token)
		if e != nil || !eligibleUnifiedModel(models, t.ModelID) {
			return invalid()
		}
		output, e = client.Complete(ctx, link.Token, t.ModelID, []plugavel.Message{{Role: "user", Content: t.Input}})
		if e != nil {
			return taskVerification{Summary: "O modelo do Plugável não confirmou a resposta."}, e
		}
	}
	if a.taskReplyVisible(ctx, t) {
		m := Message{ID: newID("msg"), Channel: t.Channel, ThreadID: normalizeThreadID(t.ThreadID), SenderID: bot.ID, Name: bot.Name, Role: "bot", Content: output, Status: "complete", TaskID: t.ID, At: time.Now().UTC()}
		if err = a.persistMessage(ctx, t, &m); err != nil {
			return taskVerification{}, err
		}
	}
	return taskVerification{Outcome: "completed", Summary: "Resposta do Plugável confirmada."}, nil
}
