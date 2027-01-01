// Command sean-migrate copies all SEAN business data from a SQLite database to a
// PostgreSQL database (or reports row counts with -check). Both backends share the
// same schema, so the copy is a straight table-by-table SELECT * / INSERT.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/store"
)

// tables lists every user/business table that must be migrated, including
// scheduler_job (owned by internal/scheduler and created outside schema.sql).
// schema_migrations is deliberately excluded: the destination records its own
// schema versions when store.Open migrates it, so copying source rows would
// collide with those infrastructure rows. A test keeps this list in sync with
// every CREATE TABLE in internal/store/schema.sql.
var tables = []string{
	"settings", "acl_policy", "api_key", "role_binding",
	"source_document", "source_import_job",
	"knowledge", "knowledge_version", "knowledge_chunk", "knowledge_version_chunk", "evidence",
	"knowledge_index_state",
	"turn_conclusion", "session_state", "distillation_task",
	"activation_node", "activation_edge", "activation_config",
	"audit_log", "decision_ticket", "activation_trace", "activation_cooccurrence",
	"search_event", "search_feedback",
	"error_citation_review",
	"knowledge_conflict", "knowledge_classification", "wiki_change_event",
	"wiki_draft", "wiki_summary_card", "wiki_hint_event", "agent_turn",
	"metric_counter",
	"scheduler_job", "scheduler_run",
}

// migratePeriodicTypes mirrors the periodic job registry in cmd/sean. The
// intervals are only used when migration must create a canonical row for a
// type that has no legacy pending row; the running service reads the live
// intervals again on every completion.
func migratePeriodicTypes() []scheduler.PeriodicType {
	envOr := func(key string, def time.Duration) func(context.Context) time.Duration {
		return func(context.Context) time.Duration {
			if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
				if d, err := time.ParseDuration(raw); err == nil && d > 0 {
					return d
				}
			}
			return def
		}
	}
	return []scheduler.PeriodicType{
		{Type: "reconcile", Interval: envOr("SEAN_RECONCILE_INTERVAL", 5*time.Minute)},
		{Type: "promote_observations", Interval: envOr("SEAN_PROMOTE_INTERVAL", time.Minute)},
		{Type: "activation_maintenance", Interval: envOr("SEAN_ACTIVATION_MAINTENANCE_INTERVAL", time.Hour)},
		{Type: "retention", Interval: envOr("SEAN_RETENTION_INTERVAL", 24*time.Hour)},
		{Type: "expire_knowledge", Interval: envOr("SEAN_EXPIRE_INTERVAL", time.Hour)},
		{Type: "wiki_reconcile", Interval: envOr("SEAN_WIKI_RECONCILE_INTERVAL", time.Hour)},
		{Type: "backup", Interval: envOr("SEAN_BACKUP_INTERVAL", 24*time.Hour)},
		{Type: "alert_eval", Interval: envOr("SEAN_ALERT_EVAL_INTERVAL", 30*time.Second)},
		{Type: "wiki_maintenance", Interval: envOr("SEAN_WIKI_MAINTENANCE_INTERVAL", time.Hour)},
		{Type: "lance_maintenance", Interval: envOr("SEAN_VECTOR_MAINTENANCE_INTERVAL", time.Hour)},
	}
}

// mergedSchedulerJobCount estimates the scheduler_job row count after the
// startup/migration merge: one canonical periodic row per registered type plus
// every non-periodic row except expired terminal one-shot history.
func mergedSchedulerJobCount(ctx context.Context, st *store.Store, types []scheduler.PeriodicType, cutoff time.Time) (int64, error) {
	if len(types) == 0 {
		return 0, nil
	}
	args := make([]any, 0, len(types)+1)
	marks := make([]string, 0, len(types))
	for _, pt := range types {
		marks = append(marks, "?")
		args = append(args, pt.Type)
	}
	args = append(args, cutoff.UTC().Format(time.RFC3339Nano))
	q := "SELECT COUNT(*) FROM scheduler_job WHERE job_type NOT IN (" + strings.Join(marks, ",") + ") AND NOT (status IN ('done','failed') AND updated_at < ?)"
	var n int64
	if err := st.DB.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n + int64(len(types)), nil
}

