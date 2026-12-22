package config

import (
	"path/filepath"
	"testing"
)

func TestStorageConfigRoundtrip(t *testing.T) {
	dir := t.TempDir()
	want := StorageConfig{
		DBBackend:     "postgres",
		SQLitePath:    filepath.Join(dir, "sean.db"),
		PostgresDSN:   "postgres://user:pass@127.0.0.1:5432/sean?sslmode=disable",
		SearchBackend: "lancedb",
		LanceDBPath:   filepath.Join(dir, "lancedb"),
	}
	if err := SaveStoredStorageConfig(dir, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := LoadStoredStorageConfig(dir)
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if got != want {
		t.Fatalf("roundtrip mismatch:\n got=%+v\nwant=%+v", got, want)
	}
	// Relative paths are normalized against the data directory.
	rel := StorageConfig{DBBackend: "sqlite", SQLitePath: "nested/sean.db", SearchBackend: "embedded", LanceDBPath: "idx/lancedb"}
	if err := SaveStoredStorageConfig(dir, rel); err != nil {
		t.Fatal(err)
	}
	got, _, err = LoadStoredStorageConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.SQLitePath != filepath.Join(dir, "nested", "sean.db") || got.LanceDBPath != filepath.Join(dir, "idx", "lancedb") {
		t.Fatalf("relative paths not normalized: %+v", got)
	}
}

func TestStorageConfigValidation(t *testing.T) {
	dir := t.TempDir()
	base := StorageConfig{DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), SearchBackend: "lancedb", LanceDBPath: filepath.Join(dir, "lancedb")}
	cases := []StorageConfig{
		func() StorageConfig { c := base; c.DBBackend = "mysql"; return c }(),
		func() StorageConfig { c := base; c.SearchBackend = "faiss"; return c }(),
		func() StorageConfig { c := base; c.DBBackend = "postgres"; return c }(),
		func() StorageConfig { c := base; c.DBBackend = "postgres"; c.PostgresDSN = "not-a-dsn"; return c }(),
	}
	for i, c := range cases {
		if err := c.Validate(); err == nil {
			t.Fatalf("case %d: expected validation error for %+v", i, c)
		}
	}
	valid := base
	valid.DBBackend = "postgres"
	valid.PostgresDSN = "postgresql://u:p@db.local:5432/sean"
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid postgres config rejected: %v", err)
	}
}

func TestApplyStoredStorageConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), SearchBackend: "embedded", LanceDBPath: filepath.Join(dir, "lancedb")}
	got, err := ApplyStoredStorageConfig(cfg)
	if err != nil || got.DBBackend != "sqlite" {
		t.Fatalf("missing file should keep env config: %+v %v", got, err)
	}
	saved := StorageConfig{DBBackend: "postgres", SQLitePath: cfg.SQLitePath, PostgresDSN: "postgres://u:p@db.local:5432/sean", SearchBackend: "lancedb", LanceDBPath: cfg.LanceDBPath}
	if err := SaveStoredStorageConfig(dir, saved); err != nil {
		t.Fatal(err)
	}
	got, err = ApplyStoredStorageConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.DBBackend != "postgres" || got.SearchBackend != "lancedb" || got.PostgresDSN != saved.PostgresDSN {
		t.Fatalf("stored layout not applied: %+v", got)
	}
}
