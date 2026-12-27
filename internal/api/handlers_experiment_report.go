package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
)

// handleExperimentReport serves GET /api/admin/experiments/report. It reports
// descriptive per-arm statistics from search_event/search_feedback for one
// experiment (defaulting to the currently configured experiment id when the
// experiment_id query parameter is omitted) plus validation flags for
// assignment_source/randomization, configured scope mismatches and the
// >=14-day duration. It is descriptive only and never declares G4 passed; the
// >=2-week online experiment remains external.
func (s *Server) handleExperimentReport(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	q := r.URL.Query()
	experimentID := strings.TrimSpace(q.Get("experiment_id"))
	if experimentID == "" {
		if exp, err := s.Svc.LoadSearchExperiment(r.Context()); err == nil {
			experimentID = strings.TrimSpace(exp.ID)
		}
	}
	if experimentID == "" {
		writeError(w, badRequest("experiment_id is required"))
		return
	}
	days := 30
	if raw := strings.TrimSpace(q.Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, badRequest("days must be an integer"))
			return
		}
		days = n
	}
	report, err := s.Svc.ExperimentReport(r.Context(), experimentID, days)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
