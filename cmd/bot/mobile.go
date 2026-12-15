package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	mobileAuthCallback = "ciatto://auth"
	mobileHandoffTTL   = 2 * time.Minute
)

type mobileHandoff struct {
	SessionID string `json:"session_id"`
	Challenge string `json:"challenge"`
}

func mobileHandoffKey(code string) string {
	return "ciatto-bot:mobile:handoff:" + strings.TrimSpace(code)
}

func mobileOIDCLoginHandler(cfg config, store sessionStore) http.HandlerFunc {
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
		stateID, err := randomID(24)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "OIDC_STATE_FAILED", "Authentication state could not be created.")
			return
		}
		verifier, err := randomID(48)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "OIDC_STATE_FAILED", "Authentication state could not be created.")
			return
		}
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		mobileChallenge := strings.TrimSpace(r.URL.Query().Get("code_challenge"))
		if len(mobileChallenge) < 32 || len(mobileChallenge) > 128 {
			writeError(w, http.StatusBadRequest, "INVALID_MOBILE_CHALLENGE", "Mobile authentication challenge is invalid.")
			return
		}
		payload, _ := json.Marshal(oidcState{Verifier: verifier, TenantID: tenantID, Mobile: true, MobileChallenge: mobileChallenge})
		if err := store.Set(r.Context(), oidcStateKey(stateID), string(payload), oidcStateTTL); err != nil {
			writeError(w, http.StatusServiceUnavailable, "OIDC_STATE_FAILED", "Authentication state could not be persisted.")
			return
		}
		setOIDCStateCookie(w, r, stateID)
		challenge := sha256.Sum256([]byte(verifier))
		query := url.Values{
			"response_type":         {"code"},
			"client_id":             {cfg.coreClientID},
			"redirect_uri":          {cfg.coreRedirectURL},
			"scope":                 {cfg.coreScopes},
			"state":                 {stateID},
			"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
			"code_challenge_method": {"S256"},
		}
		http.Redirect(w, r, discovery.AuthorizationEndpoint+"?"+query.Encode(), http.StatusFound)
	}
}

func mobileAuthExchangeHandler(cfg config, sessions *managedSessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Code     string `json:"code"`
			Verifier string `json:"code_verifier"`
		}
		if err := readBody(w, r, &payload); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_HANDOFF", "Authentication handoff is invalid.")
			return
		}
		code := strings.TrimSpace(payload.Code)
		if len(code) < 16 || len(code) > 256 {
			writeError(w, http.StatusBadRequest, "INVALID_HANDOFF", "Authentication handoff is invalid.")
			return
		}
		handoffKey := mobileHandoffKey(code)
		raw, err := sessions.Get(r.Context(), handoffKey)
		if errors.Is(err, errSessionNotFound) {
			writeError(w, http.StatusUnauthorized, "HANDOFF_EXPIRED", "Authentication handoff expired. Sign in again.")
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "HANDOFF_UNAVAILABLE", "Authentication handoff is temporarily unavailable.")
			return
		}
		var handoff mobileHandoff
		if json.Unmarshal([]byte(raw), &handoff) != nil || handoff.SessionID == "" || handoff.Challenge == "" {
			writeError(w, http.StatusUnauthorized, "HANDOFF_INVALID", "Authentication handoff is invalid.")
			return
		}
		verifier := strings.TrimSpace(payload.Verifier)
		challenge := sha256.Sum256([]byte(verifier))
		computed := base64.RawURLEncoding.EncodeToString(challenge[:])
		if verifier == "" || subtle.ConstantTimeCompare([]byte(computed), []byte(handoff.Challenge)) != 1 {
			writeError(w, http.StatusUnauthorized, "HANDOFF_VERIFIER_INVALID", "Authentication handoff verifier is invalid.")
			return
		}
		sessionID := strings.TrimSpace(handoff.SessionID)
		token, err := sessions.ResolveAccessToken(r.Context(), sessionID)
		if errors.Is(err, errCoreUnavailable) {
			writeError(w, http.StatusServiceUnavailable, "CORE_AUTH_UNAVAILABLE", "Ciatto Account is temporarily unavailable. Try again.")
			return
		}
		if errors.Is(err, errHumanRejected) || errors.Is(err, errSessionNotFound) || errors.Is(err, errSessionExpired) {
			_ = sessions.RevokeSession(r.Context(), sessionID)
			writeError(w, http.StatusUnauthorized, "SESSION_EXPIRED", "Session is unavailable. Sign in again.")
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "Session validation is temporarily unavailable.")
			return
		}
		if _, err := verifyHumanToken(r.Context(), cfg, token); err != nil {
			if errors.Is(err, errCoreUnavailable) {
				writeError(w, http.StatusServiceUnavailable, "CORE_AUTH_UNAVAILABLE", "Ciatto Account is temporarily unavailable. Try again.")
				return
			}
			if errors.Is(err, errHumanRejected) {
				_ = sessions.RevokeSession(r.Context(), sessionID)
				writeError(w, http.StatusUnauthorized, "SESSION_EXPIRED", "Session is unavailable. Sign in again.")
				return
			}
			writeError(w, http.StatusServiceUnavailable, "CORE_AUTH_UNAVAILABLE", "Ciatto Account is temporarily unavailable. Try again.")
			return
		}
		session, err := loadConsoleSession(r.Context(), sessions, sessionID)
		if errors.Is(err, errSessionNotFound) || errors.Is(err, errSessionExpired) {
			writeError(w, http.StatusUnauthorized, "SESSION_EXPIRED", "Session is unavailable. Sign in again.")
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "Session validation is temporarily unavailable.")
			return
		}
		consumed, err := sessions.GetAndDelete(r.Context(), handoffKey)
		if errors.Is(err, errSessionNotFound) {
			writeError(w, http.StatusUnauthorized, "HANDOFF_EXPIRED", "Authentication handoff expired or was already used.")
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "HANDOFF_UNAVAILABLE", "Authentication handoff could not be completed. Try again.")
			return
		}
		if consumed != raw {
			writeError(w, http.StatusUnauthorized, "HANDOFF_INVALID", "Authentication handoff changed during exchange.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"session_token": sessionID,
			"expires_at":    session.ExpiresAt,
			"identity":      displayIdentityFromValidatedToken(token),
		})
	}
}

