package api

import (
	"net/http"

	"github.com/Jarcem/SEAN/internal/auth"
)

// handleDeleteSession erases knowledge and artifacts attributable to one agent
// session (R-05). The operation is idempotent and returns per-table counts.
func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	sessionID := r.PathValue("session_id")
	res, err := s.Svc.DeleteSession(r.Context(), sessionID, p.Subject())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
