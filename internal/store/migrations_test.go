package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
)

func TestMigrateAddsObservationColumnToLegacySQLite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := `CREATE TABLE knowledge (
  id TEXT PRIMARY KEY, node_id TEXT NOT NULL UNIQUE, title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '', project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '', post_id TEXT NOT NULL DEFAULT '',
  acl_policy_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'provisional',
  confidence REAL NOT NULL DEFAULT 0.5, source_type TEXT NOT NULL DEFAULT 'rag',
  source_document_id TEXT NOT NULL DEFAULT '', valid_from TEXT, valid_to TEXT,
  version INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  owner TEXT NOT NULL DEFAULT '', source_session_id TEXT NOT NULL DEFAULT ''
);`
	if _, err := raw.Exec(legacyDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO knowledge(id,node_id,title,summary,project_id,knowledge_domain,post_id,acl_policy_id,status,confidence,source_type,source_document_id,version,created_at,updated_at,owner,source_session_id) VALUES('k_legacy','k_legacy','legacy','s','p','d','','acl','active',0.8,'rag','',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','','')`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer st.Close()
	ok, err := st.hasColumn(ctx, "knowledge", "observation_until")
	if err != nil || !ok {
		t.Fatalf("observation_until not added: ok=%v err=%v", ok, err)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatalf("list after migration: %v", err)
	}
	if len(all) != 1 || all[0].ID != "k_legacy" || all[0].ObservationUntil != nil {
		t.Fatalf("legacy row not preserved: %+v", all)
	}
	v, err := st.SchemaVersion(ctx)
	if err != nil || v != "3" {
		t.Fatalf("schema version = %q err=%v", v, err)
	}
}
