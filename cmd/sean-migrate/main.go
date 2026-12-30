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

	"github.com/Jarcem/SEAN/internal/config"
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
	"scheduler_job",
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
	if _, err := scheduler.NewStore(ctx, src); err != nil {
		fmt.Fprintln(os.Stderr, "prepare source scheduler table:", err)
		os.Exit(1)
	}

	if *check {
		for _, t := range tables {
			n, err := countRows(ctx, src.DB, t)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", t, err)
				continue
			}
			fmt.Printf("%s: %d\n", t, n)
		}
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
	if _, err := scheduler.NewStore(ctx, dst); err != nil {
		fmt.Fprintln(os.Stderr, "prepare target scheduler table:", err)
		os.Exit(1)
	}

	if err := migrateTables(ctx, src, dst, tables, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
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
