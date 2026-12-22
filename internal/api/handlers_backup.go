package api

import (
	"net/http"

	"github.com/Jarcem/S.E.A.N/internal/auth"
)

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	path, err := s.Svc.BackupSQLite(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"backup_path": path})
}
