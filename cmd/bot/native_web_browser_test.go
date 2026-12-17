package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeWebBrowserSmoke(t *testing.T) {
	dist, chrome := os.Getenv("AGENTBOT_NATIVE_DIST"), os.Getenv("AGENTBOT_CHROME")
	if dist == "" || chrome == "" {
		t.Skip("set AGENTBOT_NATIVE_DIST and AGENTBOT_CHROME for browser smoke")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/config", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mode":"cloud","local_mode":false,"oidc_enabled":true,"manual_enabled":false}`))
	})
	mux.Handle("/", staticSPA(dist))
	svc := httptest.NewServer(mux)
	defer svc.Close()
	for _, page := range []string{"/", "/workspace"} {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, chrome, "--headless=new", "--disable-dev-shm-usage", "--disable-background-networking", "--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "profile"), "--virtual-time-budget=5000", "--window-size=390,844", "--no-proxy-server", "--dump-dom", svc.URL+page)
		raw, err := cmd.Output()
		if err != nil {
			if e, ok := err.(*exec.ExitError); ok {
				t.Log(string(e.Stderr))
			}
			t.Fatal(err)
		}
		if !bytes.Contains(raw, []byte(`id="root"`)) || bytes.Contains(raw, []byte("Carregando o aplicativo.")) || !bytes.Contains(raw, []byte("AgentBot")) {
			t.Fatalf("SPA did not render %s: %.1600s", page, raw)
		}
		h, err := http.Get(svc.URL + page)
		if err != nil {
			t.Fatal(err)
		}
		h.Body.Close()
		if !strings.Contains(strings.Join(h.Header.Values("Link"), ","), "rel=modulepreload") {
			t.Fatal("entry script preload absent")
		}
	}
}
