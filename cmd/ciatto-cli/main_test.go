package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAllowedOriginPreventsTokenLeakage(t *testing.T) {
	for _, bad := range []string{
		"http://outside.example", "https://user:pass@example.com", "https://example.com/path",
		"https://example.com?api_token=abc", "https://example.com#frag", "file:///tmp/a",
		"https://", "http://192.168.1.20:3100",
	} {
		if _, err := allowedOrigin(bad); err == nil {
			t.Errorf("unsafe origin accepted: %q", bad)
		}
	}
	for _, good := range []string{"https://bot.ciatto.app", "https://bot.ciatto.app:443", "http://localhost:3100", "http://127.0.0.1:3100", "http://[::1]:3100"} {
		if _, err := allowedOrigin(good); err != nil {
			t.Errorf("local or HTTPS origin rejected: %s: %v", good, err)
		}
	}
}

func TestCLIRunUsesScopedBearerAndVerifiesCompletion(t *testing.T) {
	seen := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cbt_test_command_0123456789012345" {
			t.Errorf("bearer missing")
		}
		if r.Method != "POST" || r.URL.Path != "/v1/agents/ciatto/chat" {
			t.Errorf("unexpected route: %s %s", r.Method, r.URL.Path)
		}
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["message"] != "Faça análise" || in["wait"] != true {
			t.Errorf("unexpected payload: %#v", in)
		}
		seen++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"succeeded","task_id":"task_1","reply":"Feito"}`)
	}))
	defer srv.Close()
	t.Setenv("CIATTO_BOT_API_URL", srv.URL)
	t.Setenv("CIATTO_BOT_API_TOKEN", "cbt_test_command_0123456789012345")
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", "")
	out, code := run(context.Background(), []string{"run", "--agent", "ciatto", "--message", "Faça análise", "--wait", "--json"})
	if code != exitOK || !out.OK || out.Status != "succeeded" || seen != 1 {
		t.Fatalf("expected completed task: code=%d %+v seen=%d", code, out, seen)
	}
}

func TestCLIHonorsAuthenticationAndUnfinishedResults(t *testing.T) {
	state := "running"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if state == "forbidden" {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":"forbidden"}`)
			return
		}
		if state == "running" {
			w.WriteHeader(http.StatusAccepted)
		}
		fmt.Fprintf(w, `{"status":%q,"task_id":"task_1"}`, state)
	}))
	defer srv.Close()
	t.Setenv("CIATTO_BOT_API_URL", srv.URL)
	t.Setenv("CIATTO_BOT_API_TOKEN", "cbt_test_command_0123456789012345")
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", "")
	args := []string{"run", "--agent", "ciatto", "--message", "Olá", "--wait"}
	out, code := run(context.Background(), args)
	if code != exitIncomplete || out.OK || out.Status != "running" {
		t.Fatalf("unfinished treated as success: %d %+v", code, out)
	}
	args = []string{"run", "--agent", "ciatto", "--message", "Olá"}
	out, code = run(context.Background(), args)
	if code != exitOK || !out.OK || out.Status != "running" {
		t.Fatalf("queued request not distinguished: %d %+v", code, out)
	}
	state = "failed"
	out, code = run(context.Background(), []string{"run", "--agent", "ciatto", "--message", "Olá", "--wait"})
	if code != exitRemote || out.OK {
		t.Fatalf("failed execution called success: %d %+v", code, out)
	}
	state = "forbidden"
	out, code = run(context.Background(), args)
	if code != exitAuth || out.OK {
		t.Fatalf("unauthorized call accepted: %d %+v", code, out)
	}
}

func TestCLIWorkflowAndReadonlyRouting(t *testing.T) {
	var routes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes = append(routes, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/trigger") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["hello"] != "world" {
				t.Errorf("bad workflow payload: %#v", body)
			}
			fmt.Fprint(w, `{"status":"succeeded","id":"wfrun_1"}`)
		} else {
			fmt.Fprint(w, `{"agents":[],"workflows":[],"items":[]}`)
		}
	}))
	defer srv.Close()
	t.Setenv("CIATTO_BOT_API_URL", srv.URL)
	t.Setenv("CIATTO_BOT_API_TOKEN", "cbt_test_command_0123456789012345")
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", "")
	file := filepath.Join(t.TempDir(), "payload.json")
	if err := os.WriteFile(file, []byte(`{"hello":"world"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		{"agents", "list"}, {"workflows", "list"}, {"approvals", "list"},
		{"workflows", "trigger", "--id", "wf_1", "--input", file},
	}
	for _, args := range cases {
		out, code := run(context.Background(), args)
		if code != exitOK || !out.OK {
			t.Fatalf("%v code=%d %+v", args, code, out)
		}
	}
	expected := []string{"GET /v1/agents", "GET /v1/workflows", "GET /v1/approvals", "POST /v1/workflows/wf_1/trigger"}
	if fmt.Sprint(routes) != fmt.Sprint(expected) {
		t.Fatalf("wrong routes: %#v", routes)
	}
	if _, code := run(context.Background(), []string{"workflows", "trigger", "--id", "../etc", "--input", file}); code != exitArgs {
		t.Fatal("path traversal accepted")
	}
}

func TestCLITokenFilePrivate(t *testing.T) {
	t.Setenv("CIATTO_BOT_API_TOKEN", "")
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte("cbt_test_command_0123456789012345"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", p)
	if _, err := tokenFromEnv(); err == nil {
		t.Fatal("permissive secret file accepted")
	}
	if err := os.Chmod(p, 0600); err != nil {
		t.Fatal(err)
	}
	if tok, err := tokenFromEnv(); err != nil || !strings.HasPrefix(tok, "cbt_") {
		t.Fatalf("private token denied: %v", err)
	}
}

func TestOpenCLIRequiresExplicitOrigin(t *testing.T) {
	t.Setenv("CIATTO_BOT_API_URL", "")
	t.Setenv("CIATTO_BOT_API_TOKEN", "cbt_synthetic_fixture_only")
	t.Setenv("CIATTO_BOT_API_TOKEN_FILE", "")
	if _, err := makeClient(); err == nil {
		t.Fatal("missing origin accepted")
	}
	t.Setenv("CIATTO_BOT_API_URL", "https://example.invalid?")
	if _, err := makeClient(); err == nil {
		t.Fatal("ambiguous origin accepted")
	}
	t.Setenv("CIATTO_BOT_API_URL", "http://127.0.0.1:3100")
	c, err := makeClient()
	if err != nil || c.base != "http://127.0.0.1:3100" {
		t.Fatal("explicit loopback origin refused")
	}
}
