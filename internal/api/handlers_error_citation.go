package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

// errorCitationReviewExport is one JSONL line of the offline review export. Its
// shape matches internal/snneval.ReviewRecord so the output can be passed
// directly to `sean-eval review-report`.
type errorCitationReviewExport struct {
	SearchID       string `json:"search_id"`
	KnowledgeID    string `json:"knowledge_id"`
	Arm            string `json:"arm"`
	ActivationOnly bool   `json:"activation_only"`
	Reviewer       string `json:"reviewer"`
	Verdict        string `json:"verdict"`
	Note           string `json:"note,omitempty"`
	ReviewedAt     string `json:"reviewed_at,omitempty"`
}

// handleSubmitErrorCitationReview creates or updates one human error-citation
// review for an adopted search_feedback item. The caller supplies only
// search_id, knowledge_id, reviewer, verdict, note and optional reviewed_at;
// arm and activation_only are derived server-side and any client-supplied
// values are ignored.
func (s *Server) handleSubmitErrorCitationReview(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.ErrorCitationReviewInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := s.Svc.SubmitErrorCitationReview(r.Context(), in, p.Subject())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, notFound("search_id not found"))
		case errors.Is(err, service.ErrErrorCitationInvalid):
			writeError(w, badRequest(err.Error()))
		default:
			writeError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListErrorCitationReviews lists reviews (JSON, newest first) or exports
// them as JSONL for offline `sean-eval review-report` aggregation.
//
// Query parameters:
//   - search_id: exact search_id filter;
//   - since: inclusive lower bound on reviewed_at (RFC3339);
//   - limit: 1..5000 (newest records first); default 100 for json, 5000 for
//     jsonl so an export is complete unless the caller narrows it;
//   - format: "json" (default) or "jsonl".
func (s *Server) handleListErrorCitationReviews(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	q := r.URL.Query()
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "jsonl" {
		writeError(w, badRequest("format must be json or jsonl"))
		return
	}
	rawLimit := strings.TrimSpace(q.Get("limit"))
	limit, _ := strconv.Atoi(rawLimit)
	if limit <= 0 {
		if format == "jsonl" {
			limit = service.MaxErrorCitationReviewLimit
		} else {
			limit = service.DefaultErrorCitationReviewLimit
		}
	}
	if limit > service.MaxErrorCitationReviewLimit {
		limit = service.MaxErrorCitationReviewLimit
	}
	items, err := s.Svc.ListErrorCitationReviews(r.Context(), service.ErrorCitationReviewQuery{
		SearchID: q.Get("search_id"),
		Since:    q.Get("since"),
		Limit:    limit,
	})
	if err != nil {
		if errors.Is(err, service.ErrErrorCitationInvalid) {
			writeError(w, badRequest(err.Error()))
			return
		}
		writeError(w, err)
		return
	}
	if format == "jsonl" {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="error-citation-reviews.jsonl"`)
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		for _, it := range items {
			if err := enc.Encode(errorCitationReviewExport{
				SearchID:       it.SearchID,
				KnowledgeID:    it.KnowledgeID,
				Arm:            it.Arm,
				ActivationOnly: it.ActivationOnly,
				Reviewer:       it.Reviewer,
				Verdict:        it.Verdict,
				Note:           it.Note,
				ReviewedAt:     it.ReviewedAt,
			}); err != nil {
				return
			}
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit})
}
