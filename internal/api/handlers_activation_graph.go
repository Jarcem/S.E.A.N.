package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/service"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// --- SNN-V3 feedback→Hebbian configuration ---------------------------------

func (s *Server) handleGetActivationFeedbackConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	cfg, err := s.Svc.LoadActivationFeedbackConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleSetActivationFeedbackConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.ActivationFeedbackConfig
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	cfg, err := s.Svc.SaveActivationFeedbackConfig(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, cfg)
}

// --- SNN-V2 manual links ----------------------------------------------------

func writeManualLinkError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, notFound("knowledge not found"))
	case errors.Is(err, service.ErrManualLinkCrossACL):
		writeError(w, forbidden("cross-ACL links are not allowed"))
	case errors.Is(err, service.ErrManualLinkSelf):
		writeError(w, badRequest("source and target knowledge must differ"))
	case errors.Is(err, service.ErrManualLinkCapExceeded):
		writeError(w, conflict("manual link would exceed the explicit neighbor caps; remove another link first"))
	default:
		writeError(w, badRequest(err.Error()))
	}
}

func (s *Server) handleAddKnowledgeLink(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		TargetID string `json:"target_id"`
		Reason   string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.Svc.AddManualLink(r.Context(), r.PathValue("id"), in.TargetID, in.Reason, p.Subject())
	if err != nil {
		writeManualLinkError(w, err)
		return
	}
	status := 200
	if res.Created {
		status = 201
	}
	writeJSON(w, status, res)
}

func (s *Server) handleRemoveKnowledgeLink(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	sourceID := r.PathValue("id")
	targetID := r.PathValue("target")
	deleted, err := s.Svc.RemoveManualLink(r.Context(), sourceID, targetID, p.Subject())
	if err != nil {
		writeManualLinkError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": deleted, "source_id": sourceID, "target_id": targetID})
}

func (s *Server) handleListKnowledgeLinks(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	links, err := s.Svc.ListKnowledgeLinks(r.Context(), id)
	if err != nil {
		writeManualLinkError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"knowledge_id": strings.TrimSpace(id), "count": len(links), "links": links})
}

// --- SNN-V2 graph health / A/B precheck -------------------------------------

func (s *Server) handleActivationGraphHealth(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	pruned := 0
	// POST runs the legacy explicit-link cap prune first so maintenance can be
	// triggered from graph-health; GET remains a read-only report.
	if r.Method == http.MethodPost {
		n, err := s.Svc.PruneLegacyExplicitLinkCaps(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		pruned = n
	}
	report, err := s.Svc.ActivationGraphHealth(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	report.PrunedExplicitLinks = pruned
	writeJSON(w, 200, report)
}
