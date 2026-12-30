package service

import (
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Jarcem/SEAN/internal/config"
)

// RestoreBackup restores a SQLite backup (plain .db or gzip-compressed .db.gz)
// over the configured SQLite database while the service is stopped.
//
// It validates the archive before touching the current database: gzip streams
// must decompress cleanly with a valid CRC and trailer, and the decompressed
// SQLite file must pass a header check plus PRAGMA quick_check. When the
// current database exists it is first saved to <db>.pre-restore-<UTC> (a
// consistent SQLite snapshot when possible, otherwise a byte copy). The
// validated snapshot is then swapped in atomically and stale WAL/SHM/journal
// sidecars are removed. Any failure before the final swap leaves the current
// database untouched. The returned preRestorePath is empty when no current
// database existed. After a successful restore callers must rebuild the derived
// LanceDB index (sean maintenance index rebuild, plus --reembed when the
// restored vectors do not match the configured embedding model/dim).
func RestoreBackup(ctx context.Context, cfg config.Config, backupPath string) (preRestorePath string, err error) {
	backend := strings.ToLower(strings.TrimSpace(cfg.DBBackend))
	if backend == "" {
		backend = "sqlite"
	}
	if backend != "sqlite" {
		return "", fmt.Errorf("backup restore only supports the sqlite backend, got %q", backend)
	}
	dbPath, err := sqliteDatabasePath(cfg)
	if err != nil {
		return "", err
	}
	backupPath = strings.TrimSpace(backupPath)
	if backupPath == "" {
		return "", errors.New("backup path is required")
	}
	backupAbs, err := filepath.Abs(backupPath)
	if err != nil {
		return "", fmt.Errorf("resolve backup path: %w", err)
	}
	backupInfo, err := os.Stat(backupAbs)
	if err != nil {
		return "", fmt.Errorf("stat backup %s: %w", backupAbs, err)
	}
	if backupInfo.IsDir() {
		return "", fmt.Errorf("backup path %s is a directory", backupAbs)
	}
	if !backupInfo.Mode().IsRegular() {
		return "", fmt.Errorf("backup path %s is not a regular file", backupAbs)
	}

	dbDir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return "", fmt.Errorf("create database directory: %w", err)
	}

	// Stage in the target directory so the final replace is an atomic rename on
	// the same filesystem.
	staging, err := os.CreateTemp(dbDir, ".sean-restore-*.db.tmp")
	if err != nil {
		return "", fmt.Errorf("create restore staging file: %w", err)
	}
	stagedPath := staging.Name()
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.Remove(stagedPath)
			removeSQLiteSidecars(stagedPath)
		}
	}()

	if err := decodeBackupToFile(backupAbs, staging); err != nil {
		_ = staging.Close()
		return "", err
	}
	if err := staging.Sync(); err != nil {
		_ = staging.Close()
		return "", fmt.Errorf("fsync restored database staging file: %w", err)
	}
	if err := staging.Close(); err != nil {
		return "", fmt.Errorf("close restored database staging file: %w", err)
	}
	mode := os.FileMode(0o644)
	if current, statErr := os.Stat(dbPath); statErr == nil && current.Mode().IsRegular() {
		mode = current.Mode().Perm()
	}
	if err := os.Chmod(stagedPath, mode); err != nil {
		return "", fmt.Errorf("set restored database permissions: %w", err)
	}

	if err := validateSQLiteBackup(ctx, stagedPath); err != nil {
		return "", fmt.Errorf("backup validation failed: %w", err)
	}
	// Opening the staged DB can create WAL/SHM sidecars for a WAL-mode header;
	// discard them so only the validated database file is moved into place.
	removeSQLiteSidecars(stagedPath)

	preRestorePath, err = savePreRestoreDB(ctx, dbPath)
	if err != nil {
		return "", err
	}

	if err := replaceSQLiteFile(stagedPath, dbPath); err != nil {
		return preRestorePath, fmt.Errorf("replace database: %w", err)
	}
	cleanupStaging = false
	// Remove the old database's sidecars only after the swap succeeds: a failed
	// swap must not lose committed WAL data from the current database.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecar := dbPath + suffix
		if err := os.Remove(sidecar); err != nil && !errors.Is(err, os.ErrNotExist) {
			return preRestorePath, fmt.Errorf("remove stale sqlite sidecar %s: %w", sidecar, err)
		}
	}
	if d, err := os.Open(dbDir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return preRestorePath, nil
}

