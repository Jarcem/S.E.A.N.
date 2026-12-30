package api

import (
	"errors"
	"net/http"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/service"
)

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	path, err := s.Svc.RunBackup(r.Context(), p.Subject())
	if err != nil {
		if errors.Is(err, service.ErrBackupInProgress) {
			writeError(w, conflict(err.Error()))
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"backup_path": path})
}
