package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const consoleSessionCookie = "ciatto_bot_session"

var (
	errSessionNotFound = errors.New("session not found")
	errSessionExpired  = errors.New("session expired")
)

type sessionStore interface {
	Get(context.Context, string) (string, error)
	GetAndDelete(context.Context, string) (string, error)
	Set(context.Context, string, string, time.Duration) error
	Delete(context.Context, ...string) error
}

type sessionAccessTokenResolver interface {
	ResolveAccessToken(context.Context, string) (string, error)
}

type sessionFenceStore interface {
	AcquireFence(context.Context, string, time.Duration) (string, bool, error)
	CommitFence(context.Context, string, string, string, string, time.Duration) (bool, error)
	DeleteIfFence(context.Context, string, string, string) (bool, error)
	ReleaseFence(context.Context, string, string) (bool, error)
	RevokeFencedValue(context.Context, string, string) error
}

type sessionRevoker interface {
	RevokeSession(context.Context, string) error
}

type managedSessionStore struct {
	base      sessionStore
	cfg       config
	refreshMu sync.Mutex
}

func (s *managedSessionStore) Get(ctx context.Context, key string) (string, error) {
	return s.base.Get(ctx, key)
}

func (s *managedSessionStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return s.base.Set(ctx, key, value, ttl)
}

func (s *managedSessionStore) Delete(ctx context.Context, keys ...string) error {
	return s.base.Delete(ctx, keys...)
}

func (s *managedSessionStore) GetAndDelete(ctx context.Context, key string) (string, error) {
	return s.base.GetAndDelete(ctx, key)
}

func (s *managedSessionStore) RevokeSession(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	if fenced, ok := s.base.(sessionFenceStore); ok {
		return fenced.RevokeFencedValue(ctx, sessionKey(id), sessionRefreshLockKey(id))
	}
	return s.base.Delete(ctx, sessionKey(id))
}

func (s *managedSessionStore) ResolveAccessToken(ctx context.Context, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("empty session")
	}

	session, err := loadConsoleSession(ctx, s, id)
	if err != nil {
		return "", err
	}
	if !accessTokenNeedsRefresh(session) {
		return session.AccessToken, nil
	}
	if session.RefreshToken == "" {
		return s.refreshFailureFallback(ctx, id, session, errors.New("access token expired and session has no refresh token"))
	}

	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	session, err = loadConsoleSession(ctx, s, id)
	if err != nil {
		return "", err
	}
	if !accessTokenNeedsRefresh(session) {
		return session.AccessToken, nil
	}

	var fence sessionFenceStore
	var fenceToken string
	if locker, ok := s.base.(sessionFenceStore); ok {
		token, acquired, lockErr := locker.AcquireFence(ctx, sessionRefreshLockKey(id), 10*time.Second)
		if lockErr != nil {
			return s.refreshFailureFallback(ctx, id, session, lockErr)
		}
		if !acquired {
			for attempt := 0; attempt < 8; attempt++ {
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(250 * time.Millisecond):
				}
				latest, latestErr := loadConsoleSession(ctx, s, id)
				if latestErr == nil && !accessTokenNeedsRefresh(latest) {
					return latest.AccessToken, nil
				}
			}
			if session.AccessToken != "" && (session.AccessTokenExpiresAt.IsZero() || time.Now().Before(session.AccessTokenExpiresAt)) {
				return session.AccessToken, nil
			}
			return "", errors.New("session refresh is already in progress")
		}
		fence = locker
		fenceToken = token
	}

	// The refresh token belongs to the human OIDC session. Refresh it and let
	// Core confirm the new human access token. The browser never receives
	// either token, and neither is ever presented to the AI Gateway.
	refreshed, err := refreshDelegatedOIDCToken(ctx, s.cfg, session.RefreshToken, session.TenantID)
	if err != nil {
		return s.refreshFailureWithFence(ctx, id, session, fence, fenceToken, err)
	}
	if _, err := verifyHumanToken(ctx, s.cfg, refreshed.AccessToken); err != nil {
		return s.refreshFailureWithFence(ctx, id, session, fence, fenceToken, err)
	}

	now := time.Now().UTC()
	session.AccessToken = refreshed.AccessToken
	if refreshed.RefreshToken != "" {
		session.RefreshToken = refreshed.RefreshToken
	}
	if refreshed.ExpiresIn > 0 {
		session.AccessTokenExpiresAt = now.Add(time.Duration(refreshed.ExpiresIn) * time.Second)
	} else {
		session.AccessTokenExpiresAt = now.Add(5 * time.Minute)
	}
	remaining := time.Until(session.ExpiresAt)
	if remaining <= 0 {
		if fence != nil {
			_, _ = fence.DeleteIfFence(ctx, sessionRefreshLockKey(id), fenceToken, sessionKey(id))
		} else {
			_ = s.Delete(ctx, sessionKey(id))
		}
		return "", errors.New("session expired")
	}
	if fence != nil {
		payload, marshalErr := json.Marshal(session)
		if marshalErr != nil {
			_, _ = fence.ReleaseFence(ctx, sessionRefreshLockKey(id), fenceToken)
			return "", marshalErr
		}
		committed, commitErr := fence.CommitFence(ctx, sessionRefreshLockKey(id), fenceToken, sessionKey(id), string(payload), remaining)
		if commitErr != nil {
			return "", commitErr
		}
		if !committed {
			latest, latestErr := loadConsoleSession(ctx, s, id)
			if latestErr == nil && !accessTokenNeedsRefresh(latest) {
				return latest.AccessToken, nil
			}
			return "", errors.New("session refresh ownership was lost")
		}
	} else if err := saveConsoleSession(ctx, s, id, session, remaining); err != nil {
		return "", err
	}
	return session.AccessToken, nil
}

