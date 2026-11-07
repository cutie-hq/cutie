// Package ui serves the web admin, embedded at build time. `make web` builds
// web/ into dist/; a Go-only build embeds an empty dist and serves a page
// saying so.
package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var embedded embed.FS

// Built reports whether the web UI was compiled into this binary.
func Built() bool {
	_, err := fs.Stat(embedded, "dist/index.html")
	return err == nil
}

const notBuilt = `<!doctype html><meta charset="utf-8"><title>quick-ticket</title>
<p style="font:14px system-ui;margin:2rem">The web UI is not part of this build. Run <code>make web</code>, then rebuild <code>qt</code>.</p>`

// Handler serves the single-page app. Unknown paths get index.html so
// client-side routes (/board, /list, ...) work on reload; hashed assets are
// cached forever, index.html never.
func Handler() http.Handler {
	dist, _ := fs.Sub(embedded, "dist")
	files := http.FileServer(http.FS(dist))
	built := Built()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !built {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(notBuilt))
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p != "" && p != "index.html" {
			if st, err := fs.Stat(dist, p); err == nil && !st.IsDir() {
				if strings.HasPrefix(p, "_app/immutable/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.Error(w, "index.html missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Frame-Options", "DENY")
		_, _ = w.Write(index)
	})
}
