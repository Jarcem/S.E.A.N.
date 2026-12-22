// Command sean-migrate copies all SEAN business data from a SQLite database to a
// PostgreSQL database (or reports row counts with -check). Both backends share the
// same schema, so the copy is a straight table-by-table SELECT * / INSERT.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

var tables = []string{
	"settings", "acl_policy", "api_key", "role_binding",
	"source_document", "source_import_job",
	"knowledge", "knowledge_version", "knowledge_chunk", "evidence",
	"turn_conclusion", "session_state", "distillation_task",
	"activation_node", "activation_edge", "activation_config",
	"audit_log", "decision_ticket", "activation_trace", "activation_cooccurrence",
	"schema_migrations", "search_event", "search_feedback",
	"knowledge_conflict", "knowledge_classification", "wiki_change_event",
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

	for _, t := range tables {
		if err := copyTable(ctx, src.DB, dst.DB, t); err != nil {
			fmt.Fprintf(os.Stderr, "copy %s: %v\n", t, err)
			os.Exit(1)
		}
		srcN, _ := countRows(ctx, src.DB, t)
		dstN, _ := countRows(ctx, dst.DB, t)
		fmt.Printf("%s: %d -> %d\n", t, srcN, dstN)
	}
}

func countRows(ctx context.Context, db *sql.DB, table string) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n)
	return n, err
}

func copyTable(ctx context.Context, src, dst *sql.DB, table string) error {
	rows, err := src.QueryContext(ctx, "SELECT * FROM "+table)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",")
	insertSQL := "INSERT INTO " + table + " VALUES (" + placeholders + ")"
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		if _, err := dst.ExecContext(ctx, insertSQL, vals...); err != nil {
			return err
		}
	}
	return rows.Err()
}
