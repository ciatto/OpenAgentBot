package mcpbridge

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func oauthFixture() (VisionOAuthOwner, VisionOAuthConfig) {
	return VisionOAuthOwner{"ws", "usr", "session", "org"}, VisionOAuthConfig{"mcp_fixture", "http://127.0.0.1:3100/api/browser-vision/oauth/callback"}
}
func TestVisionOAuthPKCEAndOneShot(t *testing.T) {
	var v VisionOAuth
	owner, cfg := oauthFixture()
	target, err := v.Begin(owner, cfg)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme+"://"+u.Host != VisionCoreIssuer || u.Path != "/oauth/authorize" || q.Get("resource") != VisionRouterResource || q.Get("scope") != VisionOAuthScope || q.Get("code_challenge_method") != "S256" || len(q.Get("state")) != 43 {
		t.Fatal("bad authorization contract")
	}
	var calls atomic.Int32
	exchange := func(_ context.Context, form url.Values, client string) (VisionOAuthToken, error) {
		calls.Add(1)
		challenge := sha256.Sum256([]byte(form.Get("code_verifier")))
		if client != cfg.ClientID || form.Get("resource") != VisionRouterResource || form.Get("redirect_uri") != cfg.RedirectURI || form.Get("grant_type") != "authorization_code" || form.Get("code") != "fixture-code" || base64.RawURLEncoding.EncodeToString(challenge[:]) != q.Get("code_challenge") {
			t.Fatal("bad exchange contract")
		}
		return VisionOAuthToken{"synthetic-token", VisionOAuthScope, "Bearer", 600}, nil
	}
	other := owner
	other.Session = "other"
	if v.Complete(context.Background(), other, cfg, q.Get("state"), "fixture-code", VisionCoreIssuer, exchange) == nil {
		t.Fatal("cross-session exchange")
	}
	if v.Complete(context.Background(), owner, cfg, q.Get("state"), "fixture-code", "https://other.invalid", exchange) == nil {
		t.Fatal("issuer mismatch")
	}
	if _, e := v.Begin(owner, cfg); e == nil {
		t.Fatal("duplicate pending flow")
	}
	if err = v.Complete(context.Background(), owner, cfg, q.Get("state"), "fixture-code", VisionCoreIssuer, exchange); err != nil {
		t.Fatal(err)
	}
	if !v.Ready(owner) || v.Ready(other) {
		t.Fatal("wrong token readiness")
	}
	if _, _, err = v.Take(other); err == nil {
		t.Fatal("cross-session token")
	}
	if v.Complete(context.Background(), owner, cfg, q.Get("state"), "fixture-code", VisionCoreIssuer, exchange) == nil {
		t.Fatal("callback replay")
	}
	token, expires, err := v.Take(owner)
	if err != nil || token != "synthetic-token" || time.Until(expires) > 60*time.Second || calls.Load() != 1 || v.Ready(owner) {
		t.Fatal("one-shot handoff")
	}
	if _, _, err = v.Take(owner); err == nil {
		t.Fatal("token replay")
	}
}
func TestVisionOAuthInvalidConfigAndScope(t *testing.T) {
	owner, cfg := oauthFixture()
	for _, redirect := range []string{"https://evil.invalid/callback", "http://localhost:3100/api/browser-vision/oauth/callback", cfg.RedirectURI + "?a=1", cfg.RedirectURI + "#x", "http://127.0.0.1:3100/api/plugins/oauth/callback"} {
		bad := cfg
		bad.RedirectURI = redirect
		if bad.Valid() {
			t.Fatal("invalid redirect accepted")
		}
	}
	var v VisionOAuth
	target, err := v.Begin(owner, cfg)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(target)
	err = v.Complete(context.Background(), owner, cfg, u.Query().Get("state"), "code", "", func(context.Context, url.Values, string) (VisionOAuthToken, error) {
		return VisionOAuthToken{"synthetic", VisionOAuthScope + " offline_access", "Bearer", 600}, nil
	})
	if err == nil || v.Ready(owner) {
		t.Fatal("widened scope accepted")
	}
	if _, err = v.Begin(owner, cfg); err != nil {
		t.Fatal("failed flow not consumed")
	}
	v.Revoke(owner)
	if v.Ready(owner) {
		t.Fatal("revoked")
	}
}
func TestVisionOAuthRevocationCancelsExchange(t *testing.T) {
	var v VisionOAuth
	owner, cfg := oauthFixture()
	target, err := v.Begin(owner, cfg)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(target)
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- v.Complete(context.Background(), owner, cfg, u.Query().Get("state"), "code", "", func(ctx context.Context, _ url.Values, _ string) (VisionOAuthToken, error) {
			close(started)
			<-ctx.Done()
			return VisionOAuthToken{"synthetic", VisionOAuthScope, "Bearer", 600}, nil
		})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("exchange not started")
	}
	v.Revoke(owner)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("revocation lost")
		}
	case <-time.After(time.Second):
		t.Fatal("exchange not cancelled")
	}
	if v.Ready(owner) {
		t.Fatal("revoked grant resurrected")
	}
}
func TestVisionOAuthRejectsMissingAndDuplicateScope(t *testing.T) {
	for _, scope := range []string{"", "openid organizations.read ai:models:read", "openid organizations.read ai:generate ai:generate"} {
		if validVisionOAuthToken(VisionOAuthToken{"synthetic", scope, "Bearer", 60}) {
			t.Fatal("incorrect scope")
		}
	}
	if validVisionOAuthToken(VisionOAuthToken{strings.Repeat("x", 8193), VisionOAuthScope, "Bearer", 60}) {
		t.Fatal("oversize token")
	}
}
