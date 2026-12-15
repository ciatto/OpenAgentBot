package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func identityToken(c map[string]any) string {
	raw, _ := json.Marshal(c)
	return "x." + base64.RawURLEncoding.EncodeToString(raw) + ".x"
}

func humanTestToken(issuer, clientID, subject string, extra map[string]any) string {
	claims := map[string]any{"iss": issuer, "client_id": clientID, "aud": clientID, "sub": subject, "typ": "access"}
	for k, v := range extra {
		claims[k] = v
	}
	return identityToken(claims)
}

// fakeCore answers /oauth/userinfo like Core: it resolves the subject from the
// presented bearer and fails closed for revoked tokens.
type fakeCore struct {
	mu      sync.Mutex
	revoked map[string]bool
	down    bool
	calls   int
}

func (f *fakeCore) revoke(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revoked == nil {
		f.revoked = map[string]bool{}
	}
	f.revoked[token] = true
}

func (f *fakeCore) userinfo(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls++
	down := f.down
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	revoked := f.revoked[token]
	f.mu.Unlock()
	if down {
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	claims := tokenMetadata(token)
	if claims == nil || revoked {
		writeError(w, http.StatusUnauthorized, "invalid_token", "Access token is invalid or expired")
		return
	}
	out := map[string]any{"sub": claims["sub"]}
	if email, ok := claims["test_email"].(string); ok {
		out["email"] = email
		out["email_verified"] = claims["test_email_verified"] == true
	}
	if name, ok := claims["name"].(string); ok {
		out["name"] = name
	}
	if override, ok := claims["test_userinfo_sub"].(string); ok {
		out["sub"] = override
	}
	writeJSON(w, http.StatusOK, out)
}

func newFakeCoreServer(t *testing.T) (*httptest.Server, *fakeCore) {
	t.Helper()
	core := &fakeCore{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/userinfo" {
			core.userinfo(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server, core
}

func TestVerifyHumanClaimsBindsIssuerClientAudienceAndType(t *testing.T) {
	cfg := config{coreIssuer: "https://id.ciatto.app", coreClientID: "client_bot"}
	valid := map[string]any{"iss": cfg.coreIssuer, "client_id": cfg.coreClientID, "aud": []any{cfg.coreClientID}, "sub": "usr_a", "typ": "access"}
	id, err := verifyHumanClaims(cfg, identityToken(valid))
	if err != nil || id.Subject != "usr_a" || id.Issuer != cfg.coreIssuer {
		t.Fatalf("valid human token rejected: %+v %v", id, err)
	}
	cases := map[string]func(map[string]any){
		"other issuer":       func(c map[string]any) { c["iss"] = "https://evil.example" },
		"other client":       func(c map[string]any) { c["client_id"] = "client_other" },
		"other audience":     func(c map[string]any) { c["aud"] = "ciatto-ai" },
		"refresh token":      func(c map[string]any) { c["typ"] = "refresh" },
		"service principal":  func(c map[string]any) { c["principal_type"] = "service" },
		"missing subject":    func(c map[string]any) { delete(c, "sub") },
		"oversized subject":  func(c map[string]any) { c["sub"] = strings.Repeat("a", 513) },
		"organization claim": func(c map[string]any) { c["aud"] = "org_t7b3ohdfhpn3dt3ctst7sfbe2a" },
	}
	for name, mutate := range cases {
		c := map[string]any{}
		for k, v := range valid {
			c[k] = v
		}
		mutate(c)
		if _, err := verifyHumanClaims(cfg, identityToken(c)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := verifyHumanClaims(cfg, "not-a-jwt"); err == nil {
		t.Fatal("opaque token accepted")
	}
	if _, err := verifyHumanClaims(config{coreIssuer: cfg.coreIssuer}, identityToken(valid)); err == nil {
		t.Fatal("token accepted without a configured Bot client")
	}
}

func TestVerifyHumanTokenRequiresCoreUserInfoSubject(t *testing.T) {
	server, core := newFakeCoreServer(t)
	cfg := config{coreIssuer: server.URL, coreClientID: "client_bot"}
	ctx := context.Background()

	token := humanTestToken(server.URL, "client_bot", "usr_owner", map[string]any{"test_email": " Owner@Ciatto.com.br ", "test_email_verified": true, "name": "Owner"})
	id, err := verifyHumanToken(ctx, cfg, token)
	if err != nil || id.Subject != "usr_owner" || id.Email != "owner@ciatto.com.br" || !id.EmailVerified || id.DisplayName != "Owner" {
		t.Fatalf("verified identity = %+v err=%v", id, err)
	}

	unverified := humanTestToken(server.URL, "client_bot", "usr_new", map[string]any{"test_email": "new@example.com", "test_email_verified": false})
	if id, err = verifyHumanToken(ctx, cfg, unverified); err != nil || id.EmailVerified {
		t.Fatalf("unverified email treated as verified: %+v %v", id, err)
	}

	mismatch := humanTestToken(server.URL, "client_bot", "usr_owner", map[string]any{"test_userinfo_sub": "usr_other"})
	if _, err = verifyHumanToken(ctx, cfg, mismatch); !errors.Is(err, errHumanRejected) {
		t.Fatalf("subject mismatch err=%v", err)
	}

	core.revoke(token)
	if _, err = verifyHumanToken(ctx, cfg, token); !errors.Is(err, errHumanRejected) {
		t.Fatalf("revoked token err=%v", err)
	}

	core.mu.Lock()
	core.down = true
	core.mu.Unlock()
	fresh := humanTestToken(server.URL, "client_bot", "usr_owner", nil)
	if _, err = verifyHumanToken(ctx, cfg, fresh); !errors.Is(err, errCoreUnavailable) {
		t.Fatalf("Core outage must be distinguishable from rejection: %v", err)
	}

	foreign := humanTestToken("https://evil.example", "client_bot", "usr_owner", nil)
	before := core.calls
	if _, err = verifyHumanToken(ctx, cfg, foreign); !errors.Is(err, errHumanRejected) || core.calls != before {
		t.Fatalf("foreign token reached Core or was accepted: %v calls=%d->%d", err, before, core.calls)
	}
}

func TestNormalizeEmail(t *testing.T) {
	for in, want := range map[string]string{
		" A@B.COM ":                         "a@b.com",
		"no-at":                             "",
		"two@@b.com":                        "",
		"@b.com":                            "",
		"a@":                                "",
		"a b@c.com":                         "",
		"<x@y.com>":                         "",
		strings.Repeat("a", 250) + "@b.com": "",
	} {
		if got := normalizeEmail(in); got != want {
			t.Fatalf("normalizeEmail(%q)=%q want %q", in, got, want)
		}
	}
}
