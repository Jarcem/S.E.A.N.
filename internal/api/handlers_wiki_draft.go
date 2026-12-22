package api

import (
	"net/http"

	"github.com/Jarcem/S.E.A.N/internal/auth"
)

func (s *Server) handleListWikiDrafts(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	items, err := s.Svc.ListWikiDrafts(r.Context(), r.URL.Query().Get("status"), 200)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleApplyWikiDraft(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	d, err := s.Svc.ApplyWikiDraft(r.Context(), r.PathValue("id"), p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, d)
}
