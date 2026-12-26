package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// Only public release assets are eligible for caching. A change anywhere in
// the dependency tree gives that release its own path, including relative ES
// imports and CSS. Neither keys nor dynamic responses enter this map.
type publicAsset struct {
	contentType     string
	raw, compressed []byte
	etag            string
}

func gzipOK(accept string) bool {
	for _, coding := range strings.Split(accept, ",") {
		name, params, _ := strings.Cut(coding, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if q, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			n, err := strconv.ParseFloat(strings.TrimSpace(q), 64)
			return err == nil && n > 0 && n <= 1
		}
		return true
	}
	return false
}

var publicSite = sync.OnceValue(buildSite)

func buildSite() http.Handler {
	mime := map[string]string{".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
		".wasm": "application/wasm", ".html": "text/html; charset=utf-8", ".woff2": "font/woff2", ".webmanifest": "application/manifest+json",
		".png": "image/png", ".webp": "image/webp", ".avif": "image/avif", ".svg": "image/svg+xml", ".txt": "text/plain; charset=utf-8"}
	entries, err := fs.ReadDir(assets, "web")
	if err != nil {
		panic(err)
	}
	contents := make(map[string]publicAsset, len(entries))
	tree := sha256.New()
	for _, entry := range entries {
		name := entry.Name()
		kind := mime[path.Ext(name)]
		if entry.IsDir() || kind == "" {
			continue
		}
		data, err := assets.ReadFile("web/" + name)
		if err != nil {
			panic(err)
		}
		sum := sha256.Sum256(data)
		tree.Write([]byte(name))
		tree.Write(sum[:])
		contents[name] = publicAsset{contentType: kind, raw: data}
	}
	prefix := "/static/" + hex.EncodeToString(tree.Sum(nil)[:12]) + "/"
	// Keep the manifest ID, service worker scope and home URL stable.
	var buf bytes.Buffer
	compressor := gzip.NewWriter(&buf)
	for name, a := range contents {
		if name == "index.html" {
			index := string(a.raw)
			for _, attr := range []string{"href", "src"} {
				index = strings.ReplaceAll(index, attr+"=\"/", attr+"=\""+prefix)
			}
			index = strings.ReplaceAll(index, prefix+"manifest.webmanifest", "/manifest.webmanifest")
			a.raw = []byte(index)
		}
		sum := sha256.Sum256(a.raw)
		a.etag = hex.EncodeToString(sum[:12])
		if len(a.raw) >= 512 && (strings.HasPrefix(a.contentType, "text/") || strings.HasSuffix(name, ".webmanifest")) {
			buf.Reset()
			compressor.Reset(&buf)
			_, _ = compressor.Write(a.raw)
			_ = compressor.Close()
			if buf.Len() < len(a.raw) {
				a.compressed = bytes.Clone(buf.Bytes())
			}
		}
		contents[name] = a
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeFailure(w, missing)
			return
		}
		name, versioned := strings.CutPrefix(r.URL.Path, prefix)
		if !versioned {
			name = strings.TrimPrefix(r.URL.Path, "/")
		}
		if name == "" && !versioned {
			name = "index.html"
		}
		a, ok := contents[name]
		if !ok || versioned && (name == "index.html" || name == "sw.js") {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		data, tag := a.raw, a.etag
		if len(a.compressed) > 0 {
			h.Set("Vary", "Accept-Encoding")
			if gzipOK(r.Header.Get("Accept-Encoding")) {
				data = a.compressed
				tag += "-gzip"
				h.Set("Content-Encoding", "gzip")
			}
		}
		if name != "index.html" && name != "sw.js" {
			if versioned {
				h.Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				h.Set("Cache-Control", "private, no-cache")
			}
			tag = strconv.Quote(tag)
			h.Set("ETag", tag)
			for _, match := range strings.Split(r.Header.Get("If-None-Match"), ",") {
				if strings.TrimPrefix(strings.TrimSpace(match), "W/") == tag || strings.TrimSpace(match) == "*" {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
		h.Set("Content-Type", a.contentType)
		h.Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	})
}
