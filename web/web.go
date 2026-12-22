// Package web embeds the built SvelteKit app (pnpm build writes dist/app;
// dist/.gitkeep keeps the embed valid before the first build).
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the app's files; unknown paths get index.html (client-side
// routing). Hashed assets are cached for good.
func Handler() http.Handler {
	root, _ := fs.Sub(dist, "dist/app")
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" || p == "." {
			p = "index.html"
		}
		if f, err := fs.Stat(root, p); err != nil || f.IsDir() {
			index, err := fs.ReadFile(root, "index.html")
			if err != nil {
				http.Error(w, "web UI not built (run pnpm build in web/)", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(index)
			return
		}
		if strings.HasPrefix(p, "_app/immutable/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}
