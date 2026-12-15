package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestStaticSPAFaviconUsesOriginalAppIcon(t *testing.T) {
	directory := t.TempDir()
	icon := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0}
	if err := os.WriteFile(filepath.Join(directory, "favicon.png"), icon, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "index.html"), []byte("<html>SPA</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	staticSPA(directory).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/favicon.png", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d", recorder.Code)
	}
	if !bytes.Equal(recorder.Body.Bytes(), icon) {
		t.Fatalf("favicon route returned different bytes")
	}
	if got := recorder.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("content type %q", got)
	}
	fallback := httptest.NewRecorder()
	staticSPA(directory).ServeHTTP(fallback, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if fallback.Code != http.StatusOK || !bytes.Contains(fallback.Body.Bytes(), []byte("SPA")) {
		t.Fatalf("SPA fallback was changed: %d", fallback.Code)
	}
}

func TestOpenStaticSPASVGFavicon(t *testing.T) {
	directory := t.TempDir()
	icon := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><path d="M0 0h10v10z"/></svg>`)
	if err := os.WriteFile(filepath.Join(directory, "index.html"), []byte("<html>SPA</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := staticSPA(directory)
	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatal("missing SVG must not return SPA")
	}
	if err := os.WriteFile(filepath.Join(directory, "favicon.svg"), icon, 0600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "/favicon.svg", nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" || w.Header().Get("Cache-Control") != "public, max-age=86400" {
			t.Fatalf("invalid SVG response: %d %v", w.Code, w.Header())
		}
		if method == http.MethodGet && !bytes.Equal(w.Body.Bytes(), icon) {
			t.Fatal("SVG contents differ")
		}
		if method == http.MethodHead && w.Body.Len() != 0 {
			t.Fatal("HEAD returned body")
		}
	}
}
