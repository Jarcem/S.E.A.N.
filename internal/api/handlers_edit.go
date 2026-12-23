package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/service"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// handleEditKnowledge applies a manual edit to one knowledge item (title, summary,
// project, domain, validity) from the admin Web UI.
func (s *Server) handleEditKnowledge(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		Title           string `json:"title"`
		Summary         string `json:"summary"`
		ProjectID       string `json:"project_id"`
		KnowledgeDomain string `json:"knowledge_domain"`
		ValidTo         string `json:"valid_to"`
		ClearValidTo    bool   `json:"clear_valid_to"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	k, err := s.Svc.EditKnowledge(r.Context(), r.PathValue("id"), service.EditKnowledgeInput{Title: in.Title, Summary: in.Summary, ProjectID: in.ProjectID, KnowledgeDomain: in.KnowledgeDomain, ValidTo: in.ValidTo, ClearValidTo: in.ClearValidTo}, p.Subject())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("knowledge not found"))
			return
		}
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, map[string]any{"knowledge": k})
}

// handleEditWiki applies a manual edit to an LLM-Wiki node (title + summary),
// writing a new git commit and keeping the linked knowledge item in sync.
func (s *Server) handleEditWiki(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	k, commit, err := s.Svc.EditWikiContent(r.Context(), r.PathValue("id"), in.Title, in.Summary, p.Subject())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("wiki node not found"))
			return
		}
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, map[string]any{"node_id": r.PathValue("id"), "commit_hash": commit, "knowledge": k, "version": strconv.Itoa(k.Version)})
}
