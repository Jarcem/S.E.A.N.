package api

import (
	"net/http"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/service"
)

// handleGetArchiveConfig returns the archive configuration with the OSS access
// key secret redacted (only has_secret is exposed) and the reserved OSS status.
func (s *Server) handleGetArchiveConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	cfg, err := s.Svc.LoadArchiveConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg.View())
}

// handleSetArchiveConfig validates and persists archive_config. An empty
// oss_access_key_secret preserves the stored secret; the response never echoes
// the secret. Changes are audited as config_change without secret material.
func (s *Server) handleSetArchiveConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in service.ArchiveConfig
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	cfg, err := s.Svc.SaveArchiveConfig(r.Context(), in, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, cfg.View())
}