func (s *managedSessionStore) refreshFailureWithFence(ctx context.Context, id string, session consoleSession, fence sessionFenceStore, fenceToken string, refreshErr error) (string, error) {
	if fence == nil {
		return s.refreshFailureFallback(ctx, id, session, refreshErr)
	}
	if session.AccessToken != "" && (session.AccessTokenExpiresAt.IsZero() || time.Now().Before(session.AccessTokenExpiresAt)) {
		_, _ = fence.ReleaseFence(ctx, sessionRefreshLockKey(id), fenceToken)
		return session.AccessToken, nil
	}
	_, _ = fence.DeleteIfFence(ctx, sessionRefreshLockKey(id), fenceToken, sessionKey(id))
	if refreshErr == nil {
		refreshErr = errors.New("session refresh failed")
	}
	return "", refreshErr
}

func (s *managedSessionStore) refreshFailureFallback(ctx context.Context, id string, session consoleSession, refreshErr error) (string, error) {
	if session.AccessToken != "" && (session.AccessTokenExpiresAt.IsZero() || time.Now().Before(session.AccessTokenExpiresAt)) {
		return session.AccessToken, nil
	}
	_ = s.Delete(ctx, sessionKey(id))
	if refreshErr == nil {
		refreshErr = errors.New("session refresh failed")
	}
	return "", refreshErr
}

type memorySessionValue struct {
	value     string
	expiresAt time.Time
}

type memorySessionStore struct {
	mu     sync.Mutex
	values map[string]memorySessionValue
}

func newMemorySessionStore() *memorySessionStore {
	return &memorySessionStore{values: map[string]memorySessionValue{}}
}

func (s *memorySessionStore) Get(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.values[key]
	if !ok || (!item.expiresAt.IsZero() && !time.Now().Before(item.expiresAt)) {
		delete(s.values, key)
		return "", errSessionNotFound
	}
	return item.value, nil
}

func (s *memorySessionStore) GetAndDelete(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.values[key]
	if !ok || (!item.expiresAt.IsZero() && !time.Now().Before(item.expiresAt)) {
		delete(s.values, key)
		return "", errSessionNotFound
	}
	delete(s.values, key)
	return item.value, nil
}

func (s *memorySessionStore) Set(_ context.Context, key, value string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = memorySessionValue{value: value, expiresAt: time.Now().Add(ttl)}
	return nil
}

func (s *memorySessionStore) Delete(_ context.Context, keys ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, key := range keys {
		delete(s.values, key)
	}
	return nil
}

