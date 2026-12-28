package api

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/config"
)

func storageDSNHint(dsn string) string {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return ""
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "••••"
	}
	if u.User != nil {
		return u.Scheme + "://••••@" + u.Host + u.Path
	}
	return u.Scheme + "://" + u.Host + u.Path
}

func (s *Server) storageConfigView() (map[string]any, error) {
	saved, err := s.Svc.SavedStorageConfig()
	if err != nil {
		return nil, err
	}
	active := s.Svc.ActiveStorageConfig()
	view := func(sc config.StorageConfig) map[string]any {
		return map[string]any{
			"db_backend":        sc.DBBackend,
			"sqlite_path":       sc.SQLitePath,
			"postgres_dsn_set":  sc.PostgresDSN != "",
			"postgres_dsn_hint": storageDSNHint(sc.PostgresDSN),
			"search_backend":    sc.SearchBackend,
			"lancedb_path":      sc.LanceDBPath,
		}
	}
	out := view(saved)
	out["data_dir"] = s.Svc.Cfg.DataDir
	out["worker_mode"] = s.Svc.Cfg.WorkerMode
	out["restart_required"] = saved != active
	out["active"] = view(active)
	return out, nil
}

func (s *Server) handleGetStorageConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	view, err := s.storageConfigView()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type storageConfigUpdate struct {
	DBBackend        *string `json:"db_backend"`
	SQLitePath       *string `json:"sqlite_path"`
	PostgresDSN      *string `json:"postgres_dsn"`
	ClearPostgresDSN bool    `json:"clear_postgres_dsn"`
	SearchBackend    *string `json:"search_backend"`
	LanceDBPath      *string `json:"lancedb_path"`
}

func (s *Server) handleSetStorageConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in storageConfigUpdate
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.Svc.SavedStorageConfig()
	if err != nil {
		writeError(w, err)
		return
	}
	sc := saved
	if in.DBBackend != nil {
		sc.DBBackend = *in.DBBackend
	}
	if in.SQLitePath != nil {
		sc.SQLitePath = *in.SQLitePath
	}
	if in.PostgresDSN != nil && strings.TrimSpace(*in.PostgresDSN) != "" {
		sc.PostgresDSN = strings.TrimSpace(*in.PostgresDSN)
	}
	if in.ClearPostgresDSN {
		sc.PostgresDSN = ""
	}
	if in.SearchBackend != nil {
		sc.SearchBackend = *in.SearchBackend
	}
	if in.LanceDBPath != nil {
		sc.LanceDBPath = *in.LanceDBPath
	}
	if err := s.Svc.SetStorageConfig(r.Context(), sc, p.Subject()); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	view, err := s.storageConfigView()
	if err != nil {
		writeError(w, err)
		return
	}
	autoRestart := view["restart_required"] == true && s.RestartFunc != nil
	if autoRestart {
		view["auto_restart"] = true
	}
	writeJSON(w, http.StatusOK, view)
	if autoRestart {
		s.RestartFunc("storage_config")
	}
}
