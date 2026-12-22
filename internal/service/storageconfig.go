package service

import (
	"context"
	"fmt"

	"github.com/Jarcem/S.E.A.N/internal/config"
)

// SavedStorageConfig returns the persisted storage layout for the next start.
// Before the first save it falls back to the active process configuration.
func (s *Service) SavedStorageConfig() (config.StorageConfig, error) {
	saved, ok, err := config.LoadStoredStorageConfig(s.Cfg.DataDir)
	if err != nil {
		return config.StorageConfig{}, err
	}
	if !ok {
		return s.Cfg.StorageConfig(), nil
	}
	return saved, nil
}

// ActiveStorageConfig returns the storage layout the running process loaded.
func (s *Service) ActiveStorageConfig() config.StorageConfig { return s.Cfg.StorageConfig() }

// SetStorageConfig persists a new storage layout. Every storage change takes
// effect on the next start: DB backend changes point at another database
// (existing data is not migrated), and search backend/path changes require a
// rebuild of the retrieval index.
func (s *Service) SetStorageConfig(ctx context.Context, sc config.StorageConfig, actor string) error {
	if err := config.SaveStoredStorageConfig(s.Cfg.DataDir, sc); err != nil {
		return err
	}
	return s.audit(ctx, actor, "config_change", "storage_config", "", "", "allow",
		fmt.Sprintf("db_backend=%s sqlite_path=%s search_backend=%s lancedb_path=%s postgres_dsn_set=%t",
			sc.DBBackend, sc.SQLitePath, sc.SearchBackend, sc.LanceDBPath, sc.PostgresDSN != ""))
}
