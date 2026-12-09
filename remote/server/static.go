package server

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// spaHandler serves the built web UI from dir. Existing files and directories
// are served as they are (so downloads/ keeps its listing); any other path
// without a file extension is a client-side route and gets index.html, which
// the browser must not cache so a deploy is picked up on the next load. Paths
// under /api/ and /downloads/ never fall back: a missing endpoint or binary
// stays a 404 instead of turning into a page.
func spaHandler(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	index := filepath.Join(dir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean("/" + r.URL.Path)
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(clean))); err == nil {
			if clean == "/" || clean == "/index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			}
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(clean, "/api/") || strings.HasPrefix(clean, "/downloads/") ||
			path.Ext(clean) != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, index)
	})
}
