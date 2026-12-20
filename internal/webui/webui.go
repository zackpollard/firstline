// Package webui serves the built console from inside the binary.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var files embed.FS

const notBuilt = `<!doctype html><meta charset="utf-8"><title>Firstline</title>
<p>This build has no console in it. Run <code>mise run build</code>, or use the published image.</p>`

// Handler serves the console under prefix. Paths that aren't files get the app's
// entry page, which routes in the browser.
func Handler(prefix string) http.Handler {
	dist, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	index, indexErr := fs.ReadFile(dist, "index.html")
	server := http.FileServerFS(dist)
	return http.StripPrefix(prefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if info, err := fs.Stat(dist, name); err == nil && !info.IsDir() && name != "index.html" {
			switch {
			case strings.HasPrefix(name, "_app/immutable/"):
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			default:
				w.Header().Set("Cache-Control", "no-cache")
			}
			server.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(name, "_app/") {
			http.NotFound(w, r) // an old tab asking for a chunk that's gone must not get HTML
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if indexErr != nil {
			_, _ = w.Write([]byte(notBuilt))
			return
		}
		_, _ = w.Write(index)
	}))
}
