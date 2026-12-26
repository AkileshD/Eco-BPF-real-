// Package web is EcoBPF's dashboard: static files (HTML, CSS, plain JavaScript, no
// framework) embedded into the binary and served by `ecobpf serve` at /. The page
// reads only the agent's /api/v1 (and, if it runs, the read-only status of On Campus,
// which the browser fetches). Nothing here runs privileged code: the agent only hands out
// these files. static/app.js says how the page is put together.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static
var files embed.FS

// Static is the embedded dashboard, rooted at the static directory.
func Static() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err) // the directory is embedded above, so this cannot fail
	}
	return sub
}

// Handler serves the dashboard: / is index.html, other paths are the static files
// (404 when missing). Files are sent with no-cache so a rebuilt agent's page is
// picked up on reload.
func Handler() http.Handler {
	fsrv := http.FileServerFS(Static())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		fsrv.ServeHTTP(w, r)
	})
}
