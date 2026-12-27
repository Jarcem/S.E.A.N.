package api

import (
	"net/http"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

// handleWikiHint serves the non-citable Wiki summary hint endpoint. It requires
// the search scope (same authorization as search_knowledge) and returns no body,
// evidence, or wiki page content.
func (s *Server) handleWikiHint(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "search", "") {
		writeError(w, forbidden("search permission required"))
		return
	}
	var in service.WikiHintInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	if strings.TrimSpace(in.SessionID) == "" {
		in.SessionID = agentSessionID("", r)
	}
	out, err := s.Svc.WikiHint(r.Context(), in, s.allowedACLIDs(p), p.ID)
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeSelfReinforcementMarker(w, out.SelfReinforcement)
	writeJSON(w, 200, out)
}
