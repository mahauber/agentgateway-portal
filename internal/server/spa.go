package server

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// SPA serves the built frontend in files: the files themselves, those under assets/ with a year
// of caching since their names carry a hash, and index.html for the routes of the frontend, /,
// /keys/<name>, /models, /budgets, /calls, /usage, /audit, /costs, /alerts, /personal-data and /my-usage, without
// caching. Anything else is 404.
func SPA(files fs.FS) http.Handler {
	fileServer := http.FileServerFS(files)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

			return
		}

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")

		if info, err := fs.Stat(files, name); name != "" && name != "index.html" && err == nil && !info.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}

			fileServer.ServeHTTP(w, r)

			return
		}

		if !frontendRoute(name) {
			http.NotFound(w, r)

			return
		}

		index, err := fs.ReadFile(files, "index.html")
		if err != nil {
			http.Error(w, "the frontend is not built", http.StatusNotFound)

			return
		}

		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(index)
	})
}

func frontendRoute(name string) bool {
	switch name {
	case "", "index.html", "models", "budgets", "calls", "usage", "audit", "costs", "alerts", "personal-data", "my-usage":
		return true
	}

	key, ok := strings.CutPrefix(name, "keys/")

	return ok && key != "" && !strings.Contains(key, "/")
}
