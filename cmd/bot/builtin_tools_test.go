package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// redirectedFetchClient sends every request to the test server while keeping
// the production URL validation and redirect policy.
func redirectedFetchClient(t *testing.T, server *httptest.Server) func() *http.Client {
	t.Helper()
	target, _ := url.Parse(server.URL)
	return func() *http.Client {
		client := fetchClient()
		transport := client.Transport.(*http.Transport).Clone()
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, target.Host)
		}
		client.Transport = transport
		return client
	}
}

func TestWebFetchExtractsReadableTextAndFollowsSafeRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != fetchUserAgent {
			t.Fatalf("user agent %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "http://docs.example.test/page", http.StatusFound)
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Guia Oficial</title><style>.x{}</style><script>steal()</script></head>
<body><nav>menu</nav><main><h1>Instalação</h1><p>Use a versão <b>1.27</b>.</p><ul><li>Passo um</li><li>Passo dois</li></ul></main>
<form><input value="secret"></form><footer>rodapé</footer></body></html>`))
		case "/big":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("á", 50000)))
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0, 1, 2, 3})
		case "/private-redirect":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "http://docs.example.test/loop", http.StatusFound)
		}
	}))
	t.Cleanup(server.Close)
	previous := fetchHTTPClient
	fetchHTTPClient = redirectedFetchClient(t, server)
	t.Cleanup(func() { fetchHTTPClient = previous })
	ctx := context.Background()

	page, err := fetchPublicPage(ctx, "http://docs.example.test/start", 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "Guia Oficial" || page.URL != "http://docs.example.test/page" || page.ContentType != "text/html" {
		t.Fatalf("page %+v", page)
	}
	for _, want := range []string{"# Instalação", "Use a versão 1.27", "- Passo um", "- Passo dois"} {
		if !strings.Contains(page.Text, want) {
			t.Fatalf("missing %q in %q", want, page.Text)
		}
	}
	if strings.Count(page.Text, "Guia Oficial") != 0 {
		t.Fatalf("title duplicated into body text: %q", page.Text)
	}
	for _, leaked := range []string{"steal", ".x{}", "menu", "secret", "rodapé", "<"} {
		if strings.Contains(page.Text, leaked) {
			t.Fatalf("leaked %q in %q", leaked, page.Text)
		}
	}
	big, err := fetchPublicPage(ctx, "http://docs.example.test/big", 600)
	if err != nil || !big.Truncated || len([]rune(big.Text)) != 600 {
		t.Fatalf("truncation: %v %v %d", err, big.Truncated, len([]rune(big.Text)))
	}
	if _, err = fetchPublicPage(ctx, "http://docs.example.test/binary", 0); !errors.Is(err, errUnsupportedContent) {
		t.Fatalf("binary err=%v", err)
	}
	if _, err = fetchPublicPage(ctx, "http://docs.example.test/private-redirect", 0); err == nil {
		t.Fatal("redirect to metadata address followed")
	}
	if _, err = fetchPublicPage(ctx, "http://docs.example.test/loop", 0); err == nil {
		t.Fatal("redirect loop not bounded")
	}
}

func TestWebFetchBlocksPrivateDestinationsAtValidationAndDial(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1/", "http://10.0.0.5/", "http://169.254.169.254/latest/", "http://[::1]/", "http://[fd00::1]/",
		"http://localhost/", "http://api.localhost/", "http://printer.local/", "http://metadata.internal/", "http://intranet/",
		"https://example.com:8443/", "http://example.com:22/", "https://user:pw@example.com/", "file:///etc/passwd",
		"gopher://example.com/", "ftp://example.com/", "javascript:alert(1)",
	} {
		if _, err := validateFetchURL(raw); err == nil {
			t.Fatalf("%s accepted", raw)
		}
	}
	if _, err := validateFetchURL("https://example.com/path?q=1#frag"); err != nil {
		t.Fatal(err)
	}
	previous := lookupNetIP
	lookupNetIP = func(context.Context, string, string) ([]netip.Addr, error) {
		// DNS rebinding: a public-looking name resolving to a private address.
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.1.2.3")}, nil
	}
	t.Cleanup(func() { lookupNetIP = previous })
	if _, err := fetchPublicPage(context.Background(), "http://rebind.example.test/", 0); !errors.Is(err, errPrivateDestination) {
		t.Fatalf("rebinding err=%v", err)
	}
}

func TestPythonSandboxIsIsolatedBoundedAndCorrect(t *testing.T) {
	path := os.Getenv("CIATTO_BOT_PYTHON_WASM")
	if path == "" {
		t.Skip("set CIATTO_BOT_PYTHON_WASM to the pinned python.wasm")
	}
	ctx := context.Background()
	result, err := runPythonSandbox(ctx, "import math, statistics, json, decimal\nprint(math.factorial(25))\nprint(statistics.median([3,1,2]))\nprint(json.dumps({'ok': True}))\nprint(decimal.Decimal('0.1')+decimal.Decimal('0.2'))")
	if err != nil || result.ExitCode != 0 || result.Stdout != "15511210043330985984000000\n2\n{\"ok\": true}\n0.3\n" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	for name, code := range map[string]string{
		"filesystem": "print(open('/etc/passwd').read())",
		"listing":    "import os; print(os.listdir('/'))",
		"network":    "import socket; socket.create_connection(('1.1.1.1', 80), timeout=2)",
		"subprocess": "import subprocess; subprocess.run(['ls'])",
		"memory":     "x = bytearray(600 * 1024 * 1024); print(len(x))",
		"environ":    "import os; assert not os.environ, dict(os.environ); raise SystemExit(3)",
	} {
		result, err := runPythonSandbox(ctx, code)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if result.ExitCode == 0 || strings.Contains(result.Stdout, "root:") {
			t.Fatalf("%s escaped the sandbox: %+v", name, result)
		}
	}
	result, err = runPythonSandbox(ctx, "print('x' * 100000)")
	if err != nil || !result.Truncated || len(result.Stdout) != pythonMaxOutput {
		t.Fatalf("output cap: %+v %v", result.Truncated, err)
	}
	previous := pythonTimeout
	pythonTimeout = 1500 * time.Millisecond
	t.Cleanup(func() { pythonTimeout = previous })
	started := time.Now()
	result, err = runPythonSandbox(ctx, "while True:\n    pass")
	// The race detector slows the guest substantially; production precision is
	// measured separately without -race.
	if err != nil || !result.TimedOut || result.ExitCode != 124 || time.Since(started) > 30*time.Second {
		t.Fatalf("deadline: %+v %v %v", result, err, time.Since(started))
	}
	// The sandbox remains usable after a killed run.
	if result, err = runPythonSandbox(ctx, "print(2**10)"); err != nil || result.Stdout != "1024\n" {
		t.Fatalf("after timeout: %+v %v", result, err)
	}
	if _, err = runPythonSandbox(ctx, strings.Repeat("x", pythonMaxCodeBytes+1)); !errors.Is(err, errInvalid) {
		t.Fatalf("oversized code err=%v", err)
	}
}

func TestPythonSandboxRefusesTamperedInterpreter(t *testing.T) {
	dir := t.TempDir()
	fake := dir + "/python.wasm"
	if err := os.WriteFile(fake, []byte("\x00asm\x01\x00\x00\x00tampered"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CIATTO_BOT_PYTHON_WASM", fake)
	sandbox := &pythonSandbox{slots: make(chan struct{}, 1)}
	if _, err := sandbox.run(context.Background(), "print(1)"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("tampered interpreter err=%v", err)
	}
}

type fakeAIGateway struct {
	server   *httptest.Server
	requests atomic.Int32
	last     atomic.Value
}

func newFakeAIGateway(t *testing.T, handler func(w http.ResponseWriter, capability string, body map[string]any)) *fakeAIGateway {
	t.Helper()
	g := &fakeAIGateway{}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer service-token-test" {
			t.Fatalf("gateway auth %q", r.Header.Get("Authorization"))
		}
		g.requests.Add(1)
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/assets/") {
			handler(w, "asset:"+strings.TrimPrefix(r.URL.Path, "/v1/assets/"), nil)
			return
		}
		if r.URL.Path != "/v1/capabilities/execute" || r.Header.Get("Idempotency-Key") == "" {
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.last.Store(body)
		capability, _ := body["capability"].(string)
		handler(w, capability, body)
	}))
	t.Cleanup(g.server.Close)
	return g
}

func builtinTestApp(gatewayURL string) *application {
	return &application{cfg: config{gatewayURL: gatewayURL, encryptionKey: "test-key"}, ai: staticAIToken("service-token-test")}
}

func TestWebSearchToolReturnsAnswerWithSafeCitations(t *testing.T) {
	g := newFakeAIGateway(t, func(w http.ResponseWriter, capability string, body map[string]any) {
		input, _ := body["input"].(map[string]any)
		params, _ := body["parameters"].(map[string]any)
		if capability != "web.search" || input["query"] != "versão estável do Go" || params["search_context_size"] != "high" {
			t.Fatalf("body %v", body)
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"capability": "web.search", "output": map[string]any{
			"answer":    "Go 1.27.3 (19/10/2026).",
			"queries":   []string{"go latest stable"},
			"citations": []map[string]string{{"title": "Go downloads", "url": "https://go.dev/dl/"}, {"title": "bad", "url": "javascript:alert(1)"}},
		}}})
	})
	a := builtinTestApp(g.server.URL)
	raw, err := a.callBuiltin(context.Background(), "ws_a", "web_search", json.RawMessage(`{"query":"versão estável do Go","depth":"high"}`))
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := normalizePluginCallResult(raw)
	if err != nil || evidence.IsError {
		t.Fatalf("evidence %+v %v", evidence, err)
	}
	if !strings.Contains(evidence.Text, "Go 1.27.3") || !strings.Contains(evidence.Text, "1. Go downloads — https://go.dev/dl/") || strings.Contains(evidence.Text, "javascript") {
		t.Fatalf("text %q", evidence.Text)
	}
	// Schema validation rejects unknown or missing arguments before the gateway.
	before := g.requests.Load()
	for _, bad := range []string{`{}`, `{"query":"x","extra":1}`, `{"query":"ok","depth":"max"}`} {
		if _, err := a.callBuiltin(context.Background(), "ws_a", "web_search", json.RawMessage(bad)); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
	if g.requests.Load() != before {
		t.Fatal("invalid arguments reached the gateway")
	}
}

func TestBuiltinToolErrorsAreSafeAndVisible(t *testing.T) {
	g := newFakeAIGateway(t, func(w http.ResponseWriter, capability string, body map[string]any) {
		writeJSON(w, 503, map[string]any{"error": map[string]any{"code": "CAPABILITY_UNAVAILABLE", "message": "internal http://10.0.0.1 detail"}})
	})
	a := builtinTestApp(g.server.URL)
	raw, err := a.callBuiltin(context.Background(), "ws_a", "web_search", json.RawMessage(`{"query":"x y"}`))
	if err != nil {
		t.Fatal(err)
	}
	evidence, _ := normalizePluginCallResult(raw)
	if !evidence.IsError || !strings.Contains(evidence.Text, "CAPABILITY_UNAVAILABLE") || strings.Contains(evidence.Text, "10.0.0.1") {
		t.Fatalf("evidence %+v", evidence)
	}
	a.ai = nil
	raw, _ = a.callBuiltin(context.Background(), "ws_a", "web_search", json.RawMessage(`{"query":"x y"}`))
	evidence, _ = normalizePluginCallResult(raw)
	if !evidence.IsError || !strings.Contains(evidence.Text, "credencial") {
		t.Fatalf("missing credential evidence %+v", evidence)
	}
}

func TestGeneratedImagesAreBoundToTheGeneratingWorkspace(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfake")
	g := newFakeAIGateway(t, func(w http.ResponseWriter, capability string, body map[string]any) {
		switch capability {
		case "image.generate":
			if body["prompt"] != "logo minimalista verde" {
				t.Fatalf("prompt %v", body["prompt"])
			}
			writeJSON(w, 200, map[string]any{"data": map[string]any{"assets": []map[string]string{{"id": "asset_img1", "mime_type": "image/png"}}}})
		case "asset:asset_img1":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case "asset:asset_svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte("<svg onload=alert(1)>"))
		default:
			t.Fatalf("unexpected capability %s", capability)
		}
	})
	a := builtinTestApp(g.server.URL)
	raw, err := a.callBuiltin(context.Background(), "ws_a", "generate_image", json.RawMessage(`{"prompt":"logo minimalista verde"}`))
	if err != nil {
		t.Fatal(err)
	}
	evidence, _ := normalizePluginCallResult(raw)
	sig := a.assetSignature("ws_a", "asset_img1")
	want := "![logo minimalista verde](/api/assets/asset_img1?sig=" + sig + ")"
	if !strings.Contains(evidence.Text, want) {
		t.Fatalf("markdown missing: %q", evidence.Text)
	}
	serve := func(ws, id, sig string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/assets/"+id+"?sig="+sig, nil)
		req.SetPathValue("id", id)
		w := httptest.NewRecorder()
		a.assetHTTP(w, req, actor{workspace: ws})
		return w
	}
	if w := serve("ws_a", "asset_img1", sig); w.Code != 200 || w.Body.String() != string(png) || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("owner asset %d", w.Code)
	}
	before := g.requests.Load()
	if w := serve("ws_b", "asset_img1", sig); w.Code != http.StatusNotFound {
		t.Fatalf("foreign workspace read asset: %d", w.Code)
	}
	if w := serve("ws_a", "asset_img1", strings.Repeat("A", 32)); w.Code != http.StatusNotFound {
		t.Fatalf("forged signature accepted: %d", w.Code)
	}
	if g.requests.Load() != before {
		t.Fatal("unauthorized asset request reached the gateway")
	}
	if w := serve("ws_a", "asset_svg", a.assetSignature("ws_a", "asset_svg")); w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("svg served: %d", w.Code)
	}
}

func TestNativeToolsAreAlwaysInCatalogAndReadOnly(t *testing.T) {
	views := builtinToolViews()
	if len(views) != 4 {
		t.Fatalf("native tools %d", len(views))
	}
	for _, view := range views {
		if view.PluginID != builtinPluginID || !view.ReadOnly || !json.Valid(view.InputSchema) {
			t.Fatalf("bad view %+v", view)
		}
	}
	many := make([]pluginToolView, 0, 80)
	for i := 0; i < 80; i++ {
		many = append(many, pluginToolView{PluginID: "plugin_x", Tool: "tool_" + string(rune('a'+i%26)) + string(rune('a'+i/26))})
	}
	selected := ensureBuiltinToolViews(selectRelevantToolViews(many, "qualquer coisa", 48))
	natives := 0
	for _, tool := range selected {
		if tool.PluginID == builtinPluginID {
			natives++
		}
	}
	if natives != 4 {
		t.Fatalf("native tools dropped by selection: %d", natives)
	}
	if !strings.Contains(pluginToolCatalogPrompt(selected), "FERRAMENTAS NATIVAS") {
		t.Fatal("native tool guidance missing from planner catalog")
	}
	a := &application{}
	ok, err := a.pluginActionIsReadOnly(context.Background(), "ws", action{Action: "plugin", PluginID: builtinPluginID, Tool: "run_python"})
	if err != nil || !ok {
		t.Fatalf("native read-only: %v %v", ok, err)
	}
	if _, err = a.callPlugin(context.Background(), "ws", "bot", builtinPluginID, "drop_database", nil); err == nil {
		t.Fatal("unknown native tool accepted")
	}
}

func TestPythonSandboxStatusReflectsLoadOutcome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CIATTO_BOT_PYTHON_WASM", dir+"/missing.wasm")
	sandbox := &pythonSandbox{slots: make(chan struct{}, 1)}
	if sandbox.state.Load() != 0 {
		t.Fatal("fresh sandbox must report loading")
	}
	if err := sandbox.load(); err == nil || sandbox.state.Load() != 2 {
		t.Fatalf("missing interpreter must report unavailable: %v %d", err, sandbox.state.Load())
	}
}
