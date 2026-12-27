package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
)

// TestMigrateUpgradesOldSearchEventSchema simulates a database whose search_event
// table predates the experiment_* columns and verifies Migrate still succeeds
// (index creation must happen after column backfill).
func TestMigrateUpgradesOldSearchEventSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE search_event (id TEXT PRIMARY KEY, session_id TEXT NOT NULL DEFAULT '', api_key_id TEXT NOT NULL DEFAULT '', project_id TEXT NOT NULL DEFAULT '', knowledge_domain TEXT NOT NULL DEFAULT '', activation_enabled INTEGER NOT NULL DEFAULT 0, result_count INTEGER NOT NULL DEFAULT 0, activation_only_count INTEGER NOT NULL DEFAULT 0, results TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL)`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path, ConfigSeed: 1, EmbeddingDim: 32}
	st, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatalf("upgrade migration failed: %v", err)
	}
	defer st.Close()
	for _, col := range []string{"experiment_id", "hint_id", "contract_version", "entry_source"} {
		ok, err := st.hasColumn(context.Background(), "search_event", col)
		if err != nil || !ok {
			t.Fatalf("%s column missing after migration: ok=%v err=%v", col, ok, err)
		}
	}
}
