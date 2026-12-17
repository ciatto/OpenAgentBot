package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticDeliveryNegotiatesPrecompressedRepresentations(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(strings.Repeat("console.log('ciatto');\n", 100))
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(original); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	// The Brotli artifact is checked against its exact wire bytes here.
	// The frontend build verifies actual compression separately.
	brotli := []byte{0x1b, 0x1a, 0x01, 0x00}
	for name, data := range map[string][]byte{
		"assets/app-123abc.js": original, "assets/app-123abc.js.gz": compressed.Bytes(),
		"assets/app-123abc.js.br": brotli, "assets/current.js": original, "index.html": []byte("<html>Ciatto Bot</html>"),
		"robots.txt":  []byte("User-agent: *\nDisallow: /api/\n"),
		"sitemap.xml": []byte("<urlset/>"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	handler := staticSPA(dir)
	for _, tc := range []struct {
		name, method, accept, rangeHeader, encoding string
		status                                      int
		body                                        []byte
	}{
		{"identity", "GET", "", "", "", 200, original},
		{"gzip", "GET", "gzip", "", "gzip", 200, compressed.Bytes()},
		{"brotli preferred", "GET", "gzip, br", "", "br", 200, brotli},
		{"quality", "GET", "br;q=0.2,gzip;q=0.8", "", "gzip", 200, compressed.Bytes()},
		{"exclusion", "GET", "br;q=0,gzip;q=0", "", "", 200, original},
		{"wildcard exclusion", "GET", "br;q=0,*;q=0.5", "", "gzip", 200, compressed.Bytes()},
		{"not acceptable", "GET", "identity;q=0,*;q=0", "", "", 406, nil},
		{"head", "HEAD", "br", "", "br", 200, nil},
		{"range", "GET", "gzip", "bytes=0-9", "", 206, original[:10]},
		{"compressed only range", "GET", "br,identity;q=0", "bytes=0-1", "br", 200, brotli},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/assets/app-123abc.js", nil)
			req.Header.Set("Accept-Encoding", tc.accept)
			if tc.rangeHeader != "" {
				req.Header.Set("Range", tc.rangeHeader)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tc.status || w.Header().Get("Content-Encoding") != tc.encoding {
				t.Fatalf("status=%d encoding=%q", w.Code, w.Header().Get("Content-Encoding"))
			}
			if tc.body != nil && !bytes.Equal(w.Body.Bytes(), tc.body) {
				t.Fatalf("representation mismatch: got %d bytes, want %d", w.Body.Len(), len(tc.body))
			}
			if tc.method == "HEAD" && (w.Body.Len() != 0 || w.Header().Get("Content-Length") != "4") {
				t.Fatalf("HEAD did not report encoded length")
			}
			if tc.status != 406 && (!strings.Contains(w.Header().Get("Vary"), "Accept-Encoding") ||
				!strings.Contains(w.Header().Get("Content-Type"), "javascript") ||
				!strings.Contains(w.Header().Get("Cache-Control"), "immutable") ||
				!strings.HasPrefix(w.Header().Get("Server-Timing"), "static;dur=")) {
				t.Fatalf("incorrect headers: %v", w.Header())
			}
			if tc.encoding == "gzip" {
				reader, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				decoded, err := io.ReadAll(reader)
				if err != nil || !bytes.Equal(decoded, original) {
					t.Fatalf("gzip round trip failed: %v", err)
				}
			}
		})
	}
	mutable := httptest.NewRecorder()
	handler.ServeHTTP(mutable, httptest.NewRequest("GET", "/assets/current.js", nil))
	if mutable.Code != 200 || mutable.Header().Get("Cache-Control") != "public, max-age=0, must-revalidate" {
		t.Fatalf("mutable resource cache policy: %d %v", mutable.Code, mutable.Header())
	}
	for _, tc := range []struct {
		path, contains string
		status         int
	}{
		{"/robots.txt", "User-agent:", 200},
		{"/sitemap.xml", "<urlset/>", 200},
		{"/workspace", "Ciatto Bot", 200},
		{"/api/missing", "NOT_FOUND", 404},
		{"/.well-known/missing", "", 404},
		{"/metrics", "", 404},
		{"/assets/app-123abc.js.gz", "", 404},
		{"/assets/missing.js", "", 404},
		{"/assets/", "", 404},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) {
			t.Errorf("%s: status=%d body=%q", tc.path, w.Code, w.Body.String())
		}
	}
}

func TestLivenessAliasesAndRequestIdentity(t *testing.T) {
	mux := http.NewServeMux()
	registerLiveness(mux, "cloud")
	handler := withRequestID(mux)
	ids := map[string]bool{}
	for _, path := range []string{"/health/live", "/healthz"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-Request-ID", "untrusted")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		var value map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil || w.Code != 200 ||
			value["status"] != "ok" || value["service"] != "ciatto-bot" {
			t.Fatalf("%s invalid liveness: %s", path, w.Body.String())
		}
		id := w.Header().Get("X-Request-Id")
		if id == "" || id == "untrusted" || ids[id] {
			t.Fatalf("invalid request identity %q", id)
		}
		ids[id] = true
	}
}

