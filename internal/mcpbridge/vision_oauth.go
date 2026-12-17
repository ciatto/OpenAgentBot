package mcpbridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

const VisionRouterResource = "https://api.plugavel.com"
const VisionCoreIssuer = "https://id.ciatto.app"
const VisionOAuthScope = "openid organizations.read ai:models:read ai:generate"
const VisionOAuthCallbackPath = "/api/browser-vision/oauth/callback"

type VisionOAuthOwner struct{ Workspace, Subject, Session, Organization string }

func (o VisionOAuthOwner) valid() bool {
	for _, value := range []string{o.Workspace, o.Subject, o.Session, o.Organization} {
		if len(value) == 0 || len(value) > 512 || strings.ContainsAny(value, "\r\n\x00") {
			return false
		}
	}
	return o.Organization != "local_org"
}

// Config is supplied from trusted installation settings, never a tool request.
type VisionOAuthConfig struct{ ClientID, RedirectURI string }

func (c VisionOAuthConfig) Valid() bool {
	if !strings.HasPrefix(c.ClientID, "mcp_") || len(c.ClientID) > 512 || len(c.ClientID) <= 4 || strings.ContainsAny(c.ClientID, " \t\r\n\x00") {
		return false
	}
	u, err := url.Parse(c.RedirectURI)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" ||
		u.Host != net.JoinHostPort(u.Hostname(), u.Port()) || u.Path != VisionOAuthCallbackPath || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return true
}

type VisionOAuthToken struct {
	AccessToken, Scope, TokenType string
	ExpiresIn                     int64
}
type VisionOAuthExchange func(context.Context, url.Values, string) (VisionOAuthToken, error)

type visionOAuthEntry struct {
	cfg        VisionOAuthConfig
	state      [32]byte
	verifier   string
	token      string
	expires    time.Time
	timer      *time.Timer
	cancel     context.CancelFunc
	exchanging bool
}

// One in-memory grant per authenticated owner, max 16 pending/ready entries.
// OAuth is not permission to capture: a separate task-specific consent is
// still required by BoundVisionRegistry. No refresh token or disk storage.
type VisionOAuth struct {
	mu      sync.Mutex
	entries map[VisionOAuthOwner]*visionOAuthEntry
}

func randomVisionOAuthValue() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}
func (v *VisionOAuth) dropLocked(owner VisionOAuthOwner, e *visionOAuthEntry) {
	if v.entries[owner] != e {
		return
	}
	delete(v.entries, owner)
	e.verifier = ""
	e.token = ""
	if e.cancel != nil {
		e.cancel()
	}
	if e.timer != nil {
		e.timer.Stop()
	}
}
func (v *VisionOAuth) timerLocked(owner VisionOAuthOwner, e *visionOAuthEntry) {
	if e.timer != nil {
		e.timer.Stop()
	}
	e.timer = time.AfterFunc(time.Until(e.expires), func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if !time.Now().Before(e.expires) {
			v.dropLocked(owner, e)
		}
	})
}
func (v *VisionOAuth) Begin(owner VisionOAuthOwner, cfg VisionOAuthConfig) (string, error) {
	if !owner.valid() || !cfg.Valid() {
		return "", errors.New("vision OAuth configuration unavailable")
	}
	state, err := randomVisionOAuthValue()
	if err != nil {
		return "", errors.New("vision OAuth unavailable")
	}
	verifier, err := randomVisionOAuthValue()
	if err != nil {
		return "", errors.New("vision OAuth unavailable")
	}
	e := &visionOAuthEntry{cfg: cfg, state: sha256.Sum256([]byte(state)), verifier: verifier, expires: time.Now().Add(5 * time.Minute)}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.entries == nil {
		v.entries = make(map[VisionOAuthOwner]*visionOAuthEntry)
	}
	if v.entries[owner] != nil {
		return "", errors.New("vision OAuth already pending or ready")
	}
	if len(v.entries) >= 16 {
		return "", errors.New("vision OAuth capacity reached")
	}
	v.entries[owner] = e
	v.timerLocked(owner, e)
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{"response_type": {"code"}, "client_id": {cfg.ClientID}, "redirect_uri": {cfg.RedirectURI}, "resource": {VisionRouterResource}, "scope": {VisionOAuthScope}, "state": {state}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}}
	return VisionCoreIssuer + "/oauth/authorize?" + query.Encode(), nil
}

func (v *VisionOAuth) Complete(ctx context.Context, owner VisionOAuthOwner, cfg VisionOAuthConfig, state, code, issuer string, exchange VisionOAuthExchange) error {
	if len(state) != 43 || len(code) > 4096 || (issuer != "" && issuer != VisionCoreIssuer) || exchange == nil {
		return errors.New("invalid vision OAuth callback")
	}
	v.mu.Lock()
	e := v.entries[owner]
	if e == nil || e.cfg != cfg || e.state != sha256.Sum256([]byte(state)) || e.exchanging || e.token != "" || !time.Now().Before(e.expires) {
		v.mu.Unlock()
		return errors.New("invalid vision OAuth callback")
	}
	if code == "" {
		v.dropLocked(owner, e)
		v.mu.Unlock()
		return errors.New("vision OAuth denied")
	}
	call, cancel := context.WithDeadline(ctx, e.expires)
	e.exchanging = true
	e.cancel = cancel
	verifier := e.verifier
	e.verifier = ""
	v.mu.Unlock()
	defer cancel()
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {cfg.RedirectURI}, "resource": {VisionRouterResource}, "code_verifier": {verifier}}
	token, err := exchange(call, form, cfg.ClientID)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.entries[owner] != e {
		return errors.New("vision OAuth cancelled")
	}
	if err != nil || call.Err() != nil || !validVisionOAuthToken(token) {
		v.dropLocked(owner, e)
		return errors.New("vision OAuth exchange denied")
	}
	e.token = token.AccessToken
	e.exchanging = false
	e.cancel = nil
	e.expires = time.Now().Add(min(60*time.Second, time.Duration(token.ExpiresIn)*time.Second))
	v.timerLocked(owner, e)
	return nil
}
func validVisionOAuthToken(t VisionOAuthToken) bool {
	if len(t.AccessToken) == 0 || len(t.AccessToken) > 8192 || strings.ContainsAny(t.AccessToken, " \t\r\n\x00") || !strings.EqualFold(t.TokenType, "Bearer") || t.ExpiresIn < 1 || t.ExpiresIn > 900 {
		return false
	}
	want := strings.Fields(VisionOAuthScope)
	got := strings.Fields(t.Scope)
	if len(got) != len(want) {
		return false
	}
	for _, s := range want {
		found := false
		for _, g := range got {
			if g == s {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}
func (v *VisionOAuth) Ready(owner VisionOAuthOwner) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	e := v.entries[owner]
	return e != nil && e.token != "" && time.Now().Before(e.expires)
}

// Take is an in-process, one-shot handoff only. Never return it in HTTP JSON.
func (v *VisionOAuth) Take(owner VisionOAuthOwner) (string, time.Time, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	e := v.entries[owner]
	if e == nil || e.token == "" || !time.Now().Before(e.expires) {
		return "", time.Time{}, errors.New("vision OAuth authorization required")
	}
	token, expires := e.token, e.expires
	v.dropLocked(owner, e)
	return token, expires, nil
}
func (v *VisionOAuth) Revoke(owner VisionOAuthOwner) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if e := v.entries[owner]; e != nil {
		v.dropLocked(owner, e)
	}
}