func sqliteDatabasePath(cfg config.Config) (string, error) {
	p := strings.TrimSpace(cfg.SQLitePath)
	if p == "" {
		dataDir := strings.TrimSpace(cfg.DataDir)
		if dataDir == "" {
			return "", errors.New("sqlite database path is not configured (SQLitePath and DataDir are empty)")
		}
		p = filepath.Join(dataDir, "sean.db")
	} else if !filepath.IsAbs(p) && strings.TrimSpace(cfg.DataDir) != "" {
		p = filepath.Join(cfg.DataDir, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve sqlite database path: %w", err)
	}
	return abs, nil
}

// decodeBackupToFile streams the backup into dst, validating gzip CRC/trailer
// when the input is gzip-compressed. Any read error, truncation, checksum
// mismatch or trailing garbage is reported before dst can be used.
func decodeBackupToFile(backupPath string, dst *os.File) error {
	in, err := os.Open(backupPath)
	if err != nil {
		return fmt.Errorf("open backup %s: %w", backupPath, err)
	}
	defer in.Close()
	var magic [2]byte
	n, readErr := io.ReadFull(in, magic[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return fmt.Errorf("read backup %s: %w", backupPath, readErr)
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind backup %s: %w", backupPath, err)
	}
	isGzip := strings.HasSuffix(strings.ToLower(backupPath), ".gz") ||
		(n == 2 && magic[0] == 0x1f && magic[1] == 0x8b)
	if isGzip {
		zr, err := gzip.NewReader(in)
		if err != nil {
			return fmt.Errorf("backup %s is not a valid gzip file: %w", backupPath, err)
		}
		written, copyErr := io.Copy(dst, zr)
		closeErr := zr.Close()
		if copyErr != nil {
			return fmt.Errorf("decompress backup %s: %w", backupPath, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("decompress backup %s: %w", backupPath, closeErr)
		}
		if written == 0 {
			return fmt.Errorf("backup %s is empty", backupPath)
		}
		return nil
	}
	written, err := io.Copy(dst, in)
	if err != nil {
		return fmt.Errorf("read backup %s: %w", backupPath, err)
	}
	if written == 0 {
		return fmt.Errorf("backup %s is empty", backupPath)
	}
	return nil
}

// validateSQLiteBackup verifies that path is a real SQLite database and reports
// "ok" from PRAGMA quick_check.
func validateSQLiteBackup(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	var header [16]byte
	_, readErr := io.ReadFull(f, header[:])
	_ = f.Close()
	if readErr != nil {
		return fmt.Errorf("file is not a SQLite database: %w", readErr)
	}
	if string(header[:]) != "SQLite format 3\x00" {
		return errors.New("file is not a SQLite database (bad header)")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("open sqlite: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return fmt.Errorf("sqlite quick_check: %w", err)
	}
	defer rows.Close()
	var results []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("sqlite quick_check: %w", err)
		}
		results = append(results, line)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlite quick_check: %w", err)
	}
	if len(results) != 1 || strings.TrimSpace(results[0]) != "ok" {
		return fmt.Errorf("sqlite quick_check failed: %s", strings.Join(results, "; "))
	}
	return nil
}

// savePreRestoreDB writes a rollback anchor for the current database. It prefers
// a consistent VACUUM INTO snapshot (which includes committed WAL frames) and
// falls back to a byte copy if the current file is unreadable/corrupt, so the
// original bytes are still preserved for manual recovery. A missing current DB
// returns an empty path.
func savePreRestoreDB(ctx context.Context, dbPath string) (string, error) {
	info, err := os.Stat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("stat current database: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("current database path %s is a directory", dbPath)
	}
	dest := uniquePreRestorePath(dbPath)
	if err := vacuumIntoFile(ctx, dbPath, dest); err != nil {
		if copyErr := copyFileAtomic(dbPath, dest); copyErr != nil {
			return "", fmt.Errorf("save pre-restore copy of %s: %v (consistent sqlite snapshot failed: %w)", dbPath, copyErr, err)
		}
	}
	return dest, nil
}

func uniquePreRestorePath(dbPath string) string {
	base := dbPath + ".pre-restore-"
	ts := time.Now().UTC().Format(backupTimestampLayout)
	candidate := base + ts
	for i := 2; ; i++ {
		if _, err := os.Stat(candidate); err != nil {
			return candidate
		}
		candidate = fmt.Sprintf("%s%s-%d", base, ts, i)
	}
}

// vacuumIntoFile writes a consistent snapshot of src to dest via VACUUM INTO,
// staging through a temp file and renaming on success so dest is never partial.
func vacuumIntoFile(ctx context.Context, src, dest string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".sean-pre-restore-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Remove(tmpPath); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	db, err := sql.Open("sqlite", src)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		_ = db.Close()
		return err
	}
	escaped := strings.ReplaceAll(tmpPath, "'", "''")
	if _, err := db.ExecContext(ctx, "VACUUM INTO '"+escaped+"'"); err != nil {
		_ = db.Close()
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	if err := syncFile(tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	committed = true
	return nil
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func copyFileAtomic(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".sean-pre-restore-copy-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	committed = true
	return nil
}

// replaceSQLiteFile installs stagedPath at dbPath. On Unix os.Rename atomically
// replaces the destination. On platforms where rename cannot overwrite an
// existing file (Windows), it moves the current DB aside and restores it if the
// second rename fails.
func replaceSQLiteFile(stagedPath, dbPath string) error {
	renameErr := os.Rename(stagedPath, dbPath)
	if renameErr == nil {
		return nil
	}
	if _, statErr := os.Stat(dbPath); statErr != nil {
		return renameErr
	}
	swapPath := dbPath + fmt.Sprintf(".restore-swap-%d", time.Now().UnixNano())
	if err := os.Rename(dbPath, swapPath); err != nil {
		return fmt.Errorf("%v (move current database aside: %w)", renameErr, err)
	}
	if err := os.Rename(stagedPath, dbPath); err != nil {
		if rollbackErr := os.Rename(swapPath, dbPath); rollbackErr != nil {
			return fmt.Errorf("install restored database: %v; restore original database: %v", err, rollbackErr)
		}
		return fmt.Errorf("install restored database: %w", err)
	}
	_ = os.Remove(swapPath)
	return nil
}

func removeSQLiteSidecars(path string) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
}
