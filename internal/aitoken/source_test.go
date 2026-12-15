package aitoken

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func fixtureConfig(issuer string) Config {
	return Config{Issuer: issuer, ClientID: "synthetic-client", ClientSecret: "synthetic-secret", Audience: "synthetic-gateway", Scopes: []string{"ai:generate", "ai:models:read"}}
}

func TestSourceCacheAndForm(t *testing.T) {
	var issuer string
	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			if r.Method != http.MethodGet {
				t.Error("wrong discovery method")
			}
			json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "token_endpoint": issuer + "/token"})
		case "/token":
			tokenCalls.Add(1)
			if r.Method != http.MethodPost || r.ParseForm() != nil {
				t.Error("bad request method or form")
				w.WriteHeader(400)
				return
			}
			want := map[string]string{"grant_type": "client_credentials", "client_id": "synthetic-client", "client_secret": "synthetic-secret", "audience": "synthetic-gateway", "scope": "ai:generate ai:models:read"}
			for k, v := range want {
				if r.Form.Get(k) != v {
					t.Errorf("wrong field %s", k)
				}
			}
			if r.Header.Get("Authorization") != "" || r.Form.Get("refresh_token") != "" {
				t.Error("unexpected delegated credential")
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "synthetic-service", "token_type": "Bearer", "expires_in": 600, "scope": "ai:models:read ai:generate"})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	issuer = srv.URL
	s, e := New(fixtureConfig(issuer))
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := s.Token(context.Background())
			if e != nil || v != "synthetic-service" {
				t.Error("valid token not returned")
			}
		}()
	}
	wg.Wait()
	if tokenCalls.Load() != 1 {
		t.Fatalf("unexpected token request count %d", tokenCalls.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if v, e := s.Token(ctx); v != "" || !errors.Is(e, context.Canceled) {
		t.Fatal("cancelled call used cached token")
	}
}

func TestSourceRejectsUntrustedResponses(t *testing.T) {
	for _, mode := range []string{"issuer_mismatch", "cross_origin", "redirect", "discovery_redirect", "bad_scope", "missing_scope", "invalid_type", "empty_token", "bad_token", "bad_expiry", "oversized", "malformed", "provider_error"} {
		t.Run(mode, func(t *testing.T) {
			var foreignCalls atomic.Int32
			foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreignCalls.Add(1); w.WriteHeader(200) }))
			defer foreign.Close()
			var issuer string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/.well-known/openid-configuration" {
					iss, ep := issuer, issuer+"/token"
					if mode == "issuer_mismatch" {
						iss = foreign.URL
					}
					if mode == "cross_origin" {
						ep = foreign.URL + "/token"
					}
					if mode == "discovery_redirect" {
						http.Redirect(w, r, foreign.URL, 307)
						return
					}
					json.NewEncoder(w).Encode(map[string]string{"issuer": iss, "token_endpoint": ep})
					return
				}
				if r.URL.Path != "/token" {
					w.WriteHeader(404)
					return
				}
				v := map[string]any{"access_token": "synthetic-service", "token_type": "Bearer", "expires_in": 600}
				switch mode {
				case "redirect":
					http.Redirect(w, r, foreign.URL, 307)
					return
				case "bad_scope":
					v["scope"] = "ai:generate ai:models:read extra"
				case "missing_scope":
					v["scope"] = "ai:generate"
				case "invalid_type":
					v["token_type"] = "Basic"
				case "empty_token":
					v["access_token"] = ""
				case "bad_token":
					v["access_token"] = "synthetic token"
				case "bad_expiry":
					v["expires_in"] = 0
				case "oversized":
					w.Write([]byte(strings.Repeat("x", maxResponse+1)))
					return
				case "malformed":
					w.Write([]byte("{"))
					return
				case "provider_error":
					w.WriteHeader(401)
					w.Write([]byte("synthetic-secret"))
					return
				}
				json.NewEncoder(w).Encode(v)
			}))
			defer srv.Close()
			issuer = srv.URL
			s, e := New(fixtureConfig(issuer))
			if e != nil {
				t.Fatal(e)
			}
			v, e := s.Token(context.Background())
			if v != "" || !errors.Is(e, ErrUnavailable) {
				t.Fatal("invalid response was accepted")
			}
			if foreignCalls.Load() != 0 {
				t.Fatal("unexpected external request")
			}
			if strings.Contains(e.Error(), "synthetic-secret") {
				t.Fatal("error disclosed credential")
			}
		})
	}
}

func TestSourceConfig(t *testing.T) {
	for _, issuer := range []string{"", "http://example.invalid", "https://user@example.invalid", "https://example.invalid?query=1", "https://example.invalid#fragment"} {
		if _, err := New(fixtureConfig(issuer)); !errors.Is(err, ErrUnavailable) {
			t.Error("invalid issuer accepted")
		}
	}
	c := fixtureConfig("https://example.invalid")
	c.ClientSecret = ""
	if _, err := New(c); !errors.Is(err, ErrUnavailable) {
		t.Error("empty credential accepted")
	}
	c = fixtureConfig("https://example.invalid")
	c.Scopes = []string{"ai:generate", "ai:generate"}
	if _, err := New(c); !errors.Is(err, ErrUnavailable) {
		t.Error("duplicate scope accepted")
	}
}

func TestGatewayEndpointPolicy(t *testing.T) {
	for _, endpoint := range []string{"https://example.invalid", "https://example.invalid/api", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		if !ValidEndpoint(endpoint) {
			t.Error("valid endpoint rejected")
		}
	}
	for _, endpoint := range []string{"", "http://example.invalid", "http://localhost.example.invalid", "https://user@example.invalid", "https://example.invalid?token=x", "https://example.invalid#fragment"} {
		if ValidEndpoint(endpoint) {
			t.Error("unsafe endpoint accepted")
		}
	}
	var empty Source
	if v, e := empty.Token(context.Background()); v != "" || !errors.Is(e, ErrUnavailable) {
		t.Fatal("uninitialized source accepted")
	}
}
