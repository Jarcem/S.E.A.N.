package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/store"
)

// schemaTableNames parses every CREATE TABLE statement out of the shared
// schema.sql so the coverage test fails whenever a new table is added without
// adding it to the migrate list.
func schemaTableNames(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "store", "schema.sql"))
	if err != nil {
		t.Fatalf("read schema.sql: %v", err)
	}
	re := regexp.MustCompile(`(?mi)^\s*CREATE TABLE(?: IF NOT EXISTS)?\s+([a-zA-Z0-9_]+)`)
	out := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
		out[m[1]] = true
	}
	if len(out) == 0 {
		t.Fatal("parsed no CREATE TABLE statements from schema.sql")
	}
	return out
}

func openSQLiteStore(t *testing.T, name string) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	st, err := store.Open(context.Background(), config.Config{DBBackend: "sqlite", SQLitePath: path})
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := scheduler.NewStore(context.Background(), st); err != nil {
		t.Fatalf("prepare %s scheduler table: %v", name, err)
	}
	return st
}

func TestMigrateTableListCoversSchema(t *testing.T) {
	schemaTables := schemaTableNames(t)

	listed := map[string]bool{}
	for _, name := range tables {
		if listed[name] {
			t.Errorf("migrate table list contains duplicate %q", name)
		}
		listed[name] = true
	}
	// schema_migrations is owned by the destination's store.Open migration;
	// copying source rows would conflict with the versions the target records.
	if listed["schema_migrations"] {
		t.Error("schema_migrations must not be copied by sean-migrate")
	}
	for name := range schemaTables {
		if name == "schema_migrations" {
			continue
		}
		if !listed[name] {
			t.Errorf("migrate table list is missing schema.sql table %q", name)
		}
	}
	// scheduler_job and scheduler_run are created by internal/scheduler rather
	// than schema.sql.
	for _, schedulerTable := range []string{"scheduler_job", "scheduler_run"} {
		if !listed[schedulerTable] {
			t.Errorf("migrate table list is missing %s", schedulerTable)
		}
	}
	for name := range listed {
		if name == "scheduler_job" || name == "scheduler_run" || schemaTables[name] {
			continue
		}
		t.Errorf("migrate table list contains unknown table %q", name)
	}

	// Cross-check the parsed/static list against the physical SQLite schema so
	// a parser change or a table created outside schema.sql cannot slip by.
	src := openSQLiteStore(t, "coverage.db")
	rows, err := src.DB.QueryContext(context.Background(), `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	live := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		live[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name := range schemaTables {
		if !live[name] {
			t.Errorf("schema.sql table %q missing from opened database", name)
		}
	}
	for name := range live {
		if name == "schema_migrations" || name == "scheduler_job" || name == "scheduler_run" {
			continue
		}
		if !listed[name] {
			t.Errorf("opened database table %q is missing from migrate table list", name)
		}
	}
	for name := range listed {
		if !live[name] {
			t.Errorf("migrate table %q does not exist in the opened source database", name)
		}
	}
}

func TestMigrateCopiesNewTablesAndPreservesColumns(t *testing.T) {
	ctx := context.Background()
	src := openSQLiteStore(t, "source.db")
	dst := openSQLiteStore(t, "target.db")

	const ts = "2026-12-27T10:00:00Z"
	seeds := []struct {
		query string
		args  []any
	}{
		{
			query: `INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)`,
			args:  []any{"custom_setting", "keep-me", ts},
		},
		{
			query: `INSERT INTO wiki_draft(id,knowledge_id,node_id,content,base_commit,status,run_id,reason,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			args:  []any{"draft_1", "k_1", "node_1", "draft body with \"quotes\", 中文 and\nnewlines", "abc123", "draft", "run_1", "manual edit", ts, ts},
		},
		{
			query: `INSERT INTO wiki_summary_card(knowledge_id,title,summary,project_id,knowledge_domain,confidence,status,updated_at,active) VALUES(?,?,?,?,?,?,?,?,?)`,
			args:  []any{"k_1", "卡片标题", "card summary", "proj_a", "domain_a", 0.875, "active", ts, 1},
		},
		{
			query: `INSERT INTO wiki_hint_event(id,session_id,turn_id,platform,query,hints,hint_count,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			args:  []any{"hint_1", "sess_1", "turn_1", "mcp", "how do we deploy?", `[{"id":"h1","title":"deploy"}]`, 1, ts},
		},
		{
			query: `INSERT INTO agent_turn(id,session_id,turn_id,platform,project_id,knowledge_domain,created_at) VALUES(?,?,?,?,?,?,?)`,
			args:  []any{"aturn_1", "sess_1", "turn_1", "dsh", "proj_a", "domain_a", ts},
		},
		{
			query: `INSERT INTO error_citation_review(id,search_id,knowledge_id,activation_only,arm,reviewer,verdict,note,reviewed_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			args:  []any{"ecr_1", "srch_1", "k_1", 1, "on", "alice", "wrong", "wrong quote", ts, ts, ts},
		},
		{
			query: `INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			args:  []any{"job_1", "distillation", `{"task_id":"distill_1"}`, "pending", 2, "transient", ts, ts, ts},
		},
	}
	for _, s := range seeds {
		if _, err := src.DB.ExecContext(ctx, s.query, s.args...); err != nil {
			t.Fatalf("seed %q: %v", s.query, err)
		}
	}
	embedding := []byte{0x00, 0x01, 0xff, 0x22, 0x0a, 0x5c}
	if _, err := src.DB.ExecContext(ctx, `INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?)`, "chunk_1", "k_1", 0, "chunk text", "hash_1", embedding, "acl_default", 3, "doc_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := src.DB.ExecContext(ctx, `INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id) VALUES(?,?,?,?,?,?,?,?,?)`, "chunk_null", "k_1", 1, "no embedding", "hash_2", nil, "acl_default", 0, ""); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := migrateTables(ctx, src, dst, tables, &out); err != nil {
		t.Fatalf("migrateTables: %v", err)
	}
	for _, want := range []string{
		"wiki_draft: 1 -> 1",
		"wiki_summary_card: 1 -> 1",
		"wiki_hint_event: 1 -> 1",
		"agent_turn: 1 -> 1",
		"error_citation_review: 1 -> 1",
		"scheduler_job: 1 -> 1",
		"settings: 2 -> 2",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("migration output missing %q:\n%s", want, out.String())
		}
	}

	// Every migrated table must have matching row counts on both sides.
	for _, name := range tables {
		srcN, err := countRows(ctx, src.DB, name)
		if err != nil {
			t.Fatalf("count source %s: %v", name, err)
		}
		dstN, err := countRows(ctx, dst.DB, name)
		if err != nil {
			t.Fatalf("count target %s: %v", name, err)
		}
		if srcN != dstN {
			t.Errorf("%s row count source=%d target=%d", name, srcN, dstN)
		}
	}

	// New tables: verify every column survived the SELECT * / INSERT copy.
	var draftContent, draftBase, draftStatus, draftReason string
	if err := dst.DB.QueryRowContext(ctx, `SELECT content,base_commit,status,reason FROM wiki_draft WHERE id=?`, "draft_1").Scan(&draftContent, &draftBase, &draftStatus, &draftReason); err != nil {
		t.Fatal(err)
	}
	if draftContent != "draft body with \"quotes\", 中文 and\nnewlines" || draftBase != "abc123" || draftStatus != "draft" || draftReason != "manual edit" {
		t.Errorf("wiki_draft row mismatch: content=%q base=%q status=%q reason=%q", draftContent, draftBase, draftStatus, draftReason)
	}
	var cardTitle, cardSummary string
	var cardConfidence float64
	var cardActive int
	if err := dst.DB.QueryRowContext(ctx, `SELECT title,summary,confidence,active FROM wiki_summary_card WHERE knowledge_id=?`, "k_1").Scan(&cardTitle, &cardSummary, &cardConfidence, &cardActive); err != nil {
		t.Fatal(err)
	}
	if cardTitle != "卡片标题" || cardSummary != "card summary" || cardConfidence != 0.875 || cardActive != 1 {
		t.Errorf("wiki_summary_card row mismatch: title=%q summary=%q confidence=%v active=%d", cardTitle, cardSummary, cardConfidence, cardActive)
	}
	var hintQuery, hints string
	var hintCount int
	if err := dst.DB.QueryRowContext(ctx, `SELECT query,hints,hint_count FROM wiki_hint_event WHERE id=?`, "hint_1").Scan(&hintQuery, &hints, &hintCount); err != nil {
		t.Fatal(err)
	}
	if hintQuery != "how do we deploy?" || hints != `[{"id":"h1","title":"deploy"}]` || hintCount != 1 {
		t.Errorf("wiki_hint_event row mismatch: query=%q hints=%q count=%d", hintQuery, hints, hintCount)
	}
	var jobType, jobPayload, jobStatus, jobLastError string
	var jobAttempt int
	if err := dst.DB.QueryRowContext(ctx, `SELECT job_type,payload,status,attempt,last_error FROM scheduler_job WHERE id=?`, "job_1").Scan(&jobType, &jobPayload, &jobStatus, &jobAttempt, &jobLastError); err != nil {
		t.Fatal(err)
	}
	if jobType != "distillation" || jobPayload != `{"task_id":"distill_1"}` || jobStatus != "pending" || jobAttempt != 2 || jobLastError != "transient" {
		t.Errorf("scheduler_job row mismatch: type=%q payload=%q status=%q attempt=%d err=%q", jobType, jobPayload, jobStatus, jobAttempt, jobLastError)
	}
	var ecrSearch, ecrKnowledge, ecrArm, ecrReviewer, ecrVerdict, ecrNote, ecrReviewedAt string
	var ecrActivationOnly int
	if err := dst.DB.QueryRowContext(ctx, `SELECT search_id,knowledge_id,activation_only,arm,reviewer,verdict,note,reviewed_at FROM error_citation_review WHERE id=?`, "ecr_1").
		Scan(&ecrSearch, &ecrKnowledge, &ecrActivationOnly, &ecrArm, &ecrReviewer, &ecrVerdict, &ecrNote, &ecrReviewedAt); err != nil {
		t.Fatal(err)
	}
	if ecrSearch != "srch_1" || ecrKnowledge != "k_1" || ecrActivationOnly != 1 || ecrArm != "on" || ecrReviewer != "alice" || ecrVerdict != "wrong" || ecrNote != "wrong quote" || ecrReviewedAt != ts {
		t.Errorf("error_citation_review row mismatch: search=%q knowledge=%q activation_only=%d arm=%q reviewer=%q verdict=%q note=%q reviewed_at=%q",
			ecrSearch, ecrKnowledge, ecrActivationOnly, ecrArm, ecrReviewer, ecrVerdict, ecrNote, ecrReviewedAt)
	}

	// BLOB values (including NULL) must survive as raw bytes; text columns stay text.
	var gotEmb []byte
	if err := dst.DB.QueryRowContext(ctx, `SELECT embedding FROM knowledge_chunk WHERE id=?`, "chunk_1").Scan(&gotEmb); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotEmb, embedding) {
		t.Errorf("embedding bytes = %v, want %v", gotEmb, embedding)
	}
	var gotNull []byte
	if err := dst.DB.QueryRowContext(ctx, `SELECT embedding FROM knowledge_chunk WHERE id=?`, "chunk_null").Scan(&gotNull); err != nil {
		t.Fatal(err)
	}
	if gotNull != nil {
		t.Errorf("NULL embedding copied as %v", gotNull)
	}

	// settings: the destination's own migration row must not be duplicated and
	// the user setting must be copied.
	var custom string
	if err := dst.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, "custom_setting").Scan(&custom); err != nil {
		t.Fatalf("custom setting missing: %v", err)
	}
	if custom != "keep-me" {
		t.Errorf("custom setting = %q, want keep-me", custom)
	}
	var defaults string
	if err := dst.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, "activation_defaults_version").Scan(&defaults); err != nil {
		t.Fatalf("activation_defaults_version missing: %v", err)
	}
	if defaults != "2" {
		t.Errorf("activation_defaults_version = %q, want 2", defaults)
	}

	// schema_migrations is not copied; both sides should report the same
	// current version without duplicate-key failures.
	srcVer, err := src.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dstVer, err := dst.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dstVer != srcVer {
		t.Errorf("schema version target=%q source=%q", dstVer, srcVer)
	}
}

// TestMigrateMergesLegacyPeriodicChains verifies that sean-migrate copies the
// raw scheduler_job rows and then performs the same merge/ensure/constraint
// sequence as service startup, leaving one canonical row per periodic type.
func TestMigrateMergesLegacyPeriodicChains(t *testing.T) {
	ctx := context.Background()
	src := openSQLiteStore(t, "source.db")
	dst := openSQLiteStore(t, "target.db")
	now := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)
	earliest := now.Add(-2 * time.Hour).Format(time.RFC3339Nano)
	later := now.Add(-time.Minute).Format(time.RFC3339Nano)
	old := now.Add(-30 * 24 * time.Hour).Format(time.RFC3339Nano)
	// 30 legacy duplicate reconcile chains plus one legacy done backup row.
	for i := 0; i < 30; i++ {
		next := later
		if i == 17 {
			next = earliest
		}
		if _, err := src.DB.ExecContext(ctx, `INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			"legacy_reconcile_"+strconv.Itoa(i), "reconcile", "null", "pending", 0, "", next, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.DB.ExecContext(ctx, `INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		"legacy_backup_done", "backup", "null", "done", 0, "", now.Format(time.RFC3339Nano), old, old); err != nil {
		t.Fatal(err)
	}
	// One pending oneshot job must survive the merge, and one expired terminal
	// oneshot job must be pruned.
	if _, err := src.DB.ExecContext(ctx, `INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		"oneshot_pending", "source_import", `{"job_id":"j1"}`, "pending", 1, "", now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, err := src.DB.ExecContext(ctx, `INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		"oneshot_old_done", "distillation", "null", "done", 2, "", old, old, old); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := migrateTables(ctx, src, dst, tables, &out); err != nil {
		t.Fatalf("migrateTables: %v", err)
	}
	// The raw copy temporarily carries the legacy duplicate rows.
	if n, err := countRows(ctx, dst.DB, "scheduler_job"); err != nil || n != 33 {
		t.Fatalf("target raw scheduler_job rows = %d, err=%v, want 33", n, err)
	}
	dstJobs, err := scheduler.NewStore(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	periodicTypes := migratePeriodicTypes()
	if _, err := mergeSchedulerAfterCopy(ctx, dst, dstJobs, periodicTypes, now); err != nil {
		t.Fatalf("mergeSchedulerAfterCopy: %v", err)
	}
	// One canonical row per registered periodic type plus the pending oneshot.
	if n, err := countRows(ctx, dst.DB, "scheduler_job"); err != nil || n != int64(len(periodicTypes)+1) {
		t.Fatalf("target merged scheduler_job rows = %d, err=%v, want %d", n, err, len(periodicTypes)+1)
	}
	var reconcileRows int
	var reconcileNext string
	if err := dst.DB.QueryRowContext(ctx, `SELECT COUNT(*), MIN(next_run_at) FROM scheduler_job WHERE job_type='reconcile' AND kind='periodic'`).Scan(&reconcileRows, &reconcileNext); err != nil {
		t.Fatal(err)
	}
	if reconcileRows != 1 {
		t.Fatalf("canonical reconcile rows = %d, want 1", reconcileRows)
	}
	if reconcileNext != earliest {
		t.Fatalf("canonical reconcile next_run_at = %q, want earliest legacy pending %q", reconcileNext, earliest)
	}
	if n, err := countRows(ctx, dst.DB, "scheduler_job"); err != nil || n != int64(len(periodicTypes)+1) {
		t.Fatalf("target merged scheduler_job rows = %d, err=%v", n, err)
	}
	// The partial unique index must exist after the merge.
	var idxCount int
	if err := dst.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='uq_scheduler_periodic_pending'`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 1 {
		t.Fatalf("uq_scheduler_periodic_pending index count = %d, want 1", idxCount)
	}
	// mergedSchedulerJobCount predicts the post-merge count for -check.
	retentionCutoff := now.Add(-7 * 24 * time.Hour)
	srcMerged, err := mergedSchedulerJobCount(ctx, src, periodicTypes, retentionCutoff)
	if err != nil {
		t.Fatal(err)
	}
	dstMerged, err := mergedSchedulerJobCount(ctx, dst, periodicTypes, retentionCutoff)
	if err != nil {
		t.Fatal(err)
	}
	if srcMerged != dstMerged || dstMerged != int64(len(periodicTypes)+1) {
		t.Fatalf("merged counts source=%d target=%d, want %d", srcMerged, dstMerged, len(periodicTypes)+1)
	}
}

func TestBuildInsertSQLUsesBackendPlaceholders(t *testing.T) {
	cols := []string{"id", "title", "active"}
	if got, want := buildInsertSQL("wiki_summary_card", cols, "postgres"), "INSERT INTO wiki_summary_card (id,title,active) VALUES ($1,$2,$3)"; got != want {
		t.Errorf("postgres insert SQL = %q, want %q", got, want)
	}
	if got, want := buildInsertSQL("wiki_summary_card", cols, "sqlite"), "INSERT INTO wiki_summary_card (id,title,active) VALUES (?,?,?)"; got != want {
		t.Errorf("sqlite insert SQL = %q, want %q", got, want)
	}
	if got, want := buildInsertSQL("settings", []string{"key", "value", "updated_at"}, "postgres"), "INSERT INTO settings (key,value,updated_at) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING"; got != want {
		t.Errorf("settings insert SQL = %q, want %q", got, want)
	}
}
