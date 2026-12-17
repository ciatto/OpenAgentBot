package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/installconfig"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

func (a *application) visionOAuthConfig(r *http.Request) (mcpbridge.VisionOAuthConfig, bool) {
	cfg := mcpbridge.VisionOAuthConfig{ClientID: a.cfg.visionOAuthClientID, RedirectURI: a.cfg.visionOAuthRedirectURL}
	if a.cfg.mode != "local" || strings.TrimRight(a.cfg.coreIssuer, "/") != mcpbridge.VisionCoreIssuer ||
		!installconfig.DirectLocalRequest(r) || r.TLS != nil || !cfg.Valid() {
		return cfg, false
	}
	u, _ := url.Parse(cfg.RedirectURI)
	_, port, err := net.SplitHostPort(a.cfg.addr)
	return cfg, err == nil && port == u.Port() && r.Host == u.Host
}
func (a *application) visionOAuthOwner(ctx context.Context, who actor) (mcpbridge.VisionOAuthOwner, error) {
	if who.role != "owner" || a.db == nil || who.session == "" {
		return mcpbridge.VisionOAuthOwner{}, errors.New("vision authorization denied")
	}
	id, err := verifyHumanToken(ctx, a.cfg, who.token)
	if err != nil || id.Subject != who.subject {
		return mcpbridge.VisionOAuthOwner{}, errors.New("vision Core authorization denied")
	}
	var org string
	if err = a.db.pool.QueryRow(ctx, "SELECT organization_id FROM bot_workspaces WHERE id=$1 AND status='active'", who.workspace).Scan(&org); err != nil || org == "" || org == "local_org" {
		return mcpbridge.VisionOAuthOwner{}, errors.New("vision organization denied")
	}
	return mcpbridge.VisionOAuthOwner{Workspace: who.workspace, Subject: who.subject, Session: who.session, Organization: org}, nil
}
func visionOAuthNoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}
func (a *application) visionOAuthStartHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	visionOAuthNoStore(w)
	cfg, ok := a.visionOAuthConfig(r)
	if !ok {
		writeError(w, 409, "VISION_OAUTH_LOCAL_CLIENT_REQUIRED", "Configure o cliente público Router OAuth desta instalação local.")
		return
	}
	var input struct{}
	if readBody(w, r, &input) != nil {
		apiError(w, errInvalid)
		return
	}
	owner, err := a.visionOAuthOwner(r.Context(), who)
	if err != nil {
		writeError(w, 403, "VISION_OAUTH_DENIED", "Identidade Core e organização ativas são necessárias.")
		return
	}
	target, err := a.visionOAuth.Begin(owner, cfg)
	if err != nil {
		writeError(w, 409, "VISION_OAUTH_PENDING", "Já existe uma autorização pendente ou temporariamente indisponível.")
		return
	}
	writeJSON(w, 200, map[string]string{"authorize_url": target})
}
func (a *application) visionOAuthCallbackHTTP(w http.ResponseWriter, r *http.Request) {
	visionOAuthNoStore(w)
	// Fixed local page; no tokens, state or provider error details in redirects.
	fail := func() { http.Redirect(w, r, "/?vision_oauth=denied", http.StatusSeeOther) }
	cfg, ok := a.visionOAuthConfig(r)
	if !ok {
		fail()
		return
	}
	who, err := a.authenticate(r)
	if err != nil {
		fail()
		return
	}
	owner, err := a.visionOAuthOwner(r.Context(), who)
	if err != nil {
		fail()
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 8192 {
		fail()
		return
	}
	for _, name := range []string{"state", "code", "iss", "error"} {
		if len(q[name]) > 1 {
			fail()
			return
		}
	}
	code := q.Get("code")
	if q.Has("error") {
		code = ""
	}
	err = a.visionOAuth.Complete(r.Context(), owner, cfg, q.Get("state"), code, q.Get("iss"), func(ctx context.Context, form url.Values, client string) (mcpbridge.VisionOAuthToken, error) {
		token, err := oauthTokenRequest(ctx, mcpbridge.VisionCoreIssuer+"/oauth/token", form, client, "", "none")
		return mcpbridge.VisionOAuthToken{AccessToken: token.AccessToken, Scope: token.Scope, TokenType: token.TokenType, ExpiresIn: token.ExpiresIn}, err
	})
	if err != nil {
		fail()
		return
	}
	http.Redirect(w, r, "/?vision_oauth=ready", http.StatusSeeOther)
}
func (a *application) visionOAuthStatusHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	visionOAuthNoStore(w)
	if _, ok := a.visionOAuthConfig(r); !ok {
		writeJSON(w, 200, map[string]bool{"configured": false, "ready": false})
		return
	}
	owner, err := a.visionOAuthOwner(r.Context(), who)
	if err != nil {
		writeError(w, 403, "VISION_OAUTH_DENIED", "Identidade Core e organização ativas são necessárias.")
		return
	}
	writeJSON(w, 200, map[string]bool{"configured": true, "ready": a.visionOAuth.Ready(owner)})
}
func (a *application) visionOAuthRevokeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	visionOAuthNoStore(w)
	if _, ok := a.visionOAuthConfig(r); !ok {
		writeError(w, 403, "VISION_OAUTH_DENIED", "Autorização local indisponível.")
		return
	}
	owner, err := a.visionOAuthOwner(r.Context(), who)
	if err != nil {
		writeError(w, 403, "VISION_OAUTH_DENIED", "Identidade Core e organização ativas são necessárias.")
		return
	}
	// This cancels acquisition only; the task's separate active grant is
	// revoked through the existing BoundVisionRegistry and visible extension.
	a.visionOAuth.Revoke(owner)
	writeJSON(w, 200, map[string]bool{"ready": false})
}