func mobileBearerSessionID(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(value) < 8 || !strings.EqualFold(value[:7], "Bearer ") {
		return ""
	}
	id := strings.TrimSpace(value[7:])
	if len(id) < 16 || len(id) > 256 || strings.ContainsAny(id, " \t\r\n") {
		return ""
	}
	return id
}

func (a *application) authenticateMobile(r *http.Request) (actor, error) {
	return a.actorForSession(r.Context(), mobileBearerSessionID(r))
}

func (a *application) protectMobile(fn func(http.ResponseWriter, *http.Request, actor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, err := a.authenticateMobile(r)
		if err != nil {
			writeActorError(w, err)
			return
		}
		fn(w, r, who)
	}
}

func (a *application) mobileSessionHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"version":      version,
		"workspace_id": who.workspace,
		"role":         who.role,
		"identity":     displayIdentityFromValidatedToken(who.token),
	})
}

func (a *application) mobileLogoutHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	if err := a.sessions.RevokeSession(r.Context(), who.session); err != nil {
		writeError(w, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "Não foi possível encerrar a sessão.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *application) mobileRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/mobile/v1/auth/login", mobileOIDCLoginHandler(a.cfg, a.sessions))
	m.HandleFunc("POST /api/mobile/v1/auth/exchange", mobileAuthExchangeHandler(a.cfg, a.sessions))
	m.HandleFunc("GET /api/mobile/v1/session", a.protectMobile(a.mobileSessionHTTP))
	m.HandleFunc("POST /api/mobile/v1/auth/logout", a.protectMobile(a.mobileLogoutHTTP))

	m.HandleFunc("GET /api/mobile/v1/workspace", a.protectMobile(a.snapshot))
	m.HandleFunc("GET /api/mobile/v1/hq", a.protectMobile(a.hqHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots", a.protectMobile(a.saveBotHTTP))
	m.HandleFunc("POST /api/mobile/v1/groups", a.protectMobile(a.saveGroupHTTP))
	m.HandleFunc("GET /api/mobile/v1/messages", a.protectMobile(a.messagesHTTP))
	m.HandleFunc("POST /api/mobile/v1/messages", a.protectMobile(a.sendHTTP))
	m.HandleFunc("GET /api/mobile/v1/events", a.protectMobile(a.eventsHTTP))
	m.HandleFunc("GET /api/mobile/v1/tasks/{id}/telemetry", a.protectMobile(a.taskTelemetryHTTP))
	m.HandleFunc("POST /api/mobile/v1/tasks/{id}/feedback", a.protectMobile(a.responseFeedbackHTTP))
	m.HandleFunc("POST /api/mobile/v1/tasks/{id}/cancel", a.protectMobile(a.cancelHTTP))
	m.HandleFunc("POST /api/mobile/v1/approvals/{id}/{action}", a.protectMobile(a.owner(a.approvalActionHTTP)))

	m.HandleFunc("GET /api/mobile/v1/schedules", a.protectMobile(a.schedulesHTTP))
	m.HandleFunc("POST /api/mobile/v1/schedules", a.protectMobile(a.saveScheduleHTTP))
	m.HandleFunc("POST /api/mobile/v1/schedules/preview", a.protectMobile(a.previewScheduleHTTP))
	m.HandleFunc("POST /api/mobile/v1/schedules/{id}/{action}", a.protectMobile(a.scheduleActionHTTP))

	// OpenBot Parity v2.0 mobile routes
	m.HandleFunc("GET /api/mobile/v1/providers", a.protectMobile(a.providersHTTP))
	m.HandleFunc("POST /api/mobile/v1/providers/codex/install", a.protectMobile(a.owner(a.installCodexHTTP)))
	m.HandleFunc("POST /api/mobile/v1/providers/{provider}/accounts", a.protectMobile(a.owner(a.saveProviderAccountHTTP)))
	m.HandleFunc("DELETE /api/mobile/v1/providers/{provider}/accounts/{id}", a.protectMobile(a.owner(a.deleteProviderAccountHTTP)))
	m.HandleFunc("POST /api/mobile/v1/providers/{provider}/accounts/{id}/signin", a.protectMobile(a.owner(a.signInProviderAccountHTTP)))
	m.HandleFunc("POST /api/mobile/v1/providers/{provider}/accounts/{id}/test", a.protectMobile(a.testProviderAccountHTTP))

	m.HandleFunc("POST /api/mobile/v1/bots/generate-profile", a.protectMobile(a.generateBotProfileHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/compact", a.protectMobile(a.compactBotContextHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/reset-context", a.protectMobile(a.resetBotContextHTTP))
	m.HandleFunc("GET /api/mobile/v1/bots/{id}/threads", a.protectMobile(a.botThreadsHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/threads", a.protectMobile(a.createBotThreadHTTP))
	m.HandleFunc("POST /api/mobile/v1/threads/{id}/archive", a.protectMobile(a.archiveThreadHTTP))
	m.HandleFunc("GET /api/mobile/v1/bots/{id}/files", a.protectMobile(a.botFilesHTTP))
	m.HandleFunc("GET /api/mobile/v1/bots/{id}/files/content", a.protectMobile(a.botFileContentHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/files/upload", a.protectMobile(a.botFileUploadHTTP))
	m.HandleFunc("GET /api/mobile/v1/bots/{id}/git-diff", a.protectMobile(a.botGitDiffHTTP))

	m.HandleFunc("GET /api/mobile/v1/queue", a.protectMobile(a.queueListHTTP))
	m.HandleFunc("POST /api/mobile/v1/queue", a.protectMobile(a.queueEnqueueOrSteerHTTP))
	m.HandleFunc("POST /api/mobile/v1/queue/{id}/{action}", a.protectMobile(a.queueItemActionHTTP))
	m.HandleFunc("DELETE /api/mobile/v1/queue/{id}", a.protectMobile(a.queueDeleteHTTP))

	m.HandleFunc("GET /api/mobile/v1/messages/search", a.protectMobile(a.searchMessagesHTTP))
	m.HandleFunc("POST /api/mobile/v1/messages/{id}/react", a.protectMobile(a.reactMessageHTTP))
	m.HandleFunc("POST /api/mobile/v1/messages/{id}/pin", a.protectMobile(a.pinMessageHTTP))
	m.HandleFunc("DELETE /api/mobile/v1/messages/{id}", a.protectMobile(a.deleteMessageHTTP))
	m.HandleFunc("POST /api/mobile/v1/messages/{id}/save-skill", a.protectMobile(a.saveSkillFromMessageHTTP))
	m.HandleFunc("POST /api/mobile/v1/channels/{id}/read", a.protectMobile(a.markChannelReadHTTP))

	m.HandleFunc("GET /api/mobile/v1/folders", a.protectMobile(a.foldersHTTP))
	m.HandleFunc("POST /api/mobile/v1/folders", a.protectMobile(a.saveFolderHTTP))
	m.HandleFunc("DELETE /api/mobile/v1/folders/{id}", a.protectMobile(a.deleteFolderHTTP))
	m.HandleFunc("GET /api/mobile/v1/workspace/settings", a.protectMobile(a.workspaceSettingsHTTP))
	m.HandleFunc("POST /api/mobile/v1/workspace/settings", a.protectMobile(a.owner(a.saveWorkspaceSettingsHTTP)))

	m.HandleFunc("GET /api/mobile/v1/runners", a.protectMobile(a.listRunnersHTTP))
	m.HandleFunc("POST /api/mobile/v1/runners/pair", a.protectMobile(a.owner(a.pairRunnerHTTP)))
	m.HandleFunc("DELETE /api/mobile/v1/runners/{id}", a.protectMobile(a.owner(a.deleteRunnerHTTP)))

	// OpenBot Parity Phase 4-7 mobile routes
	m.HandleFunc("GET /api/mobile/v1/bots/{id}/browser/status", a.protectMobile(a.browserStatusHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/browser/open", a.protectMobile(a.browserOpenHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/browser/navigate", a.protectMobile(a.browserNavigateHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/browser/action", a.protectMobile(a.browserActionHTTP))
	m.HandleFunc("GET /api/mobile/v1/bots/{id}/browser/screenshot", a.protectMobile(a.browserScreenshotHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/browser/close", a.protectMobile(a.browserCloseHTTP))
	m.HandleFunc("POST /api/mobile/v1/bots/{id}/browser/autofill", a.protectMobile(a.owner(a.browserAutofillHTTP)))
	m.HandleFunc("GET /api/mobile/v1/vault", a.protectMobile(a.owner(a.vaultListHTTP)))
	m.HandleFunc("POST /api/mobile/v1/vault", a.protectMobile(a.owner(a.vaultSaveHTTP)))
	m.HandleFunc("DELETE /api/mobile/v1/vault/{id}", a.protectMobile(a.owner(a.vaultDeleteHTTP)))

	m.HandleFunc("GET /api/mobile/v1/workflows", a.protectMobile(a.workflowsListHTTP))
	m.HandleFunc("POST /api/mobile/v1/workflows", a.protectMobile(a.workflowSaveHTTP))
	m.HandleFunc("DELETE /api/mobile/v1/workflows/{id}", a.protectMobile(a.workflowDeleteHTTP))
	m.HandleFunc("POST /api/mobile/v1/workflows/{id}/run", a.protectMobile(a.workflowRunHTTP))
	m.HandleFunc("GET /api/mobile/v1/workflows/{id}/runs", a.protectMobile(a.workflowRunsHTTP))
	m.HandleFunc("GET /api/mobile/v1/tokens", a.protectMobile(a.owner(a.listAPITokensHTTP)))
	m.HandleFunc("POST /api/mobile/v1/tokens", a.protectMobile(a.owner(a.createAPITokenHTTP)))
	m.HandleFunc("DELETE /api/mobile/v1/tokens/{id}", a.protectMobile(a.owner(a.deleteAPITokenHTTP)))

	m.HandleFunc("GET /api/mobile/v1/external-channels", a.protectMobile(a.owner(a.listExternalChannelsHTTP)))
	m.HandleFunc("POST /api/mobile/v1/external-channels", a.protectMobile(a.owner(a.saveExternalChannelHTTP)))
	m.HandleFunc("DELETE /api/mobile/v1/external-channels/{id}", a.protectMobile(a.owner(a.deleteExternalChannelHTTP)))
	m.HandleFunc("POST /api/mobile/v1/external-channels/{id}/test", a.protectMobile(a.owner(a.testExternalChannelHTTP)))
	m.HandleFunc("GET /api/mobile/v1/external-channels/{id}/messages", a.protectMobile(a.owner(a.externalChannelMessagesHTTP)))

	m.HandleFunc("GET /api/mobile/v1/crm/contacts", a.protectMobile(a.crmContactsListHTTP))
	m.HandleFunc("POST /api/mobile/v1/crm/contacts", a.protectMobile(a.crmContactSaveHTTP))
	m.HandleFunc("DELETE /api/mobile/v1/crm/contacts/{id}", a.protectMobile(a.crmContactDeleteHTTP))
	m.HandleFunc("GET /api/mobile/v1/crm/contacts/{id}/interactions", a.protectMobile(a.crmInteractionsListHTTP))
	m.HandleFunc("POST /api/mobile/v1/crm/contacts/{id}/interactions", a.protectMobile(a.crmInteractionCreateHTTP))

	m.HandleFunc("GET /api/mobile/v1/computer/status", a.protectMobile(a.computerStatusHTTP))
	m.HandleFunc("GET /api/mobile/v1/computer/screenshot", a.protectMobile(a.computerScreenshotHTTP))
	m.HandleFunc("GET /api/mobile/v1/computer/stream", a.protectMobile(a.computerStreamHTTP))
	m.HandleFunc("POST /api/mobile/v1/computer/action", a.protectMobile(a.owner(a.computerActionHTTP)))

	m.HandleFunc("POST /api/mobile/v1/webrtc/sessions/{id}/signal", a.protectMobile(a.webrtcSignalPostHTTP))
	m.HandleFunc("GET /api/mobile/v1/webrtc/sessions/{id}/signals", a.protectMobile(a.webrtcSignalsListHTTP))
	m.HandleFunc("GET /api/mobile/v1/push/devices", a.protectMobile(a.pushDevicesListHTTP))
	m.HandleFunc("POST /api/mobile/v1/push/register", a.protectMobile(a.pushRegisterHTTP))
	m.HandleFunc("DELETE /api/mobile/v1/push/devices/{id}", a.protectMobile(a.pushDeleteHTTP))
	m.HandleFunc("POST /api/mobile/v1/push/test", a.protectMobile(a.owner(a.pushTestHTTP)))
	m.HandleFunc("POST /api/mobile/v1/share", a.protectMobile(a.mobileShareHTTP))
}
