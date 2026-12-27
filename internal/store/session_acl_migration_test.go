package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
)

// TestSessionACLAdditiveMigrationAndBackfill builds a pre-fix SQLite database
// (no acl_policy_id on turn_conclusion/distillation_task), inserts legacy rows
// with varied provenance, then opens it with the current Store. It verifies:
//   - both columns are added additively without rebuilding tables;
//   - distillation_task ACL is backfilled from its api_key;
//   - turn_conclusion ACL is backfilled from matching distillation_task rows;
//   - ambiguous or unresolvable legacy rows stay ” (fail-closed);
//   - existing rows and the UNIQUE(session_id, turn_seq) constraint are intact;
//   - the migration is idempotent.
func TestSessionACLAdditiveMigrationAndBackfill(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-session-acl.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := []string{
		`CREATE TABLE api_key (
  id TEXT PRIMARY KEY, key_hash TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
  owner TEXT NOT NULL DEFAULT '', role TEXT NOT NULL DEFAULT 'rd-agent',
  acl_policy_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active',
  scopes TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL,
  expires_at TEXT, last_used_at TEXT
)`,
		`CREATE TABLE turn_conclusion (
  id TEXT PRIMARY KEY, session_id TEXT NOT NULL, turn_seq INTEGER NOT NULL,
  conclusion_digest TEXT NOT NULL, content TEXT NOT NULL DEFAULT '',
  content_ref TEXT NOT NULL DEFAULT '', content_hash TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '', knowledge_domain TEXT NOT NULL DEFAULT '',
  post_id TEXT NOT NULL DEFAULT '', tool_call_summary TEXT NOT NULL DEFAULT '',
  artifact_refs TEXT NOT NULL DEFAULT '[]', status TEXT NOT NULL DEFAULT 'submitted',
  created_at TEXT NOT NULL, UNIQUE(session_id, turn_seq)
)`,
		`CREATE TABLE distillation_task (
  id TEXT PRIMARY KEY, session_id TEXT NOT NULL, turn_seq INTEGER NOT NULL,
  api_key_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'pending',
  attempt INTEGER NOT NULL DEFAULT 0, error_message TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL
)`,
	}
	for _, ddl := range legacyDDL {
		if _, err := raw.Exec(ddl); err != nil {
			raw.Close()
			t.Fatalf("legacy ddl: %v", err)
		}
	}
	now := "2026-01-01T00:00:00Z"
	for _, k := range []struct{ id, acl string }{
		{"key_a", "acl-a"}, {"key_b", "acl-b"}, {"key_empty", ""},
	} {
		if _, err := raw.Exec(`INSERT INTO api_key(id,key_hash,name,owner,role,acl_policy_id,status,scopes,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, k.id, "hash-"+k.id, k.id, "", "rd-agent", k.acl, "active", "[]", now); err != nil {
			raw.Close()
			t.Fatalf("seed api key %s: %v", k.id, err)
		}
	}
	type taskSeed struct {
		id, session, apiKey string
		seq                 int
	}
	for _, tk := range []taskSeed{
		{"task_a", "sess-a", "key_a", 1},
		{"task_a2", "sess-a", "key_a", 2},
		{"task_b", "sess-b", "key_b", 1},
		{"task_no_key", "sess-nokey", "key_ghost", 1},
		{"task_empty_key", "sess-emptykey", "key_empty", 1},
		{"task_ambig_1", "sess-ambig", "key_a", 1},
		{"task_ambig_2", "sess-ambig", "key_b", 1},
	} {
		if _, err := raw.Exec(`INSERT INTO distillation_task(id,session_id,turn_seq,api_key_id,status,attempt,error_message,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, tk.id, tk.session, tk.seq, tk.apiKey, "pending", 0, "", now, now); err != nil {
			raw.Close()
			t.Fatalf("seed task %s: %v", tk.id, err)
		}
	}
	type turnSeed struct {
		id, session string
		seq         int
	}
	for _, tc := range []turnSeed{
		{"turn_a1", "sess-a", 1},
		{"turn_b1", "sess-b", 1},
		{"turn_nokey", "sess-nokey", 1},
		{"turn_emptykey", "sess-emptykey", 1},
		{"turn_ambig", "sess-ambig", 1},
		{"turn_notask", "sess-notask", 1},
	} {
		if _, err := raw.Exec(`INSERT INTO turn_conclusion(id,session_id,turn_seq,conclusion_digest,content,content_ref,content_hash,project_id,knowledge_domain,post_id,tool_call_summary,artifact_refs,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, tc.id, tc.session, tc.seq, "digest-"+tc.id, "content-"+tc.id, "", "hash-"+tc.id, "proj", "delivery", "", "", "[]", "submitted", now); err != nil {
			raw.Close()
			t.Fatalf("seed turn %s: %v", tc.id, err)
		}
	}
	raw.Close()

	cfg := config.Config{DBBackend: "sqlite", SQLitePath: path}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer st.Close()

	for _, table := range []string{"turn_conclusion", "distillation_task"} {
		ok, err := st.hasColumn(ctx, table, "acl_policy_id")
		if err != nil || !ok {
			t.Fatalf("%s.acl_policy_id missing after migration: ok=%v err=%v", table, ok, err)
		}
	}

	wantTaskACL := map[string]string{
		"task_a":         "acl-a",
		"task_a2":        "acl-a",
		"task_b":         "acl-b",
		"task_no_key":    "",
		"task_empty_key": "",
		"task_ambig_1":   "acl-a",
		"task_ambig_2":   "acl-b",
	}
	for id, want := range wantTaskACL {
		got, err := st.GetDistillationTask(ctx, id)
		if err != nil {
			t.Fatalf("get task %s: %v", id, err)
		}
		if got.ACLPolicyID != want {
			t.Fatalf("task %s ACL = %q, want %q", id, got.ACLPolicyID, want)
		}
	}

	wantTurnACL := map[string]string{
		"sess-a":        "acl-a",
		"sess-b":        "acl-b",
		"sess-nokey":    "",
		"sess-emptykey": "",
		"sess-ambig":    "",
		"sess-notask":   "",
	}
	for session, want := range wantTurnACL {
		got, err := st.GetTurnConclusionBySessionSeq(ctx, session, 1)
		if err != nil {
			t.Fatalf("get turn %s: %v", session, err)
		}
		if got.ACLPolicyID != want {
			t.Fatalf("turn %s ACL = %q, want %q", session, got.ACLPolicyID, want)
		}
	}

	// Re-running the additive data migrations must be a no-op with respect to
	// backfilled values and row counts.
	if err := st.applyDataMigrations(ctx); err != nil {
		t.Fatalf("re-run data migrations: %v", err)
	}
	if again, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-ambig", 1); err != nil || again.ACLPolicyID != "" {
		t.Fatalf("ambiguous legacy turn changed on re-run: %+v err=%v", again, err)
	}
	if again, err := st.GetDistillationTask(ctx, "task_a"); err != nil || again.ACLPolicyID != "acl-a" {
		t.Fatalf("backfilled task changed on re-run: %+v err=%v", again, err)
	}

	// The legacy UNIQUE(session_id, turn_seq) constraint must still be intact
	// (no table rebuild) and a same-ACL duplicate stays idempotent.
	dup, created, err := st.InsertTurnConclusionIfAbsent(ctx, turnForACL("sess-a", 1, "acl-a", "hash-turn_a1"))
	if err != nil || created || dup.ID != "turn_a1" || dup.ACLPolicyID != "acl-a" {
		t.Fatalf("same-ACL duplicate after migration: got=%+v created=%v err=%v", dup, created, err)
	}
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO turn_conclusion(id,session_id,turn_seq,conclusion_digest,content,content_ref,content_hash,project_id,knowledge_domain,post_id,tool_call_summary,artifact_refs,status,created_at,acl_policy_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, "turn_dup_raw", "sess-a", 1, "d", "c", "", "h", "", "", "", "", "[]", "submitted", now, "acl-a"); err == nil {
		t.Fatal("legacy UNIQUE(session_id, turn_seq) constraint was lost")
	}

	// New writes on the migrated database enforce ownership as usual.
	appended, created, err := st.InsertTurnConclusionIfAbsent(ctx, turnForACL("sess-a", 2, "acl-a", "hash-new-a2"))
	if err != nil || !created || appended.ACLPolicyID != "acl-a" {
		t.Fatalf("append turn on migrated session: got=%+v created=%v err=%v", appended, created, err)
	}
	if _, created, err = st.InsertTurnConclusionIfAbsent(ctx, turnForACL("sess-a", 3, "acl-b", "hash-new-b3")); created || !errors.Is(err, ErrSessionACLConflict) || !errors.Is(err, ErrConflict) {
		t.Fatalf("cross-ACL append on migrated session: created=%v err=%v, want ErrSessionACLConflict/ErrConflict", created, err)
	}
	// An unresolved legacy turn cannot be claimed by a concrete ACL retroactively.
	if _, created, err = st.InsertTurnConclusionIfAbsent(ctx, turnForACL("sess-nokey", 2, "acl-b", "hash-claim")); created || !errors.Is(err, ErrSessionACLConflict) {
		t.Fatalf("claiming unowned legacy session: created=%v err=%v, want ErrSessionACLConflict", created, err)
	}
}

// TestSessionACLColumnsExistOnFreshSchema verifies new databases get the ACL
// columns directly from schema.sql.
func TestSessionACLColumnsExistOnFreshSchema(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	for _, table := range []string{"turn_conclusion", "distillation_task"} {
		ok, err := s.hasColumn(ctx, table, "acl_policy_id")
		if err != nil || !ok {
			t.Fatalf("fresh %s.acl_policy_id missing: ok=%v err=%v", table, ok, err)
		}
	}
}
