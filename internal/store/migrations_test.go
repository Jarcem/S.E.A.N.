package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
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
	for _, col := range []string{"authority_level", "authority_reason", "claim_key", "claim_value", "conflict_state", "superseded_by"} {
		ok, err := st.hasColumn(ctx, "knowledge", col)
		if err != nil || !ok {
			t.Fatalf("R-03 column %s not added: ok=%v err=%v", col, ok, err)
		}
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatalf("list after migration: %v", err)
	}
	if len(all) != 1 || all[0].ID != "k_legacy" || all[0].ObservationUntil != nil {
		t.Fatalf("legacy row not preserved: %+v", all)
	}
	if all[0].AuthorityLevel != 0 || all[0].AuthorityReason != "" || all[0].ClaimKey != "" || all[0].ClaimValue != "" || all[0].ConflictState != "none" || all[0].SupersededBy != "" {
		t.Fatalf("legacy row R-03 defaults wrong: %+v", all[0])
	}
	v, err := st.SchemaVersion(ctx)
	if err != nil || v != "4" {
		t.Fatalf("schema version = %q err=%v", v, err)
	}
}

func TestMigrateAddsEvidenceVerificationColumnsToLegacySQLite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-evidence.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := `CREATE TABLE evidence (
  id TEXT PRIMARY KEY,
  knowledge_id TEXT NOT NULL,
  chunk_id TEXT NOT NULL DEFAULT '',
  evidence_type TEXT NOT NULL DEFAULT 'doc',
  ref_path TEXT NOT NULL DEFAULT '',
  page_no INTEGER NOT NULL DEFAULT 0,
  quote TEXT NOT NULL DEFAULT ''
);`
	if _, err := raw.Exec(legacyDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO evidence(id,knowledge_id,chunk_id,evidence_type,ref_path,page_no,quote) VALUES('ev_legacy','k_legacy','','manual','doc://legacy',0,'legacy quote')`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer st.Close()
	for _, column := range []string{"source_document_id", "content_hash", "verification", "verified_at"} {
		ok, err := st.hasColumn(ctx, "evidence", column)
		if err != nil || !ok {
			t.Fatalf("evidence.%s not added: ok=%v err=%v", column, ok, err)
		}
	}
	legacy, err := st.GetEvidenceForKnowledge(ctx, "k_legacy")
	if err != nil || len(legacy) != 1 {
		t.Fatalf("legacy evidence = %+v err=%v, want 1 preserved row", legacy, err)
	}
	if legacy[0].ID != "ev_legacy" || legacy[0].Quote != "legacy quote" || legacy[0].Verification != "" || legacy[0].ContentHash != "" || legacy[0].SourceDocumentID != "" || legacy[0].VerifiedAt != "" {
		t.Fatalf("legacy evidence row not preserved back-compatibly: %+v", legacy[0])
	}
	// Re-running migrations must be idempotent.
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}

	// New evidence fields round-trip through SaveKnowledgeBundle/GetEvidence.
	now := "2026-12-27T00:00:00Z"
	k := domain.Knowledge{
		ID: "k_new_ev", NodeID: "k_new_ev", Title: "t", Summary: "s", ProjectID: "p",
		KnowledgeDomain: "d", ACLPolicyID: "acl", Status: "active", Confidence: 0.9,
		SourceType: "rag", Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	ev := domain.Evidence{
		ID: "ev_new", KnowledgeID: k.ID, ChunkID: "chunk_new", EvidenceType: "doc",
		RefPath: "handbook.pdf", PageNo: 3, Quote: "verified quote",
		SourceDocumentID: "src_new", ContentHash: "hash_new",
		Verification: "verified_chunk", VerifiedAt: now,
	}
	if err := st.SaveKnowledgeBundle(ctx, k, nil, []domain.Evidence{ev}, "test"); err != nil {
		t.Fatalf("save evidence with verification fields: %v", err)
	}
	got, err := st.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil || len(got) != 1 {
		t.Fatalf("new evidence = %+v err=%v", got, err)
	}
	if got[0].SourceDocumentID != "src_new" || got[0].ContentHash != "hash_new" || got[0].Verification != "verified_chunk" || got[0].VerifiedAt != now {
		t.Fatalf("verification fields did not round-trip: %+v", got[0])
	}
}

// TestMigrateCreatesErrorCitationReviewTableOnLegacySQLite models upgrading an
// existing database that predates the R-02 error_citation_review table. Open()
// must create the new table idempotently without touching legacy
// search_event/search_feedback rows, and legacy adopted feedback without
// reviews must leave the error-citation denominator at zero.
func TestMigrateCreatesErrorCitationReviewTableOnLegacySQLite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-ecr.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := []string{
		`CREATE TABLE search_event (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL DEFAULT '',
  api_key_id TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  knowledge_domain TEXT NOT NULL DEFAULT '',
  experiment_id TEXT NOT NULL DEFAULT '',
  experiment_arm TEXT NOT NULL DEFAULT '',
  assignment_source TEXT NOT NULL DEFAULT '',
  hint_id TEXT NOT NULL DEFAULT '',
  contract_version TEXT NOT NULL DEFAULT '',
  entry_source TEXT NOT NULL DEFAULT '',
  activation_enabled INTEGER NOT NULL DEFAULT 0,
  result_count INTEGER NOT NULL DEFAULT 0,
  activation_only_count INTEGER NOT NULL DEFAULT 0,
  results TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL
)`,
		`CREATE TABLE search_feedback (
  id TEXT PRIMARY KEY,
  search_id TEXT NOT NULL,
  knowledge_id TEXT NOT NULL,
  verdict TEXT NOT NULL,
  task_outcome TEXT NOT NULL DEFAULT 'unknown',
  activation_only INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  actor TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(search_id, knowledge_id)
)`,
		`INSERT INTO search_event(id,session_id,api_key_id,project_id,knowledge_domain,experiment_id,experiment_arm,assignment_source,hint_id,contract_version,entry_source,activation_enabled,result_count,activation_only_count,results,created_at)
VALUES('srch_legacy','sess','key_legacy','p','d','','','','','1','',1,2,1,'[{"knowledge_id":"k_legacy","activation_only":true},{"knowledge_id":"k_legacy_2"}]','2026-12-01T00:00:00Z')`,
		`INSERT INTO search_feedback(id,search_id,knowledge_id,verdict,task_outcome,activation_only,note,actor,created_at,updated_at)
VALUES('sf_legacy','srch_legacy','k_legacy','adopted','success',1,'legacy note','key_legacy','2026-12-01T00:00:00Z','2026-12-01T00:00:00Z')`,
	}
	for _, ddl := range legacyDDL {
		if _, err := raw.Exec(ddl); err != nil {
			t.Fatalf("seed legacy ddl: %v", err)
		}
	}
	raw.Close()

	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	// The new table is auto-created by schema.sql on open.
	var tableName string
	if err := st.queryRow(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'error_citation_review'").Scan(&tableName); err != nil {
		t.Fatalf("error_citation_review table not created on legacy db: %v", err)
	}
	// Legacy search/feedback rows survive unchanged.
	fb, err := st.GetSearchFeedback(ctx, "srch_legacy", "k_legacy")
	if err != nil || fb.Verdict != "adopted" || !fb.ActivationOnly || fb.Actor != "key_legacy" {
		t.Fatalf("legacy feedback row not preserved: %+v err=%v", fb, err)
	}
	// No reviews yet: denominator 0 for overall and both arms.
	before, err := st.ErrorCitationAggregate(ctx, "2026-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if before.ReviewedAdoptedItems != 0 || before.Errors != 0 {
		t.Fatalf("legacy aggregate before reviews = %+v, want 0/0", before)
	}

	// A review written after the upgrade works and derives from legacy data.
	now := domain.Now()
	stored, created, err := st.UpsertErrorCitationReview(ctx, domain.ErrorCitationReview{
		SearchID: "srch_legacy", KnowledgeID: "k_legacy", ActivationOnly: fb.ActivationOnly, Arm: "on",
		Reviewer: "alice", Verdict: "wrong", Note: "legacy review", ReviewedAt: now, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || !created || stored.ID == "" {
		t.Fatalf("upsert review on legacy db: created=%v err=%v", created, err)
	}
	after, err := st.ErrorCitationAggregate(ctx, "2026-01-01T00:00:00Z")
	if err != nil || after.ReviewedAdoptedItems != 1 || after.Errors != 1 {
		t.Fatalf("aggregate after review = %+v err=%v, want reviewed=1 errors=1", after, err)
	}
	// Re-running migrations is idempotent and preserves rows.
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if v, err := st.SchemaVersion(ctx); err != nil || v != "4" {
		t.Fatalf("schema version = %q err=%v, want 4", v, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("reopen migrated db: %v", err)
	}
	defer st2.Close()
	got, err := st2.GetErrorCitationReview(ctx, "srch_legacy", "k_legacy", "alice")
	if err != nil || got.Verdict != "wrong" || got.ID != stored.ID || got.CreatedAt != stored.CreatedAt {
		t.Fatalf("review not preserved across reopen: %+v err=%v", got, err)
	}
}
