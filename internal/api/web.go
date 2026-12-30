package api

import (
	"io/fs"
	"net/http"

	"github.com/Jarcem/SEAN/internal/web"
)

func (s *Server) registerWeb() {
	s.Mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/admin/", http.StatusFound) })
	s.Mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusMovedPermanently)
	})
	s.Mux.HandleFunc("GET /admin/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/" {
			http.NotFound(w, r)
			return
		}
		s.serveWebAsset(w, r, "admin.html", "text/html; charset=utf-8")
	})
	s.Mux.HandleFunc("GET /admin/admin.css", func(w http.ResponseWriter, r *http.Request) {
		s.serveWebAsset(w, r, "admin.css", "text/css; charset=utf-8")
	})
	s.Mux.HandleFunc("GET /admin/admin.js", func(w http.ResponseWriter, r *http.Request) {
		s.serveWebAsset(w, r, "admin.js", "application/javascript; charset=utf-8")
	})
	s.Mux.HandleFunc("GET /admin/admin-monitor.js", func(w http.ResponseWriter, r *http.Request) {
		s.serveWebAsset(w, r, "admin-monitor.js", "application/javascript; charset=utf-8")
	})
	s.Mux.HandleFunc("GET /admin/admin-config.js", func(w http.ResponseWriter, r *http.Request) {
		s.serveWebAsset(w, r, "admin-config.js", "application/javascript; charset=utf-8")
	})
	s.Mux.HandleFunc("GET /admin/admin-console.css", func(w http.ResponseWriter, r *http.Request) {
		s.serveWebAsset(w, r, "admin-console.css", "text/css; charset=utf-8")
	})
	s.Mux.HandleFunc("GET /admin/admin-config.css", func(w http.ResponseWriter, r *http.Request) {
		s.serveWebAsset(w, r, "admin-config.css", "text/css; charset=utf-8")
	})
}

func (s *Server) serveWebAsset(w http.ResponseWriter, r *http.Request, name, contentType string) {
	b, err := fs.ReadFile(web.Assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("X-Frame-Options", "DENY")
	_, _ = w.Write(b)
}
