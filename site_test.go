package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestStaticReleaseCacheAndPrivatePaths(t *testing.T) {
	s := &server{configuration: configuration{origin: "https://harmony.invalid", secure: true}}
	h := s.handler()
	get := func(method, route, accept, tag string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "https://harmony.invalid"+route, nil)
		req.Header.Set("Accept-Encoding", accept)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	home := get("GET", "/", "", "")
	if home.Code != 200 || home.Header().Get("Cache-Control") != "no-store" || home.Header().Get("ETag") != "" {
		t.Fatalf("entrypoint must revalidate %d", home.Code)
	}
	raw := home.Body.String()
	prefix := regexp.MustCompile("/static/[a-f0-9]{24}/").FindString(raw)
	if prefix == "" || !strings.Contains(raw, prefix+"auth.js") || !strings.Contains(raw, "href=\"/manifest.webmanifest\"") || strings.Contains(raw, prefix+"app.js") || strings.Contains(raw, prefix+"nacl-fast") {
		t.Fatal("entrypoint must keep sign-in independent")
	}
	if strings.Contains(raw, "rnnoise") || strings.Contains(raw, "speaking.js") {
		t.Fatal("call processing must not be preloaded on the sign-in screen")
	}
	policy := home.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "script-src 'self' 'wasm-unsafe-eval'") || strings.Contains(policy, "'unsafe-eval'") {
		t.Fatal("only same-origin script and WebAssembly compilation should be enabled")
	}
	wasm := get("GET", prefix+"rnnoise.wasm", "gzip", "")
	binary, err := assets.ReadFile("web/rnnoise.wasm")
	if err != nil || wasm.Code != 200 || wasm.Header().Get("Content-Type") != "application/wasm" ||
		!strings.Contains(wasm.Header().Get("Cache-Control"), "immutable") || !bytes.Equal(wasm.Body.Bytes(), binary) {
		t.Fatal("the versioned RNNoise binary must be served intact with the WASM MIME type")
	}
	for _, name := range []string{"style.css", "auth.js", "ui.js", "app.js", "icons.js", "calls.js", "privacy.js", "nacl-fast.min.js", "panels.css", "noise.js", "noise-controls.js", "audio-graph.js", "speaking.js", "rnnoise-worklet.js"} {
		a := get("GET", prefix+name, "br, gzip;q=0", "")
		b := get("GET", prefix+name, "br, gzip;q=0.8", "")
		if a.Code != 200 || b.Code != 200 || !strings.Contains(b.Header().Get("Cache-Control"), "immutable") || a.Header().Get("ETag") == "" || a.Header().Get("ETag") == b.Header().Get("ETag") || b.Header().Get("Vary") != "Accept-Encoding" || a.Header().Get("Content-Encoding") != "" || b.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("bad release asset %s", name)
		}
		z, err := gzip.NewReader(b.Body)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := io.ReadAll(z)
		if err != nil || !bytes.Equal(payload, a.Body.Bytes()) {
			t.Fatal("mismatched encoding", name)
		}
		z.Close()
		rawAsset, err := assets.ReadFile("web/" + name)
		if err != nil || !bytes.Equal(rawAsset, payload) {
			t.Fatalf("asset mismatch %s", name)
		}
		tag := a.Header().Get("ETag")
		if cached := get("GET", prefix+name, "", "W/"+tag); cached.Code != 304 || cached.Body.Len() != 0 {
			t.Fatal("conditional GET", name)
		}
		if stale := get("GET", prefix+name, "gzip", tag); stale.Code != 200 {
			t.Fatal("encoding changed", name)
		}
		if head := get("HEAD", prefix+name, "", ""); head.Code != 200 || head.Header().Get("Content-Length") != strconv.Itoa(a.Body.Len()) || head.Body.Len() != 0 {
			t.Fatal("HEAD", name)
		}
	}
	for _, name := range []string{"/sw.js", "/api/missing", "/api/files/absent", "/api/storage", "/api/me", "/healthz", "/ws", prefix + "index.html", prefix + "sw.js", prefix + "api/me", "/static/earlier/auth.js"} {
		response := get("GET", name, "gzip", "*")
		if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("ETag") != "" || response.Code == http.StatusNotModified {
			t.Fatalf("unexpected cache policy %s", name)
		}
		if strings.HasPrefix(name, "/static/") && response.Code != 404 {
			t.Fatal("release path fallback", name)
		}
	}
	if r := get("GET", "/auth.js", "", ""); r.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatal("legacy module must revalidate after an upgrade")
	}
}
