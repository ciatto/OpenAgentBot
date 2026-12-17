package main

import (
	"crypto/rand"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func registerLiveness(mux *http.ServeMux, mode string) {
	live := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"service": "ciatto-bot", "version": version, "mode": mode, "status": "ok"})
	}
	mux.HandleFunc("GET /health/live", live)
	mux.HandleFunc("GET /healthz", live)
}

// encodingQuality honors explicit preferences (including exclusions) before a
// wildcard. An absent header does not opt in to compressed representations.
func encodingQuality(header, encoding string) float64 {
	quality, wildcard := -1.0, -1.0
	for _, item := range strings.Split(header, ",") {
		parts := strings.Split(item, ";")
		name := strings.ToLower(strings.TrimSpace(parts[0]))
		if name != encoding && name != "*" {
			continue
		}
		q := 1.0
		for _, param := range parts[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(param), "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil || !(v >= 0 && v <= 1) {
					q = 0
				} else {
					q = v
				}
			}
		}
		if name == encoding {
			quality = q
		} else {
			wildcard = q
		}
	}
	if quality >= 0 {
		return quality
	}
	if encoding == "identity" {
		if wildcard == 0 {
			return 0
		}
		return 1
	}
	if wildcard >= 0 {
		return wildcard
	}
	return 0
}

// Only fingerprinted build assets are immutable; mutable assets must revalidate.
var fingerprintedAsset = regexp.MustCompile(`-(?:[0-9a-f]{6,}|[A-Z2-7]{8})\.[a-zA-Z0-9]+$`)

// Resolve critical assets once from the generated SPA entrypoint. Only
// local fingerprinted entry resources are eligible for preload.
var entryAsset = regexp.MustCompile(`(?:src|href)="(/assets/index-(?:[0-9a-f]{6,}|[A-Z2-7]{8})[.](?:css|js))"`)

func staticEntryLinks(dist string) []string {
	html, err := os.ReadFile(filepath.Join(dist, "index.html"))
	if err != nil {
		return nil
	}
	var links []string
	seen := map[string]bool{}
	for _, match := range entryAsset.FindAllSubmatch(html, -1) {
		url := string(match[1])
		if seen[url] {
			continue
		}
		info, err := os.Stat(filepath.Join(dist, strings.TrimPrefix(url, "/")))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		seen[url] = true
		if strings.HasSuffix(url, ".css") {
			links = append(links, "<"+url+">; rel=preload; as=style; crossorigin")
		} else {
			links = append(links, "<"+url+">; rel=modulepreload; as=script; crossorigin")
		}
	}
	if info, err := os.Stat(filepath.Join(dist, "openapi.json")); err == nil && info.Mode().IsRegular() {
		links = append(links, "</openapi.json>; rel=service-desc; type=application/json")
	}
	return links
}

func staticSPA(dist string) http.Handler {
	entryLinks := staticEntryLinks(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		if strings.HasPrefix(clean, "/api/") || clean == "/api" || strings.HasPrefix(clean, "/v1/") || clean == "/v1" {
			writeError(w, 404, "NOT_FOUND", "Not found")
			return
		}
		name, cache := "index.html", "no-store"
		switch {
		case clean == "/favicon.png" || clean == "/favicon.svg":
			name, cache = strings.TrimPrefix(clean, "/"), "public, max-age=86400"
		case clean == "/assets":
			http.NotFound(w, r)
			return
		case strings.HasPrefix(clean, "/assets/"):
			name, cache = strings.TrimPrefix(clean, "/"), "public, max-age=0, must-revalidate"
			if fingerprintedAsset.MatchString(path.Base(name)) {
				cache = "public, max-age=31536000, immutable"
			}
			if strings.HasSuffix(name, ".br") || strings.HasSuffix(name, ".gz") {
				http.NotFound(w, r)
				return
			}
		case clean == "/robots.txt" || clean == "/sitemap.xml" || clean == "/openapi.json" || clean == "/llms.txt" || clean == "/.well-known/security.txt":
			name, cache = strings.TrimPrefix(clean, "/"), "public, max-age=3600"
		case strings.HasPrefix(clean, "/.well-known/") || clean == "/metrics" || clean == "/status" || clean == "/openapi.yaml" ||
			clean == "/status.html" || clean == "/llms-full.txt" || clean == "/agents.txt" || clean == "/plugin.json" ||
			clean == "/auth.md" || clean == "/feed.xml" || clean == "/terms-of-use.md":
			// Unimplemented protocol endpoints must not impersonate successful
			// resources by returning the authenticated application's HTML.
			http.NotFound(w, r)
			return
		}
		file := filepath.Join(dist, filepath.FromSlash(name))
		original, err := os.Open(file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer original.Close()
		info, err := original.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", cache)
		if name == "index.html" {
			// Preserve cross-origin OAuth/plugin popups while isolating
			// unrelated top-level browsing contexts.
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin-allow-popups")
			for _, link := range entryLinks {
				w.Header().Add("Link", link)
			}
		}
		if contentType := mime.TypeByExtension(filepath.Ext(name)); contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.Header().Add("Vary", "Accept-Encoding")
		w.Header().Set("Server-Timing", fmt.Sprintf("static;dur=%.3f", float64(time.Since(started).Microseconds())/1000))
		accept := r.Header.Get("Accept-Encoding")
		br, gz := encodingQuality(accept, "br"), encodingQuality(accept, "gzip")
		encodings := []struct {
			name, suffix string
			quality      float64
		}{{"br", ".br", br}, {"gzip", ".gz", gz}}
		if gz > br {
			encodings[0], encodings[1] = encodings[1], encodings[0]
		}
		identity := encodingQuality(accept, "identity")
		// Serve identity ranges for ordinary resume/download requests. Ignore
		// Range for compressed-only clients: ServeContent does not recalculate
		// Content-Length for an encoded range, and encoded multipart ranges
		// are not supported by this handler.
		if r.Header.Get("Range") == "" || identity == 0 {
			for _, encoding := range encodings {
				if encoding.quality <= 0 {
					continue
				}
				compressed, err := os.Open(file + encoding.suffix)
				if err != nil {
					continue
				}
				stat, err := compressed.Stat()
				if err != nil || !stat.Mode().IsRegular() {
					compressed.Close()
					continue
				}
				w.Header().Set("Content-Encoding", encoding.name)
				w.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
				encodedRequest := r
				if r.Header.Get("Range") != "" {
					encodedRequest = r.Clone(r.Context())
					encodedRequest.Header.Del("Range")
					encodedRequest.Header.Del("If-Range")
				}
				http.ServeContent(w, encodedRequest, name, info.ModTime(), compressed)
				compressed.Close()
				return
			}
		}
		if identity == 0 {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "No acceptable content encoding", http.StatusNotAcceptable)
			return
		}
		http.ServeContent(w, r, name, info.ModTime(), original)
	})
}

func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Generate at the trust boundary; never trust a caller-supplied ID.
		id := rand.Text()
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r)
	})
}
