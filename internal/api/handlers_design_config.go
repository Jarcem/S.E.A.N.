package api

import (
	"net/http"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

func (s *Server) handleGetGovernanceConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	cfg, err := s.Svc.LoadGovernanceConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleSetGovernanceConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.GovernanceConfig
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	cfg, err := s.Svc.SaveGovernanceConfig(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleGetDistillConsistencyConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	cfg, err := s.Svc.LoadDistillConsistencyConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleSetDistillConsistencyConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.DistillConsistencyConfig
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	cfg, err := s.Svc.SaveDistillConsistencyConfig(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleGetTaxonomyReplanConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	cfg, err := s.Svc.LoadTaxonomyReplanConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleSetTaxonomyReplanConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.TaxonomyReplanConfig
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	cfg, err := s.Svc.SaveTaxonomyReplanConfig(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleGetOperationsConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	cfg, err := s.Svc.LoadOperationsConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleSetOperationsConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.OperationsConfig
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	cfg, err := s.Svc.SaveOperationsConfig(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) handleGetWikiPlans(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	plans, err := s.Svc.LoadWikiMaintenancePlans(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": plans})
}

func (s *Server) handleSetWikiPlan(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.WikiMaintenancePlanConfig
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	plans, err := s.Svc.SaveWikiMaintenancePlan(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, map[string]any{"items": plans})
}

func (s *Server) handleDeleteWikiPlan(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	domain := r.PathValue("domain")
	plans, err := s.Svc.DeleteWikiMaintenancePlan(r.Context(), domain, p.Subject())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": plans})
}
