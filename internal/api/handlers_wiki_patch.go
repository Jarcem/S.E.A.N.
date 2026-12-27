package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/service"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// adminHandlerAny enforces the admin role plus at least one of the listed admin
// scopes. It is used by endpoints the Wiki-M design allows for either the
// knowledge publish or the system maintain scope.
func (s *Server) adminHandlerAny(scopes []adminScope, next func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
	return s.authHandler(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		if p.Role != "admin" {
			writeError(w, forbidden("admin role required"))
			return
		}
		for _, scope := range scopes {
			if s.allowsAdminScope(p, scope) {
				next(w, r, p)
				return
			}
		}
		writeError(w, forbidden("api key scope does not permit this admin operation"))
	})
}

// wikiDraftEnvelope exposes the draft fields both at the top level (matching
// the existing apply response) and under "draft"/"patch" for clients that want
// the nested form.
func wikiDraftEnvelope(d domain.WikiDraft) map[string]any {
	m := map[string]any{}
	if b, err := json.Marshal(d); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	m["draft"] = d
	m["patch"] = d
	m["patch_id"] = d.ID
	return m
}

// handleWikiImpact serves GET /api/admin/wiki/impact?knowledge_id=... (or
// knowledge_ids=a,b). It is a read-only impact analysis scoped to the admin
// knowledge read permission.
func (s *Server) handleWikiImpact(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	q := r.URL.Query()
	ids := []string{}
	if raw := strings.TrimSpace(q.Get("knowledge_ids")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if id := strings.TrimSpace(part); id != "" {
				ids = append(ids, id)
			}
		}
	}
	for _, raw := range q["knowledge_id"] {
		if id := strings.TrimSpace(raw); id != "" {
			ids = append([]string{id}, ids...)
		}
	}
	s.handleWikiImpactIDs(w, r, ids)
}

// handleWikiImpactPost serves POST /api/admin/wiki/impact with a JSON body.
// It exists for clients that prefer POST for multi-id impact queries.
func (s *Server) handleWikiImpactPost(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		KnowledgeID  string   `json:"knowledge_id"`
		KnowledgeIDs []string `json:"knowledge_ids"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	ids := make([]string, 0, len(in.KnowledgeIDs)+1)
	if strings.TrimSpace(in.KnowledgeID) != "" {
		ids = append(ids, in.KnowledgeID)
	}
	ids = append(ids, in.KnowledgeIDs...)
	s.handleWikiImpactIDs(w, r, ids)
}

func (s *Server) handleWikiImpactIDs(w http.ResponseWriter, r *http.Request, ids []string) {
	clean := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, id)
	}
	if len(clean) == 0 {
		writeError(w, badRequest("knowledge_id is required"))
		return
	}
	if len(clean) == 1 {
		res, err := s.Svc.AnalyzeWikiImpact(r.Context(), clean[0])
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, notFound("knowledge not found"))
				return
			}
			writeError(w, err)
			return
		}
		writeJSON(w, 200, res)
		return
	}
	results, err := s.Svc.AnalyzeWikiImpacts(r.Context(), clean)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("knowledge not found"))
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": results, "total": len(results)})
}

func (s *Server) handleGenerateWikiPatch(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in struct {
		KnowledgeID string `json:"knowledge_id"`
		PatchType   string `json:"patch_type"`
		RunID       string `json:"run_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if strings.TrimSpace(in.KnowledgeID) == "" {
		writeError(w, badRequest("knowledge_id is required"))
		return
	}
	d, err := s.Svc.GenerateWikiPatch(r.Context(), in.KnowledgeID, in.PatchType, p.Subject(), in.RunID)
	if err != nil {
		writeWikiPatchError(w, err)
		return
	}
	writeJSON(w, 200, wikiDraftEnvelope(d))
}

func (s *Server) handleGetWikiDraft(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	d, err := s.Svc.GetWikiDraft(r.Context(), r.PathValue("id"))
	if err != nil {
		writeWikiPatchError(w, err)
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) handleApproveWikiDraft(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	d, err := s.Svc.ApproveWikiDraft(r.Context(), r.PathValue("id"), p.Subject())
	if err != nil {
		writeWikiPatchError(w, err)
		return
	}
	writeJSON(w, 200, wikiDraftEnvelope(d))
}

func (s *Server) handleRejectWikiDraft(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	d, err := s.Svc.RejectWikiDraft(r.Context(), r.PathValue("id"), p.Subject())
	if err != nil {
		writeWikiPatchError(w, err)
		return
	}
	writeJSON(w, 200, wikiDraftEnvelope(d))
}

func (s *Server) handleRollbackWikiPatch(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	d, err := s.Svc.RollbackWikiPatch(r.Context(), r.PathValue("id"), p.Subject())
	if err != nil {
		writeWikiPatchError(w, err)
		return
	}
	writeJSON(w, 200, wikiDraftEnvelope(d))
}

// writeWikiPatchError maps Wiki-M domain errors to HTTP responses: missing
// records are 404 and invalid input/state conflicts are 400; everything else
// stays a 500 like the rest of the admin API.
func writeWikiPatchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, notFound(err.Error()))
	case errors.Is(err, service.ErrWikiPatchInvalidType),
		errors.Is(err, service.ErrDraftState),
		errors.Is(err, service.ErrWikiPatchNoChange),
		errors.Is(err, service.ErrWikiDraftStale),
		errors.Is(err, service.ErrWikiPatchEvidence),
		errors.Is(err, service.ErrWikiPatchSensitive):
		writeError(w, badRequest(err.Error()))
	default:
		writeError(w, err)
	}
}
