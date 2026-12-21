package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
)

func (s *Server) handleListTraces(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	items, err := s.St.ListActivationTraces(r.Context(), limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "limit": limit})
}
func (s *Server) handleListTickets(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	items, err := s.Svc.ListReviewTickets(r.Context(), status, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "limit": limit})
}

func (s *Server) handleDecideTicket(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	var decisionVal string
	switch {
	case strings.HasSuffix(r.URL.Path, "/approve"):
		decisionVal = "approve"
	case strings.HasSuffix(r.URL.Path, "/reject"):
		decisionVal = "reject"
	default:
		writeError(w, badRequest("decision must be approve or reject"))
		return
	}
	var in map[string]string
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	ticket, err := s.St.GetDecisionTicket(r.Context(), id)
	if err != nil {
		writeError(w, notFound("review ticket not found"))
		return
	}
	if err := s.Svc.DecideKnowledge(r.Context(), ticket.KnowledgeID, id, decisionVal, p.Subject(), in["note"]); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"decided": true, "ticket_id": id, "knowledge_id": ticket.KnowledgeID, "decision": decisionVal})
}
