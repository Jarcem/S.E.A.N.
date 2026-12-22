package api

import (
	"net/http"

	"github.com/Jarcem/S.E.A.N/internal/auth"
)

func (s *Server) handleGetClassification(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	k, err := s.St.GetKnowledge(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	latest, _ := s.St.LatestKnowledgeClassification(r.Context(), id)
	writeJSON(w, 200, map[string]any{"knowledge_id": id, "project_id": k.ProjectID, "knowledge_domain": k.KnowledgeDomain, "latest": latest})
}

func (s *Server) handleReclassifyKnowledge(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	force := r.URL.Query().Get("force") == "true"
	c, err := s.Svc.ReclassifyKnowledge(r.Context(), r.PathValue("id"), force, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) handleCorrectClassification(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		ProjectID       string `json:"project_id"`
		KnowledgeDomain string `json:"knowledge_domain"`
		Note            string `json:"note"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	c, err := s.Svc.CorrectClassification(r.Context(), r.PathValue("id"), in.ProjectID, in.KnowledgeDomain, in.Note, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, c)
}
