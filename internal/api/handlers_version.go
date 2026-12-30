package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/store"
)

// handleRollbackKnowledge restores a knowledge item to an earlier recorded
// knowledge version (R-04). Body: {"version": N}. The service restores the
// title/summary/status/version and chunk snapshot, synchronises the search
// index and LLM-Wiki page and writes a knowledge_version_rollback audit event.
// A missing knowledge item or target version maps to 404; an invalid target
// (non-positive, equal to or newer than the current version) maps to 400.
func (s *Server) handleRollbackKnowledge(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		Version int `json:"version"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	k, err := s.Svc.RollbackKnowledgeVersion(r.Context(), r.PathValue("id"), in.Version, p.Subject())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			msg := err.Error()
			if msg == store.ErrNotFound.Error() || strings.TrimSpace(msg) == "" {
				msg = "knowledge not found"
			}
			writeError(w, notFound(msg))
			return
		}
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"knowledge": k, "rolled_back": true})
}

// handleListKnowledgeVersions returns the recorded knowledge_version chain for
// one knowledge item (oldest first) plus the current live version. The admin
// UI uses it to offer "roll back to this version" actions.
func (s *Server) handleListKnowledgeVersions(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	k, err := s.St.GetKnowledge(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("knowledge not found"))
			return
		}
		writeError(w, err)
		return
	}
	versions, err := s.St.ListKnowledgeVersions(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"knowledge_id":    k.ID,
		"current_version": k.Version,
		"status":          k.Status,
		"items":           versions,
	})
}
