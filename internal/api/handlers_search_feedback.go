package api

import (
	"errors"
	"net/http"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

// handleSearchFeedback accepts the HTTP form of search_feedback for agents that
// do not use MCP. It shares the feedback permission check (knowledge/* +
// feedback action), validation, storage and search_feedback audit with the MCP
// tool.
func (s *Server) handleSearchFeedback(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.canAgentFeedback(p) {
		writeError(w, forbidden("feedback permission required"))
		return
	}
	var in service.SearchFeedbackInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := s.Svc.SubmitSearchFeedback(r.Context(), in, p.ID, p.Subject())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, notFound("search_id not found"))
		case errors.Is(err, service.ErrSearchFeedbackForbidden):
			writeError(w, forbidden("search_id belongs to another API key"))
		default:
			writeError(w, badRequest(err.Error()))
		}
		return
	}
	writeJSON(w, http.StatusOK, out)
}
