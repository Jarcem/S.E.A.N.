package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const StorageConfigFileName = "storage_config.json"

// StorageConfig is the persisted storage layout edited in the Web console.
// It lives in <SEAN_DATA_DIR>/storage_config.json because it must be read
// before the business database can be opened. It overrides the environment
// defaults on the next start.
type StorageConfig struct {
	DBBackend     string `json:"db_backend"`
	SQLitePath    string `json:"sqlite_path"`
	PostgresDSN   string `json:"postgres_dsn,omitempty"`
	SearchBackend string `json:"search_backend"`
	LanceDBPath   string `json:"lancedb_path"`
}

// StorageConfig returns the active process storage layout.
func (c Config) StorageConfig() StorageConfig {
	lancedbPath := c.LanceDBPath
	if lancedbPath == "" && c.DataDir != "" {
		lancedbPath = filepath.Join(c.DataDir, "lancedb")
	}
	return StorageConfig{
		DBBackend:     c.DBBackend,
		SQLitePath:    c.SQLitePath,
		PostgresDSN:   c.PostgresDSN,
		SearchBackend: c.SearchBackend,
		LanceDBPath:   lancedbPath,
	}
}

// ApplyStorageConfig writes a storage layout onto a Config.
func (c *Config) ApplyStorageConfig(s StorageConfig) {
	c.DBBackend = s.DBBackend
	c.SQLitePath = s.SQLitePath
	c.PostgresDSN = s.PostgresDSN
	c.SearchBackend = s.SearchBackend
	c.LanceDBPath = s.LanceDBPath
}

// StorageConfigPath returns the location of the persisted storage layout.
func StorageConfigPath(dataDir string) string {
	return filepath.Join(dataDir, StorageConfigFileName)
}

func normalizeStorageConfig(s StorageConfig, dataDir string) StorageConfig {
	s.DBBackend = strings.ToLower(strings.TrimSpace(s.DBBackend))
	s.SearchBackend = strings.ToLower(strings.TrimSpace(s.SearchBackend))
	s.SQLitePath = strings.TrimSpace(s.SQLitePath)
	s.LanceDBPath = strings.TrimSpace(s.LanceDBPath)
	s.PostgresDSN = strings.TrimSpace(s.PostgresDSN)
	if s.SQLitePath == "" {
		s.SQLitePath = filepath.Join(dataDir, "sean.db")
	}
	if s.LanceDBPath == "" {
		s.LanceDBPath = filepath.Join(dataDir, "lancedb")
	}
	if !filepath.IsAbs(s.SQLitePath) {
		s.SQLitePath = filepath.Join(dataDir, s.SQLitePath)
	}
	if !filepath.IsAbs(s.LanceDBPath) {
		s.LanceDBPath = filepath.Join(dataDir, s.LanceDBPath)
	}
	if abs, err := filepath.Abs(s.SQLitePath); err == nil {
		s.SQLitePath = abs
	}
	if abs, err := filepath.Abs(s.LanceDBPath); err == nil {
		s.LanceDBPath = abs
	}
	return s
}

func validatePostgresDSN(dsn string) error {
	if dsn == "" {
		return fmt.Errorf("postgres_dsn is required when db_backend is postgres")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return fmt.Errorf("postgres_dsn must be a postgres:// or postgresql:// URL with a host")
	}
	return nil
}

// Validate checks a normalized storage layout.
func (s StorageConfig) Validate() error {
	switch s.DBBackend {
	case "sqlite":
		if !filepath.IsAbs(s.SQLitePath) || s.SQLitePath == "" {
			return fmt.Errorf("sqlite_path must be an absolute path")
		}
	case "postgres":
		if err := validatePostgresDSN(s.PostgresDSN); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported db_backend %q (want sqlite or postgres)", s.DBBackend)
	}
	switch s.SearchBackend {
	case "lancedb", "embedded":
	default:
		return fmt.Errorf("unsupported search_backend %q (want lancedb or embedded)", s.SearchBackend)
	}
	if s.LanceDBPath == "" || !filepath.IsAbs(s.LanceDBPath) {
		return fmt.Errorf("lancedb_path must be an absolute path")
	}
	return nil
}

// LoadStoredStorageConfig reads the saved layout if present.
func LoadStoredStorageConfig(dataDir string) (StorageConfig, bool, error) {
	b, err := os.ReadFile(StorageConfigPath(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return StorageConfig{}, false, nil
		}
		return StorageConfig{}, false, err
	}
	var s StorageConfig
	if err := json.Unmarshal(b, &s); err != nil {
		return StorageConfig{}, false, fmt.Errorf("parse %s: %w", StorageConfigFileName, err)
	}
	s = normalizeStorageConfig(s, dataDir)
	if err := s.Validate(); err != nil {
		return StorageConfig{}, false, fmt.Errorf("%s: %w", StorageConfigFileName, err)
	}
	return s, true, nil
}

// SaveStoredStorageConfig normalizes, validates and atomically writes the layout.
func SaveStoredStorageConfig(dataDir string, s StorageConfig) error {
	s = normalizeStorageConfig(s, dataDir)
	if err := s.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	tmp := StorageConfigPath(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, StorageConfigPath(dataDir))
}

// ApplyStoredStorageConfig overlays storage_config.json onto cfg. A malformed
// file fails startup instead of silently falling back to another database.
func ApplyStoredStorageConfig(cfg Config) (Config, error) {
	s, ok, err := LoadStoredStorageConfig(cfg.DataDir)
	if err != nil {
		return cfg, err
	}
	if !ok {
		return cfg, nil
	}
	cfg.ApplyStorageConfig(s)
	return cfg, nil
}