type consoleSession struct {
	AccessToken          string    `json:"access_token"`
	RefreshToken         string    `json:"refresh_token,omitempty"`
	TenantID             string    `json:"tenant_id,omitempty"`
	AccessTokenExpiresAt time.Time `json:"access_token_expires_at,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
	ExpiresAt            time.Time `json:"expires_at"`
}

func randomID(bytes int) (string, error) {
	if bytes < 16 {
		bytes = 16
	}
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func sessionKey(id string) string            { return "ciatto-bot:web:session:" + id }
func oidcStateKey(id string) string          { return "ciatto-bot:web:oidc:" + id }
func sessionRefreshLockKey(id string) string { return "ciatto-bot:web:session-refresh:" + id }

func createSession(ctx context.Context, store sessionStore, token string, remember bool) (string, time.Duration, error) {
	return createSessionWithTokensForTenant(ctx, store, token, "", 0, "", remember)
}

func createOIDCSessionForTenant(ctx context.Context, store sessionStore, accessToken, refreshToken string, expiresIn int, tenantID string, remember bool) (string, time.Duration, error) {
	return createSessionWithTokensForTenant(ctx, store, accessToken, refreshToken, expiresIn, tenantID, remember)
}

func createSessionWithTokensForTenant(ctx context.Context, store sessionStore, accessToken, refreshToken string, expiresIn int, tenantID string, remember bool) (string, time.Duration, error) {
	ttl := 12 * time.Hour
	if remember {
		ttl = 30 * 24 * time.Hour
	}
	id, err := randomID(32)
	if err != nil {
		return "", 0, err
	}
	now := time.Now().UTC()
	session := consoleSession{
		AccessToken:  strings.TrimSpace(accessToken),
		RefreshToken: strings.TrimSpace(refreshToken),
		TenantID:     strings.TrimSpace(tenantID),
		CreatedAt:    now,
		ExpiresAt:    now.Add(ttl),
	}
	if expiresIn > 0 {
		session.AccessTokenExpiresAt = now.Add(time.Duration(expiresIn) * time.Second)
	}
	if session.AccessToken == "" {
		return "", 0, errors.New("empty access token")
	}
	if err := saveConsoleSession(ctx, store, id, session, ttl); err != nil {
		return "", 0, err
	}
	return id, ttl, nil
}

func saveConsoleSession(ctx context.Context, store sessionStore, id string, session consoleSession, ttl time.Duration) error {
	payload, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return store.Set(ctx, sessionKey(id), string(payload), ttl)
}

func loadConsoleSession(ctx context.Context, store sessionStore, id string) (consoleSession, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return consoleSession{}, errors.New("empty session")
	}
	raw, err := store.Get(ctx, sessionKey(id))
	if err != nil {
		return consoleSession{}, err
	}
	var session consoleSession
	if err := json.Unmarshal([]byte(raw), &session); err != nil {
		_ = store.Delete(ctx, sessionKey(id))
		return consoleSession{}, err
	}
	if session.AccessToken == "" || !time.Now().Before(session.ExpiresAt) {
		_ = store.Delete(ctx, sessionKey(id))
		return consoleSession{}, errSessionExpired
	}
	return session, nil
}

func accessTokenNeedsRefresh(session consoleSession) bool {
	if session.AccessTokenExpiresAt.IsZero() {
		return false
	}
	return !time.Now().Before(session.AccessTokenExpiresAt.Add(-60 * time.Second))
}

func sessionToken(ctx context.Context, store sessionStore, id string) (string, error) {
	session, err := loadConsoleSession(ctx, store, id)
	if err != nil {
		return "", err
	}
	return session.AccessToken, nil
}

func presentedToken(ctx context.Context, r *http.Request, store sessionStore) string {
	cookie, err := r.Cookie(consoleSessionCookie)
	if err != nil || store == nil {
		return ""
	}
	if resolver, ok := store.(sessionAccessTokenResolver); ok {
		token, resolveErr := resolver.ResolveAccessToken(ctx, cookie.Value)
		if resolveErr != nil {
			return ""
		}
		return token
	}
	token, err := sessionToken(ctx, store, cookie.Value)
	if err != nil {
		return ""
	}
	return token
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, id string, ttl time.Duration, remember bool) {
	cookie := &http.Cookie{Name: consoleSessionCookie, Value: id, Path: "/", HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode}
	if remember {
		cookie.MaxAge = int(ttl.Seconds())
		cookie.Expires = time.Now().Add(ttl)
	}
	http.SetCookie(w, cookie)
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request, store sessionStore) {
	if cookie, err := r.Cookie(consoleSessionCookie); err == nil && store != nil {
		if revoker, ok := store.(sessionRevoker); ok {
			_ = revoker.RevokeSession(r.Context(), cookie.Value)
		} else {
			_ = store.Delete(r.Context(), sessionKey(cookie.Value))
		}
	}
	http.SetCookie(w, &http.Cookie{Name: consoleSessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(1, 0)})
}

func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func isRunnerMachineRoute(path string) bool {
	return path == "/api/runners/heartbeat" || strings.HasPrefix(path, "/api/runners/jobs/")
}

func csrfProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/api/mobile/v1/") || strings.HasPrefix(r.URL.Path, "/api/webhooks/") || r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if (isRunnerMachineRoute(r.URL.Path) || strings.HasPrefix(r.URL.Path, "/api/extension/")) && strings.HasPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ") {
			next.ServeHTTP(w, r)
			return
		}
		if (r.URL.Path == "/api/pairing/claim" || r.URL.Path == "/api/extension/connect") && len(r.Cookies()) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" {
			writeError(w, http.StatusForbidden, "ORIGIN_REQUIRED", "A same-origin request is required.")
			return
		}
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" {
			writeError(w, http.StatusForbidden, "INVALID_ORIGIN", "Request origin is invalid.")
			return
		}
		host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
		if host == "" {
			host = r.Host
		}
		proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
		if proto == "" {
			if r.TLS != nil {
				proto = "https"
			} else {
				proto = "http"
			}
		}
		if !strings.EqualFold(parsed.Host, host) || !strings.EqualFold(parsed.Scheme, proto) {
			writeError(w, http.StatusForbidden, "ORIGIN_MISMATCH", "Cross-origin console mutations are not allowed.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
