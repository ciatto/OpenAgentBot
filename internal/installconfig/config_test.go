package installconfig

import (
	"net/http/httptest"
	"testing"
)

func TestRuntime(t *testing.T) {
	for _, c := range []struct {
		name, mode, env, address, wantMode, wantAddress string
		oidc, fail                                      bool
	}{
		{"default", "", "", "", "local", "127.0.0.1:3100", false, false},
		{"numeric", "local", "development", "3101", "local", "127.0.0.1:3101", false, false},
		{"ipv6", "local", "development", "[::1]:3100", "local", "[::1]:3100", false, false},
		{"wildcard", "local", "development", "0.0.0.0:3100", "", "", false, true},
		{"network", "hybrid", "development", "192.0.2.1:3100", "", "", true, true},
		{"hostname", "local", "development", "localhost:3100", "", "", false, true},
		{"cloud_no_oidc", "cloud", "production", "3100", "", "", false, true},
		{"production_no_oidc", "", "production", "", "", "", false, true},
		{"cloud", "cloud", "production", "3100", "cloud", ":3100", true, false},
		{"cloud_dev", "cloud", "development", "3100", "cloud", "127.0.0.1:3100", true, false},
		{"cloud_dev_network", "cloud", "development", "0.0.0.0:3100", "", "", true, true},
		{"hybrid", "hybrid", "development", "", "hybrid", "127.0.0.1:3100", true, false},
		{"hybrid_no_oidc", "hybrid", "development", "", "", "", false, true},
		{"mode_typo", "locla", "development", "", "", "", false, true},
		{"env_typo", "local", "prodution", "", "", "", false, true},
		{"bad_port", "local", "development", "65536", "", "", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, e := Resolve(c.mode, c.env, c.address, c.oidc)
			if (e != nil) != c.fail || (!c.fail && (r.Mode != c.wantMode || r.Address != c.wantAddress)) {
				t.Fatalf("unexpected result %+v error=%v", r, e)
			}
		})
	}
}

func TestDirectLocalRequest(t *testing.T) {
	for _, c := range []struct {
		name, host, remote, header string
		want                       bool
	}{
		{"loopback", "127.0.0.1:3100", "127.0.0.1:54321", "", true},
		{"localhost", "localhost:3100", "127.0.0.1:54321", "", true},
		{"ipv6", "[::1]:3100", "[::1]:54321", "", true},
		{"external_host", "example.invalid", "127.0.0.1:54321", "", false},
		{"external_peer", "localhost", "192.0.2.1:54321", "", false},
		{"forwarded", "localhost", "127.0.0.1:54321", "Forwarded", false},
		{"proxy", "localhost", "127.0.0.1:54321", "X-Forwarded-Host", false},
		{"via", "localhost", "127.0.0.1:54321", "Via", false},
		{"bad_peer", "localhost", "invalid", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "http://127.0.0.1/api/auth/local", nil)
			r.Host = c.host
			r.RemoteAddr = c.remote
			if c.header != "" {
				r.Header.Set(c.header, "fixture")
			}
			if DirectLocalRequest(r) != c.want {
				t.Fatal("unexpected request decision")
			}
		})
	}
	if DirectLocalRequest(nil) {
		t.Fatal("nil request accepted")
	}
}
