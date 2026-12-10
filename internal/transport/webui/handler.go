// Package webui serves only the locally built application and its immutable assets.
package webui

import (
	"embed"
	"html"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
)

//go:embed all:assets
var bundled embed.FS

var hashedAsset = regexp.MustCompile(`-[A-Za-z0-9_-]{8,}\.(js|css|woff2|woff)$`)

// Keep delivery independent of an optional /etc/mime.types, including scratch images.
var contentTypes = map[string]string{
	".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".woff": "font/woff", ".woff2": "font/woff2", ".svg": "image/svg+xml",
	".txt": "text/plain; charset=utf-8",
	".png": "image/png", ".ico": "image/x-icon",
	".sh": "text/plain; charset=utf-8",
	".md": "text/markdown; charset=utf-8",
}

// Embedded returns application bytes built before the Go binary is compiled.
func Embedded(origin string) http.Handler {
	assets, err := fs.Sub(bundled, "assets")
	if err != nil {
		panic("webui: embedded assets unavailable")
	}
	return New(assets, origin)
}

// New intentionally has no SPA fallback: unknown API/asset paths never receive HTML.
func New(assets fs.FS, origin string) http.Handler {
	index, indexErr := fs.ReadFile(assets, "index.html")
	if indexErr == nil && origin != "" {
		base := html.EscapeString(origin)
		index = []byte(strings.NewReplacer(
			`property="og:url" content="/"`, `property="og:url" content="`+base+`/"`,
			`property="og:image" content="/`, `property="og:image" content="`+base+`/`,
		).Replace(string(index)))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'report-sample'; font-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'")
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", 405)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		switch r.URL.Path {
		case "/":
			name = "index.html"
		case "/install.sh", "/ai.md", "/skills/gitmora/SKILL.md":
		default:
			if !strings.HasPrefix(r.URL.Path, "/assets/") || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
				http.NotFound(w, r)
				return
			}
		}
		data, err := index, indexErr
		if name != "index.html" {
			data, err = fs.ReadFile(assets, name)
		}
		if err != nil {
			if name == "index.html" {
				http.Error(w, "Build the local web application before compiling this server.", 503)
			} else {
				http.NotFound(w, r)
			}
			return
		}
		kind := contentTypes[path.Ext(name)]
		if name == "index.html" {
			kind = "text/html; charset=utf-8"
		}
		if kind == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", kind)
		if name != "index.html" && hashedAsset.MatchString(name) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if r.Method == "GET" {
			_, _ = w.Write(data)
		}
	})
}
