package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	consoleOIDCStateCookie = "ciatto_ai_oidc_state"
	oidcStateTTL           = 10 * time.Minute
)

type oidcDiscovery struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
}

type oidcState struct {
	Verifier        string `json:"verifier"`
	ReturnTo        string `json:"return_to"`
	TenantID        string `json:"tenant_id,omitempty"`
	Mobile          bool   `json:"mobile,omitempty"`
	MobileChallenge string `json:"mobile_challenge,omitempty"`
}

type oidcTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
}

func consoleAuthConfigHandler(cfg config) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"oidc_enabled":   cfg.oidcEnabled(),
			"manual_enabled": cfg.environment != "production" || cfg.allowManualAuth,
			"local_mode":     cfg.isLocalOrHybrid(),
			"mode":           cfg.mode,
		})
	}
}

func consoleAuthVerifyHandler(cfg config, store sessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cfg.environment == "production" && !cfg.allowManualAuth {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "Manual credential login is disabled.")
			return
		}
		var payload struct {
			Token    string `json:"token"`
			Remember bool   `json:"remember"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&payload); err != nil || strings.TrimSpace(payload.Token) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_TOKEN", "Access token é obrigatório.")
			return
		}
		token := strings.TrimSpace(payload.Token)
		// Manual auth intentionally has no shared-secret bypass. Only a real,
		// short-lived Ciatto Account access token for this Bot client, confirmed
		// by Core, can establish a session. Workspace access is decided later by
		// membership. A client_secret is never a bearer token.
		if _, err := verifyHumanToken(r.Context(), cfg, token); err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Access token Ciatto Account inválido ou expirado.")
			return
		}
		id, ttl, err := createSession(r.Context(), store, token, payload.Remember)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "A sessão não pôde ser criada.")
			return
		}
		setSessionCookie(w, r, id, ttl, payload.Remember)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "principal": "ciatto-core", "role": "authenticated_operator"})
	}
}

func consoleAuthSessionHandler(cfg config, store sessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := presentedToken(r.Context(), r, store)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Sessão não encontrada.")
			return
		}
		if _, err := verifyHumanToken(r.Context(), cfg, token); err != nil {
			clearSessionCookie(w, r, store)
			writeError(w, http.StatusUnauthorized, "SESSION_EXPIRED", "Sessão expirada ou revogada.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "principal": "ciatto-core", "role": "authenticated_operator"})
	}
}

func consoleAuthLogoutHandler(store sessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		clearSessionCookie(w, r, store)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func consoleOIDCLoginHandler(cfg config, store sessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !cfg.oidcEnabled() {
			writeError(w, http.StatusServiceUnavailable, "OIDC_NOT_CONFIGURED", "Ciatto Account login is not configured.")
			return
		}
		discovery, err := discoverOIDC(r.Context(), cfg)
		if err != nil {
			writeError(w, http.StatusBadGateway, "OIDC_DISCOVERY_FAILED", "Ciatto Account discovery is temporarily unavailable.")
			return
		}
		state, err := randomID(24)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "OIDC_STATE_FAILED", "Authentication state could not be created.")
			return
		}
		verifier, err := randomID(48)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "OIDC_STATE_FAILED", "Authentication state could not be created.")
			return
		}
		returnTo := safeReturnTo(r.URL.Query().Get("return_to"))
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		payload, _ := json.Marshal(oidcState{Verifier: verifier, ReturnTo: returnTo, TenantID: tenantID})
		if err := store.Set(r.Context(), oidcStateKey(state), string(payload), oidcStateTTL); err != nil {
			writeError(w, http.StatusServiceUnavailable, "OIDC_STATE_FAILED", "Authentication state could not be persisted.")
			return
		}
		setOIDCStateCookie(w, r, state)
		challenge := sha256.Sum256([]byte(verifier))
		query := url.Values{
			"response_type":         {"code"},
			"client_id":             {cfg.coreClientID},
			"redirect_uri":          {cfg.coreRedirectURL},
			"scope":                 {cfg.coreScopes},
			"state":                 {state},
			"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
			"code_challenge_method": {"S256"},
		}
		http.Redirect(w, r, discovery.AuthorizationEndpoint+"?"+query.Encode(), http.StatusFound)
	}
}

func consoleOIDCCallbackHandler(cfg config, store sessionStore, onboarding ...func(context.Context, humanIdentity) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !cfg.oidcEnabled() {
			writeError(w, http.StatusServiceUnavailable, "OIDC_NOT_CONFIGURED", "Ciatto Account login is not configured.")
			return
		}
		stateID := strings.TrimSpace(r.URL.Query().Get("state"))
		code := strings.TrimSpace(r.URL.Query().Get("code"))
		if stateID == "" || code == "" {
			writeError(w, http.StatusBadRequest, "OIDC_CALLBACK_INVALID", "The authentication callback is incomplete.")
			return
		}
		if !requestOwnsOIDCState(r, stateID) {
			writeError(w, http.StatusBadRequest, "OIDC_STATE_INVALID", "Authentication state does not belong to this browser.")
			return
		}
		clearOIDCStateCookie(w, r)
		raw, err := store.Get(r.Context(), oidcStateKey(stateID))
		if err != nil {
			writeError(w, http.StatusBadRequest, "OIDC_STATE_INVALID", "Authentication state expired or is invalid.")
			return
		}
		_ = store.Delete(r.Context(), oidcStateKey(stateID))
		var state oidcState
		if err := json.Unmarshal([]byte(raw), &state); err != nil || state.Verifier == "" {
			writeError(w, http.StatusBadRequest, "OIDC_STATE_INVALID", "Authentication state is invalid.")
			return
		}
		discovery, err := discoverOIDC(r.Context(), cfg)
		if err != nil {
			writeError(w, http.StatusBadGateway, "OIDC_DISCOVERY_FAILED", "Ciatto Account discovery is temporarily unavailable.")
			return
		}
		form := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"redirect_uri":  {cfg.coreRedirectURL},
			"client_id":     {cfg.coreClientID},
			"client_secret": {cfg.coreClientSecret},
			"code_verifier": {state.Verifier},
		}
		human, err := exchangeOIDCToken(r.Context(), discovery.TokenEndpoint, form)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "OIDC_TOKEN_REJECTED", "Ciatto Account rejected the authentication exchange.")
			return
		}
		// Core confirms the human independently of the AI Gateway.
		identity, err := verifyHumanToken(r.Context(), cfg, human.AccessToken)
		if err != nil {
			if errors.Is(err, errCoreUnavailable) {
				writeError(w, http.StatusServiceUnavailable, "CORE_AUTH_UNAVAILABLE", "Ciatto Account está temporariamente indisponível.")
				return
			}
			writeError(w, http.StatusForbidden, "OIDC_ACCESS_DENIED", "A Ciatto Account não confirmou esta sessão.")
			return
		}
		// Provision only from this verified, state-bound web login and never
		// from background authorization, mobile handoff, or a tenant hint.
		if !state.Mobile && state.TenantID == "" && len(onboarding) > 0 {
			if err := onboarding[0](r.Context(), identity); err != nil {
				if errors.Is(err, errWorkspaceAccess) {
					writeError(w, http.StatusForbidden, "WORKSPACE_ACCESS_REQUIRED", "Confirme o e-mail da sua Conta Ciatto ou use um convite ativo para acessar o AgentBot.")
					return
				}
				writeError(w, http.StatusServiceUnavailable, "WORKSPACE_SETUP_UNAVAILABLE", "Não foi possível preparar seu workspace. Tente entrar novamente.")
				return
			}
		}
		id, ttl, err := createOIDCSessionForTenant(r.Context(), store, human.AccessToken, human.RefreshToken, human.ExpiresIn, state.TenantID, true)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "A sessão não pôde ser criada.")
			return
		}
		if state.Mobile {
			handoff, handoffErr := randomID(32)
			handoffPayload, _ := json.Marshal(mobileHandoff{SessionID: id, Challenge: state.MobileChallenge})
			if handoffErr != nil || store.Set(r.Context(), mobileHandoffKey(handoff), string(handoffPayload), mobileHandoffTTL) != nil {
				_ = store.Delete(r.Context(), sessionKey(id))
				writeError(w, http.StatusServiceUnavailable, "HANDOFF_UNAVAILABLE", "A sessão móvel não pôde ser concluída.")
				return
			}
			callback, _ := url.Parse(mobileAuthCallback)
			query := callback.Query()
			query.Set("code", handoff)
			callback.RawQuery = query.Encode()
			http.Redirect(w, r, callback.String(), http.StatusFound)
			return
		}
		setSessionCookie(w, r, id, ttl, true)
		http.Redirect(w, r, safeReturnTo(state.ReturnTo), http.StatusFound)
	}
}

func setOIDCStateCookie(w http.ResponseWriter, r *http.Request, stateID string) {
	http.SetCookie(w, &http.Cookie{
		Name:     consoleOIDCStateCookie,
		Value:    stateID,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oidcStateTTL.Seconds()),
		Expires:  time.Now().Add(oidcStateTTL),
	})
}

func clearOIDCStateCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     consoleOIDCStateCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
}

func requestOwnsOIDCState(r *http.Request, stateID string) bool {
	stateID = strings.TrimSpace(stateID)
	if stateID == "" {
		return false
	}
	cookie, err := r.Cookie(consoleOIDCStateCookie)
	if err != nil {
		return false
	}
	cookieState := strings.TrimSpace(cookie.Value)
	if len(cookieState) != len(stateID) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookieState), []byte(stateID)) == 1
}

func refreshOIDCToken(ctx context.Context, cfg config, refreshToken string) (oidcTokenResponse, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return oidcTokenResponse{}, errors.New("refresh token missing")
	}
	discovery, err := discoverOIDC(ctx, cfg)
	if err != nil {
		return oidcTokenResponse{}, err
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {cfg.coreClientID},
		"client_secret": {cfg.coreClientSecret},
	}
	return exchangeOIDCToken(ctx, discovery.TokenEndpoint, form)
}

func refreshDelegatedOIDCToken(ctx context.Context, cfg config, refreshToken, tenantID string) (oidcTokenResponse, error) {
	human, err := refreshOIDCToken(ctx, cfg, refreshToken)
	if err != nil {
		return oidcTokenResponse{}, err
	}
	// The refreshed human token stays inside the Bot BFF (Core-verified for
	// identity only); AI calls use the separate service credential.
	if human.RefreshToken == "" {
		human.RefreshToken = refreshToken
	}
	return human, nil
}

func exchangeOIDCToken(ctx context.Context, endpoint string, form url.Values) (oidcTokenResponse, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return oidcTokenResponse{}, errors.New("token endpoint missing")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return oidcTokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return oidcTokenResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return oidcTokenResponse{}, fmt.Errorf("token endpoint returned status %d", resp.StatusCode)
	}
	var tokenResponse oidcTokenResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tokenResponse); err != nil {
		return oidcTokenResponse{}, err
	}
	if strings.TrimSpace(tokenResponse.AccessToken) == "" {
		return oidcTokenResponse{}, errors.New("access token missing")
	}
	return tokenResponse, nil
}

func discoverOIDC(ctx context.Context, cfg config) (oidcDiscovery, error) {
	issuer := strings.TrimRight(strings.TrimSpace(cfg.coreIssuer), "/")
	if issuer == "" {
		return oidcDiscovery{}, errors.New("issuer missing")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return oidcDiscovery{}, err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return oidcDiscovery{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oidcDiscovery{}, fmt.Errorf("discovery status %d", resp.StatusCode)
	}
	var discovery oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&discovery); err != nil {
		return oidcDiscovery{}, err
	}
	if discovery.AuthorizationEndpoint == "" || discovery.TokenEndpoint == "" {
		return oidcDiscovery{}, errors.New("incomplete discovery")
	}
	return discovery, nil
}

func safeReturnTo(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return "/overview"
	}
	return value
}