// mergeSchedulerAfterCopy consolidates the copied legacy periodic chains, makes
// sure every registered periodic type has its canonical row, and only then
// creates the partial unique index. Running this after copying avoids a unique
// conflict against the legacy duplicate pending rows.
func mergeSchedulerAfterCopy(ctx context.Context, st *store.Store, jobs *scheduler.Store, types []scheduler.PeriodicType, now time.Time) (scheduler.ConsolidateResult, error) {
	res, err := jobs.ConsolidateLegacyPeriodic(ctx, types, now)
	if err != nil {
		return res, err
	}
	if _, err := jobs.EnsurePeriodic(ctx, types, now); err != nil {
		return res, err
	}
	if err := jobs.EnsurePeriodicConstraint(ctx); err != nil {
		return res, err
	}
	return res, nil
}

func main() {
	sqlitePath := flag.String("from", "", "SQLite database file path (required)")
	pgDSN := flag.String("to", "", "PostgreSQL DSN (required unless -check)")
	check := flag.Bool("check", false, "only compare row counts, do not copy")
	flag.Parse()

	ctx := context.Background()
	if *sqlitePath == "" {
		fmt.Fprintln(os.Stderr, "missing -from")
		os.Exit(2)
	}
	srcCfg := config.Config{DBBackend: "sqlite", SQLitePath: *sqlitePath}
	src, err := store.Open(ctx, srcCfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open source:", err)
		os.Exit(1)
	}
	defer src.Close()
	// scheduler_job lives outside schema.sql and is created lazily when the
	// server boots. Ensure it exists on the source so old databases that never
	// started the scheduler can still be checked/migrated.
	srcJobs, err := scheduler.NewStore(ctx, src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "prepare source scheduler table:", err)
		os.Exit(1)
	}
	periodicTypes := migratePeriodicTypes()
	now := time.Now().UTC()
	retentionCutoff := now.Add(-7 * 24 * time.Hour)

	if *check {
		var dst *store.Store
		if *pgDSN != "" {
			dstCfg := config.Config{DBBackend: "postgres", PostgresDSN: *pgDSN}
			dst, err = store.Open(ctx, dstCfg)
			if err != nil {
				fmt.Fprintln(os.Stderr, "open target for check:", err)
				os.Exit(1)
			}
			defer dst.Close()
			_, err = scheduler.NewStore(ctx, dst)
			if err != nil {
				fmt.Fprintln(os.Stderr, "prepare target scheduler table for check:", err)
				os.Exit(1)
			}
		}
		for _, t := range tables {
			n, err := countRows(ctx, src.DB, t)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", t, err)
				continue
			}
			fmt.Printf("%s: %d\n", t, n)
		}
		srcMerged, mergedErr := mergedSchedulerJobCount(ctx, src, periodicTypes, retentionCutoff)
		if mergedErr != nil {
			fmt.Fprintln(os.Stderr, "scheduler_job merged count:", mergedErr)
			os.Exit(1)
		}
		fmt.Printf("scheduler_job_merged: %d\n", srcMerged)
		if dst != nil {
			mismatches := 0
			for _, t := range tables {
				srcN, serr := countRows(ctx, src.DB, t)
				dstN, derr := countRows(ctx, dst.DB, t)
				if serr != nil || derr != nil {
					fmt.Fprintf(os.Stderr, "%s: source=%v target=%v\n", t, serr, derr)
					mismatches++
					continue
				}
				if t == "scheduler_job" {
					continue // compared after merge below
				}
				if srcN != dstN {
					fmt.Fprintf(os.Stderr, "%s row count mismatch: source=%d target=%d\n", t, srcN, dstN)
					mismatches++
				}
			}
			dstMerged, derr := mergedSchedulerJobCount(ctx, dst, periodicTypes, retentionCutoff)
			if derr != nil {
				fmt.Fprintln(os.Stderr, "target scheduler_job merged count:", derr)
				os.Exit(1)
			}
			if srcMerged != dstMerged {
				fmt.Fprintf(os.Stderr, "scheduler_job merged row count mismatch: source=%d target=%d\n", srcMerged, dstMerged)
				mismatches++
			}
			if mismatches > 0 {
				os.Exit(1)
			}
			fmt.Println("check: source and target merged row counts match")
		}
		_ = srcJobs
		return
	}

	if *pgDSN == "" {
		fmt.Fprintln(os.Stderr, "missing -to")
		os.Exit(2)
	}
	dstCfg := config.Config{DBBackend: "postgres", PostgresDSN: *pgDSN}
	dst, err := store.Open(ctx, dstCfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open target:", err)
		os.Exit(1)
	}
	defer dst.Close()
	// The destination's store.Open creates the schema.sql tables but not the
	// scheduler-owned table, so create it before copying scheduler_job.
	dstJobs, err := scheduler.NewStore(ctx, dst)
	if err != nil {
		fmt.Fprintln(os.Stderr, "prepare target scheduler table:", err)
		os.Exit(1)
	}

	if err := migrateTables(ctx, src, dst, tables, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Copied legacy data may contain dozens of duplicate periodic chains. Merge
	// them exactly like startup does, then create the partial unique index.
	mergeRes, err := mergeSchedulerAfterCopy(ctx, dst, dstJobs, periodicTypes, now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "scheduler merge after copy:", err)
		os.Exit(1)
	}
	_ = dstJobs
	_ = srcJobs
	detail := fmt.Sprintf("deleted_legacy_rows=%d created_periodic_rows=%d kept_periodic_rows=%d pruned_terminal_rows=%d periodic_types=%d",
		mergeRes.DeletedLegacyRows, mergeRes.CreatedPeriodicRows, mergeRes.KeptPeriodicRows, mergeRes.PrunedTerminalRows, mergeRes.PeriodicTypes)
	_ = dst.InsertAudit(ctx, domain.AuditEvent{Actor: "system:migration", ActorType: "system", Action: "scheduler_legacy_cleanup", ResourceType: "scheduler_job", ResourceID: "migration", Decision: "allow", Detail: detail})
	fmt.Printf("scheduler merge: %s\n", detail)
	fmt.Printf("scheduler_job_merged: ")
	if n, err := mergedSchedulerJobCount(ctx, dst, periodicTypes, retentionCutoff); err == nil {
		fmt.Println(n)
	} else {
		fmt.Println("error:", err)
	}
}

