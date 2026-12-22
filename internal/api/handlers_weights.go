package api

import (
	"net/http"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

func (s *Server) handleExportActivationWeights(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	out, err := s.Svc.ExportActivationWeights(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleImportActivationWeights(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.ActivationWeightsExport
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := s.Svc.ImportActivationWeights(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, out)
}
