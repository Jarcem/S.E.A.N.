package api

import (
	"net/http"

	"github.com/Jarcem/S.E.A.N/internal/auth"
)

func (s *Server) handleListConflicts(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var statuses []string
	if status := r.URL.Query().Get("status"); status != "" {
		statuses = []string{status}
	}
	items, err := s.St.ListKnowledgeConflicts(r.Context(), statuses, 200)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleResolveConflict(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		Resolution string `json:"resolution"`
		Note       string `json:"note"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	c, err := s.Svc.ResolveConflict(r.Context(), r.PathValue("id"), in.Resolution, in.Note, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, c)
}
