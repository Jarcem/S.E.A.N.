package api

import (
	"net/http"

	"github.com/Jarcem/SEAN/internal/auth"
)

// handleSystemStatus serves the lightweight embedding index state used by the
// WebUI global status banner (design §5.2.5/§5.5.3).
//
// It is registered with adminIdentityScope: any authenticated administrator
// (regardless of the API key's scope whitelist) may read it, matching
// GET /api/admin/me, while non-admin callers are rejected by adminHandler. The
// response contains only the EmbeddingState fields — never secrets or
// configuration values:
//
//	{"index": {"embedding_status": "...", "rebuild_required": false, ...}}
func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	state, err := s.Svc.EmbeddingState(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"index": state})
}
