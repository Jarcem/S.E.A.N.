package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
)

func TestActivationDefaultsMigration(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	insert := "INSERT INTO activation_config(scope_type,scope_id,enabled,alpha,max_hops,activation_threshold,edge_weight_scale,self_reinforcement_guard,trace_enabled,params,version,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)"
	// A never-edited global row still at the old shipped defaults.
	if _, err := st.exec(ctx, insert, "global", "global", 1, 0.6, 4, 0.6, 0.4, 1, 0, "{}", 1, "system", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	// A custom scope at the old tuple but already manually edited (version 2) must stay untouched.
	if _, err := st.exec(ctx, insert, "project", "p1", 1, 0.6, 4, 0.6, 0.4, 1, 0, "{}", 2, "human", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}

	// Open() already applied the migration against an empty table; reset the
	// version guard so this test can exercise the legacy path deterministically.
	if _, err := st.exec(ctx, "DELETE FROM settings WHERE key = 'activation_defaults_version'"); err != nil {
		t.Fatal(err)
	}
	if err := st.applyActivationDefaultsMigration(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := st.GetActivationConfig(ctx, "global", "global")
	if err != nil {
		t.Fatal(err)
	}
	if c.Threshold != 0.35 {
		t.Fatalf("global threshold = %v, want 0.35", c.Threshold)
	}
	if c.Version != 2 {
		t.Fatalf("global version = %d, want 2", c.Version)
	}
	v, ok, err := st.GetSetting(ctx, "activation_defaults_version")
	if err != nil || !ok || v != "2" {
		t.Fatalf("setting = %q ok=%v err=%v, want 2", v, ok, err)
	}
	custom, err := st.GetActivationConfig(ctx, "project", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if custom.Threshold != 0.6 {
		t.Fatalf("custom threshold = %v, want unchanged 0.6", custom.Threshold)
	}
	if custom.Version != 2 {
		t.Fatalf("custom version = %d, want 2", custom.Version)
	}
	// Re-running must be a no-op.
	if err := st.applyActivationDefaultsMigration(ctx); err != nil {
		t.Fatal(err)
	}
	again, _ := st.GetActivationConfig(ctx, "global", "global")
	if again.Version != 2 || again.Threshold != 0.35 {
		t.Fatalf("re-run changed config: version=%d threshold=%v", again.Version, again.Threshold)
	}
}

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
	if err != nil || v != "4" {
		t.Fatalf("schema version = %q err=%v", v, err)
	}
}