func TestStaticDeliveryMissingProtocolRoutesDoNotReturnSPA(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>shell</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := staticSPA(dir)
	for _, path := range []string{"/v1", "/v1/unknown", "/status", "/openapi.json", "/openapi.yaml", "/llms.txt", "/.well-known/unknown", "/status.html", "/llms-full.txt", "/agents.txt", "/plugin.json", "/auth.md", "/feed.xml", "/terms-of-use.md"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<html>") {
			t.Errorf("%s: status=%d body=%q", path, rec.Code, rec.Body.String())
		}
	}
}

func TestPublicDiscoveryMatchesHandlers(t *testing.T) {
	dir := filepath.Join("..", "..", "web", "public")
	mux := http.NewServeMux()
	registerLiveness(mux, "cloud")
	mux.HandleFunc("GET /api/auth/config", consoleAuthConfigHandler(config{}))
	newProcessMetrics().register(mux, "")
	mux.Handle("/", staticSPA(dir))
	for _, resource := range []struct{ path, mime string }{
		{"/openapi.json", "application/json"},
		{"/llms.txt", "text/plain"},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, resource.path, nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), resource.mime) {
			t.Fatalf("%s: status=%d headers=%v", resource.path, w.Code, w.Header())
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	var spec struct {
		OpenAPI string `json:"openapi"`
		Paths   map[string]struct {
			Get struct {
				Responses map[string]struct {
					Content map[string]struct {
						Schema struct {
							Required   []string
							Properties map[string]json.RawMessage
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil || spec.OpenAPI != "3.1.0" {
		t.Fatalf("invalid OpenAPI document: %v", err)
	}
	for _, path := range []string{"/health/live", "/healthz", "/api/auth/config", "/status"} {
		response := spec.Paths[path].Get.Responses["200"].Content["application/json"].Schema
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var actual map[string]json.RawMessage
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &actual) != nil {
			t.Fatalf("%s: invalid runtime response", path)
		}
		if len(response.Required) != len(actual) || len(response.Properties) != len(actual) {
			t.Fatalf("%s: contract fields differ from runtime", path)
		}
		for _, key := range response.Required {
			if _, ok := actual[key]; !ok {
				t.Errorf("%s: missing %s", path, key)
			}
		}
	}
	if _, ok := spec.Paths["/metrics"].Get.Responses["401"]; !ok {
		t.Fatal("missing monitoring authentication failure contract")
	}
	if _, ok := spec.Paths["/metrics"].Get.Responses["404"]; !ok {
		t.Fatal("missing disabled monitoring contract")
	}
	if _, ok := spec.Paths["/health/ready"].Get.Responses["503"]; !ok {
		t.Fatal("missing readiness failure contract")
	}
}

func TestStaticEntryPreloadsOnlyExistingLocalAssets(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"index.html":               `<script src="/assets/index-123abc.js"></script><script src="/assets/index-JPMWJ2P7.js"></script><link href="/assets/index-456def.css"><link href="/assets/index-000000.css"><script src="https://other.invalid/assets/index-123abc.js"></script>`,
		"assets/index-123abc.js":   "script",
		"assets/index-JPMWJ2P7.js": "native script",
		"assets/index-456def.css":  "style",
		"openapi.json":             "{}",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := staticSPA(dir)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	links := strings.Join(w.Header().Values("Link"), ",")
	if w.Code != 200 || !strings.Contains(links, "</assets/index-123abc.js>; rel=modulepreload") ||
		!strings.Contains(links, "</assets/index-JPMWJ2P7.js>; rel=modulepreload") || !strings.Contains(links, "</assets/index-456def.css>; rel=preload") || !strings.Contains(links, "</openapi.json>; rel=service-desc") ||
		strings.Contains(links, "000000") || strings.Contains(links, "other.invalid") {
		t.Fatalf("unexpected links %q", links)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/assets/index-123abc.js", nil))
	if w.Header().Get("Link") != "" {
		t.Fatal("asset response must not preload entry resources")
	}
}

// The SaaS frontend uses OAuth/plugin popups; "same-origin" would sever
// popup.opener and break the existing integration callback.
func TestStaticSPAAuthPopupCompatibleOpenerPolicy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>Ciatto Bot</title>"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/workspace"} {
		w := httptest.NewRecorder()
		staticSPA(dir).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status=%d", path, w.Code)
		}
		if got := w.Header().Get("Cross-Origin-Opener-Policy"); got != "same-origin-allow-popups" {
			t.Fatalf("%s: opener policy %q", path, got)
		}
	}
}

// Unknown /.well-known endpoints must stay 404; the one reviewed security
// contact is an explicit public static resource, not the SPA HTML fallback.
func TestStaticSPASecurityDisclosureWithoutFallback(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".well-known"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		"index.html":               "<html><body>private application</body></html>",
		".well-known/security.txt": "Contact: https://github.com/ciatto/ciatto-bot/security/advisories/new\\n",
	} {
		target := filepath.Join(dir, path)
		if err := os.WriteFile(target, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		path     string
		status   int
		expected string
	}{
		{"/.well-known/security.txt", 200, "Contact:"},
		{"/.well-known/private.json", 404, ""},
	} {
		w := httptest.NewRecorder()
		staticSPA(dir).ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || (tc.expected != "" && !strings.Contains(w.Body.String(), tc.expected)) {
			t.Fatalf("path=%s status=%d content=%s", tc.path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "private application") {
			t.Fatalf("SPA fallback exposed for %s", tc.path)
		}
	}
}
