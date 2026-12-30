package api

import (
	"errors"
	"net/http"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/store"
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
		Resolution   string `json:"resolution"`
		Note         string `json:"note"`
		MergeContent string `json:"merge_content"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	c, err := s.Svc.ResolveConflictWithContent(r.Context(), r.PathValue("id"), in.Resolution, in.Note, in.MergeContent, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) handleRecheckKnowledgeConflicts(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	res, err := s.Svc.RecheckKnowledgeConflicts(r.Context(), r.PathValue("id"), p.Subject())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("knowledge not found"))
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
