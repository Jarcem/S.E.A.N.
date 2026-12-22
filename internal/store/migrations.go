package store

import (
	"context"
	"database/sql"
	"fmt"
)

// hasColumn reports whether a table already has the given column.
func (s *Store) hasColumn(ctx context.Context, table, column string) (bool, error) {
	if s.Backend == "postgres" {
		var n int
		err := s.queryRow(ctx, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = ? AND column_name = ?", table, column).Scan(&n)
		return n > 0, err
	}
	rows, err := s.query(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ensureColumn adds a missing column to an existing table. CREATE TABLE IF NOT
// EXISTS cannot evolve an already-created table, so older SQLite databases
// need an explicit ALTER TABLE for columns added after their creation.
func (s *Store) ensureColumn(ctx context.Context, table, column, definition string) error {
	ok, err := s.hasColumn(ctx, table, column)
	if err != nil {
		return fmt.Errorf("inspect %s.%s: %w", table, column, err)
	}
	if ok {
		return nil
	}
	if _, err := s.exec(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+definition); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

// applyDataMigrations applies additive migrations to databases created by
// earlier builds. New databases get the same columns from schema.sql, so these
// checks are idempotent no-ops for fresh installations.
func (s *Store) applyDataMigrations(ctx context.Context) error {
	columns := []struct {
		table string
		name  string
		def   string
	}{
		{"knowledge", "owner", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge", "source_session_id", "TEXT NOT NULL DEFAULT ''"},
		{"knowledge", "observation_until", "TEXT"},
		{"activation_config", "trace_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"activation_trace", "path", "TEXT NOT NULL DEFAULT '[]'"},
		{"activation_trace", "duration_ms", "INTEGER NOT NULL DEFAULT 0"},
		{"activation_trace", "weight_version", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, c := range columns {
		if err := s.ensureColumn(ctx, c.table, c.name, c.def); err != nil {
			return err
		}
	}
	return nil
}
