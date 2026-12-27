package api

import (
	"net/http"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// agentTurnInput is the request body for POST /api/agent/turn. Platform hooks
// report one turn here so wiki_hint_turn_coverage has a denominator; no
// prompt or message content is accepted or stored.
type agentTurnInput struct {
	SessionID       string `json:"session_id"`
	TurnID          string `json:"turn_id"`
	Platform        string `json:"platform"`
	ProjectID       string `json:"project_id"`
	KnowledgeDomain string `json:"knowledge_domain"`
}

// handleAgentTurn records a platform turn as the Wiki-Hint coverage
// denominator. It requires the same search permission as wiki-hint, upserts
// idempotently on (session_id, turn_id) and writes nothing else (no search or
// hint event, no audit row).
func (s *Server) handleAgentTurn(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "search", "") {
		writeError(w, forbidden("search permission required"))
		return
	}
	var in agentTurnInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	in.SessionID = strings.TrimSpace(in.SessionID)
	in.TurnID = strings.TrimSpace(in.TurnID)
	if in.SessionID == "" {
		writeError(w, badRequest("session_id is required"))
		return
	}
	if in.TurnID == "" {
		writeError(w, badRequest("turn_id is required"))
		return
	}
	turn := domain.AgentTurn{
		SessionID:       in.SessionID,
		TurnID:          in.TurnID,
		Platform:        strings.TrimSpace(in.Platform),
		ProjectID:       strings.TrimSpace(in.ProjectID),
		KnowledgeDomain: strings.TrimSpace(in.KnowledgeDomain),
	}
	if err := s.St.UpsertAgentTurn(r.Context(), turn); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