// sqlQuerier is implemented by both *sql.DB and *sql.Tx.
type sqlQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// sqlExecutor is implemented by both *sql.DB and *sql.Tx.
type sqlExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// migrateTables copies every named table inside one target transaction and
// verifies that the source and target row counts match afterwards.
func migrateTables(ctx context.Context, src, dst *store.Store, names []string, out io.Writer) error {
	tx, err := dst.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin target transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range names {
		if err := copyTable(ctx, src.DB, tx, dst.Backend, t); err != nil {
			return fmt.Errorf("copy %s: %w", t, err)
		}
		srcN, err := countRows(ctx, src.DB, t)
		if err != nil {
			return fmt.Errorf("count source %s: %w", t, err)
		}
		dstN, err := countRows(ctx, tx, t)
		if err != nil {
			return fmt.Errorf("count target %s: %w", t, err)
		}
		if srcN != dstN {
			return fmt.Errorf("copy %s: row count mismatch: source=%d target=%d", t, srcN, dstN)
		}
		if out != nil {
			fmt.Fprintf(out, "%s: %d -> %d\n", t, srcN, dstN)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit target transaction: %w", err)
	}
	return nil
}

func countRows(ctx context.Context, db sqlQuerier, table string) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n)
	return n, err
}

// buildInsertSQL builds an explicit-column INSERT for the destination backend.
// PostgreSQL uses $N placeholders; SQLite uses ?. settings is the only table
// where the destination already contains a seed row
// (activation_defaults_version written by store.Open's data migration), so it
// keeps the destination's value instead of failing on the primary key.
func buildInsertSQL(table string, cols []string, backend string) string {
	placeholders := make([]string, len(cols))
	for i := range cols {
		if backend == "postgres" {
			placeholders[i] = "$" + strconv.Itoa(i+1)
		} else {
			placeholders[i] = "?"
		}
	}
	query := "INSERT INTO " + table + " (" + strings.Join(cols, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
	if table == "settings" {
		query += " ON CONFLICT DO NOTHING"
	}
	return query
}

func copyTable(ctx context.Context, src *sql.DB, dst sqlExecutor, dstBackend, table string) error {
	rows, err := src.QueryContext(ctx, "SELECT * FROM "+table)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	insertSQL := buildInsertSQL(table, cols, dstBackend)
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		// Keep []byte values as []byte: SQLite BLOB columns map to PostgreSQL
		// BYTEA, and pgx cannot binary-encode a Go string into bytea. TEXT
		// values still arrive as strings, which both backends accept.
		if _, err := dst.ExecContext(ctx, insertSQL, vals...); err != nil {
			return err
		}
	}
	return rows.Err()
}
