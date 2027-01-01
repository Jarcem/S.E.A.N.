// Package store implements SEAN's portable SQL persistence layer.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

//go:embed schema.sql
var schemaSQL string

// Store is a SQL database handle. SQL is written with ? placeholders and is
// rebound for PostgreSQL at the boundary.
type Store struct {
	DB      *sql.DB
	Backend string
}

func Open(ctx context.Context, cfg config.Config) (*Store, error) {
	switch cfg.DBBackend {
	case "sqlite":
		if err := os.MkdirAll(filepath.Dir(cfg.SQLitePath), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite directory: %w", err)
		}
		db, err := sql.Open("sqlite", cfg.SQLitePath)
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}
		// A single writer connection keeps SQLite PRAGMA settings reliable.
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;"); err != nil {
			db.Close()
			return nil, fmt.Errorf("configure sqlite: %w", err)
		}
		s := &Store{DB: db, Backend: "sqlite"}
		if err := s.Migrate(ctx); err != nil {
			db.Close()
			return nil, err
		}
		if err := db.PingContext(ctx); err != nil {
			db.Close()
			return nil, fmt.Errorf("ping sqlite: %w", err)
		}
		return s, nil
	case "postgres":
		if cfg.PostgresDSN == "" {
			return nil, errors.New("POSTGRES_DSN is required when DB_BACKEND=postgres")
		}
		db, err := sql.Open("pgx", cfg.PostgresDSN)
		if err != nil {
			return nil, fmt.Errorf("open postgres: %w", err)
		}
		s := &Store{DB: db, Backend: "postgres"}
		if err := db.PingContext(ctx); err != nil {
			db.Close()
			return nil, fmt.Errorf("ping postgres: %w", err)
		}
		if err := s.Migrate(ctx); err != nil {
			db.Close()
			return nil, err
		}
		return s, nil
	default:
		return nil, fmt.Errorf("unsupported DB_BACKEND %q", cfg.DBBackend)
	}
}

func (s *Store) Close() error { return s.DB.Close() }

// q converts ? placeholders to PostgreSQL positional parameters.
func (s *Store) q(query string) string {
	return qForBackend(s.Backend, query)
}

// qForBackend converts ? placeholders to PostgreSQL positional parameters for
// callers that execute inside an explicit transaction and only know the
// backend name.
func qForBackend(backend, query string) string {
	if backend != "postgres" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 8)
	arg := 1
	for _, r := range query {
		if r == '?' {
			fmt.Fprintf(&b, "$%d", arg)
			arg++
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *Store) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.DB.ExecContext(ctx, s.q(query), args...)
}

func (s *Store) query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.DB.QueryContext(ctx, s.q(query), args...)
}

func (s *Store) queryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return s.DB.QueryRowContext(ctx, s.q(query), args...)
}

func (s *Store) Migrate(ctx context.Context) error {
	ddl := rewriteDDL(s.Backend, schemaSQL)
	// Indexes may reference columns that were added later and are backfilled by
	// applyDataMigrations, so create tables first, run column migrations, then
	// create indexes. This keeps upgrades from older databases working.
	var indexStmts []string
	for _, stmt := range strings.Split(ddl, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		up := strings.ToUpper(stmt)
		if strings.HasPrefix(up, "CREATE INDEX") || strings.HasPrefix(up, "CREATE UNIQUE INDEX") {
			indexStmts = append(indexStmts, stmt)
			continue
		}
		if _, err := s.exec(ctx, stmt); err != nil {
			return fmt.Errorf("migrate (%s): %w", firstLine(stmt), err)
		}
	}
	if _, err := s.exec(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?) ON CONFLICT(version) DO NOTHING", "1", domain.Now()); err != nil {
		return fmt.Errorf("record schema version: %w", err)
	}
	if err := s.applyDataMigrations(ctx); err != nil {
		return fmt.Errorf("data migrations: %w", err)
	}
	for _, stmt := range indexStmts {
		if _, err := s.exec(ctx, stmt); err != nil {
			return fmt.Errorf("migrate index (%s): %w", firstLine(stmt), err)
		}
	}
	if _, err := s.exec(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?) ON CONFLICT(version) DO NOTHING", "2", domain.Now()); err != nil {
		return fmt.Errorf("record schema version 2: %w", err)
	}
	if _, err := s.exec(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?) ON CONFLICT(version) DO NOTHING", "3", domain.Now()); err != nil {
		return fmt.Errorf("record schema version 3: %w", err)
	}
	if _, err := s.exec(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?) ON CONFLICT(version) DO NOTHING", "4", domain.Now()); err != nil {
		return fmt.Errorf("record schema version 4: %w", err)
	}
	if _, err := s.exec(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?) ON CONFLICT(version) DO NOTHING", "5", domain.Now()); err != nil {
		return fmt.Errorf("record schema version 5: %w", err)
	}
	if _, err := s.exec(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?) ON CONFLICT(version) DO NOTHING", "6", domain.Now()); err != nil {
		return fmt.Errorf("record schema version 6: %w", err)
	}
	return nil
}

// SchemaVersion returns the latest applied schema migration version, or "0"
// when none has been recorded yet.
func (s *Store) SchemaVersion(ctx context.Context) (string, error) {
	var v string
	err := s.queryRow(ctx, "SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1").Scan(&v)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return "0", nil
		}
		return "0", err
	}
	return v, nil
}

// rewriteDDL applies backend-specific DDL adjustments before execution.
func rewriteDDL(backend, ddl string) string {
	if backend == "postgres" {
		// The shared schema uses SQLite BLOB; PostgreSQL needs BYTEA.
		return strings.ReplaceAll(ddl, "BLOB", "BYTEA")
	}
	return ddl
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func nullStr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func prefixCols(alias, cols string) string {
	parts := strings.Split(cols, ",")
	for i := range parts {
		parts[i] = alias + "." + strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, ",")
}
