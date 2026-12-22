package api

import (
	"net/http"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

func (s *Server) handleGetExperiment(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	e, err := s.Svc.LoadSearchExperiment(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, e)
}

func (s *Server) handleSetExperiment(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.SearchExperiment
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	e, err := s.Svc.SaveSearchExperiment(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, e)
}
