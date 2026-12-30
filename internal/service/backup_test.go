package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"

	_ "modernc.org/sqlite"
)

var testBackupNameRE = regexp.MustCompile(`^sean-\d{8}T\d{6}Z\.db\.gz$`)

func saveOpsForBackupTest(t *testing.T, s *Service, keep, capMB int) {
	t.Helper()
	ops := DefaultOperationsConfig()
	ops.BackupKeep = keep
	ops.BackupMaxTotalMB = capMB
	if _, err := s.SaveOperationsConfig(context.Background(), ops, "test"); err != nil {
		t.Fatalf("save operations config keep=%d cap=%d: %v", keep, capMB, err)
	}
}

func writeBackupPlaceholder(t *testing.T, dir, name string, size int64) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if size > 0 {
		if err := f.Truncate(size); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func listDirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func requireExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func requireMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, stat err=%v", path, err)
	}
}

func backupAudits(t *testing.T, st *store.Store, action string) []domain.AuditEvent {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []domain.AuditEvent
	for _, e := range events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func auditDetailInt(t *testing.T, detail, key string) int64 {
	t.Helper()
	for _, field := range strings.Fields(detail) {
		if strings.HasPrefix(field, key+"=") {
			v, err := strconv.ParseInt(strings.TrimPrefix(field, key+"="), 10, 64)
			if err != nil {
				t.Fatalf("parse %s in %q: %v", key, detail, err)
			}
			return v
		}
	}
	t.Fatalf("detail %q missing %s", detail, key)
	return 0
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum)
}

func settingValueInSQLite(t *testing.T, dbPath, key string) (string, bool) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	defer db.Close()
	var value string
	err = db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		t.Fatalf("query setting %s in %s: %v", key, dbPath, err)
	}
	return value, true
}

// TestRunBackupCompressedSuccessAndAudit covers the unified entry point: gzip
// output with canonical name, backup_last_success_at update, and audit detail
// with original/compressed sizes, sha256 and duration.
func TestRunBackupCompressedSuccessAndAudit(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	saveOpsForBackupTest(t, s, 5, 0)

	path, err := s.RunBackup(ctx, "key:manual")
	if err != nil {
		t.Fatal(err)
	}
	if !testBackupNameRE.MatchString(filepath.Base(path)) {
		t.Fatalf("backup name %q does not match sean-YYYYMMDDTHHMMSSZ.db.gz", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("backup is not a valid gzip file: %v", err)
	}
	snapshot, err := readAllAndClose(zr)
	if err != nil {
		t.Fatalf("decompress backup: %v", err)
	}
	if !bytes.HasPrefix(snapshot, []byte("SQLite format 3\x00")) {
		t.Fatalf("decompressed backup does not start with SQLite header")
	}

	rawSuccess, ok, err := st.GetSetting(ctx, "backup_last_success_at")
	if err != nil || !ok {
		t.Fatalf("backup_last_success_at not recorded: ok=%v err=%v", ok, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, rawSuccess); err != nil {
		t.Fatalf("backup_last_success_at %q is not RFC3339Nano: %v", rawSuccess, err)
	}

	audits := backupAudits(t, st, "backup")
	if len(audits) != 1 {
		t.Fatalf("backup audits = %d, want 1", len(audits))
	}
	a := audits[0]
	if a.Actor != "key:manual" || a.ResourceID != path || a.Decision != "allow" {
		t.Fatalf("unexpected backup audit: %+v", a)
	}
	wantSum := sha256HexBytes(raw)
	if !strings.Contains(a.Detail, "sha256="+wantSum) {
		t.Fatalf("audit detail %q missing sha256 %s", a.Detail, wantSum)
	}
	orig := auditDetailInt(t, a.Detail, "original_bytes")
	comp := auditDetailInt(t, a.Detail, "compressed_bytes")
	dur := auditDetailInt(t, a.Detail, "duration_ms")
	if orig <= 0 || comp != int64(len(raw)) || dur < 0 {
		t.Fatalf("audit sizes/duration unexpected: %q (file len=%d)", a.Detail, len(raw))
	}
}

func readAllAndClose(zr *gzip.Reader) ([]byte, error) {
	data, err := ioReadAll(zr)
	closeErr := zr.Close()
	if err != nil {
		return nil, err
	}
	return data, closeErr
}

func ioReadAll(r interface{ Read([]byte) (int, error) }) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(r)
	return buf.Bytes(), err
}

// TestBackupMutexManualScheduledAndLegacy verifies the service-level try-lock:
// RunBackup, RunScheduledBackup and the legacy BackupSQLite wrapper all return
// ErrBackupInProgress immediately (without blocking or writing a file).
func TestBackupMutexManualScheduledAndLegacy(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	backupsDir := filepath.Join(s.Cfg.DataDir, "backups")

	s.backupMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.backupMu.Unlock()
		}
	}()
	calls := []struct {
		name string
		call func() (string, error)
	}{
		{"manual", func() (string, error) { return s.RunBackup(ctx, "key:manual") }},
		{"scheduled", func() (string, error) { return s.RunScheduledBackup(ctx) }},
		{"legacy", func() (string, error) { return s.BackupSQLite(ctx) }},
	}
	for _, tc := range calls {
		done := make(chan error, 1)
		go func(call func() (string, error)) {
			_, err := call()
			done <- err
		}(tc.call)
		select {
		case err := <-done:
			if !errors.Is(err, ErrBackupInProgress) {
				t.Fatalf("%s: err=%v, want ErrBackupInProgress", tc.name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: RunBackup blocked instead of returning ErrBackupInProgress", tc.name)
		}
	}
	if entries, err := os.ReadDir(backupsDir); err == nil && len(entries) != 0 {
		t.Fatalf("backups created while lock held: %v", entries)
	}
	if _, ok, _ := st.GetSetting(ctx, "backup_last_success_at"); ok {
		t.Fatal("backup_last_success_at set by rejected backup")
	}
	locked = false
	s.backupMu.Unlock()

	// After releasing the lock the same entry point succeeds.
	if _, err := s.RunScheduledBackup(ctx); err != nil {
		t.Fatalf("RunScheduledBackup after unlock: %v", err)
	}
}

// TestRunBackupUpdatesSuccessAndPrunes covers the manual path: a successful
// manual backup records backup_last_success_at and prunes older archives to the
// configured keep count, including mixed .db/.db.gz files.
func TestRunBackupUpdatesSuccessAndPrunes(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	saveOpsForBackupTest(t, s, 2, 0)
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	writeBackupPlaceholder(t, dir, "sean-20200101T000000Z.db", 4)
	writeBackupPlaceholder(t, dir, "sean-20200102T000000Z.db.gz", 4)

	path, err := s.RunBackup(ctx, "key:manual")
	if err != nil {
		t.Fatal(err)
	}
	requireExists(t, path)
	requireMissing(t, filepath.Join(dir, "sean-20200101T000000Z.db"))
	// keep=2: the new backup plus the newest old archive remain.
	requireExists(t, filepath.Join(dir, "sean-20200102T000000Z.db.gz"))
	requireExists(t, filepath.Join(dir, filepath.Base(path)))
	if _, ok, _ := st.GetSetting(ctx, "backup_last_success_at"); !ok {
		t.Fatal("manual backup did not update backup_last_success_at")
	}
	prunes := backupAudits(t, st, "backup_prune")
	if len(prunes) != 1 {
		t.Fatalf("backup_prune audits = %d, want 1", len(prunes))
	}
	if !strings.Contains(prunes[0].Detail, "trigger=count") || !strings.Contains(prunes[0].Detail, "keep=2") {
		t.Fatalf("unexpected prune audit detail: %q", prunes[0].Detail)
	}
}

// TestPruneBackupsMixedFormatsAndCount uses runtime config keep=3 and verifies
// timestamp ordering across old .db and new .db.gz, including non-matching
// files/directories left untouched.
func TestPruneBackupsMixedFormatsAndCount(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	saveOpsForBackupTest(t, s, 3, 0)
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	writeBackupPlaceholder(t, dir, "sean-20260101T000000Z.db", 8)
	writeBackupPlaceholder(t, dir, "sean-20260102T000000Z.db.gz", 8)
	writeBackupPlaceholder(t, dir, "sean-20260103T000000Z.db", 8)
	writeBackupPlaceholder(t, dir, "sean-20260104T000000Z.db.gz", 8)
	writeBackupPlaceholder(t, dir, "sean-20260105T000000Z.db.gz", 8)
	// Files and directories the pruner must never touch.
	writeBackupPlaceholder(t, filepath.Join(dir, "pre-v1"), "sean-20200101T000000Z.db", 8)
	writeBackupPlaceholder(t, dir, "sean.exe.before-1", 8)
	writeBackupPlaceholder(t, dir, "sean.db.pre-restore-20260101T000000Z", 8)
	writeBackupPlaceholder(t, dir, "sean-20260101T000000Z.db.bak", 8)
	writeBackupPlaceholder(t, dir, "lancedb.old.1", 8)
	writeBackupPlaceholder(t, dir, "notes.txt", 8)
	writeBackupPlaceholder(t, dir, "sean-notatimestamp.db", 8)
	// A directory matching the backup name pattern is skipped as well.
	if err := os.Mkdir(filepath.Join(dir, "sean-20260106T000000Z.db.gz"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	requireMissing(t, filepath.Join(dir, "sean-20260101T000000Z.db"))
	requireMissing(t, filepath.Join(dir, "sean-20260102T000000Z.db.gz"))
	requireExists(t, filepath.Join(dir, "sean-20260103T000000Z.db"))
	requireExists(t, filepath.Join(dir, "sean-20260104T000000Z.db.gz"))
	requireExists(t, filepath.Join(dir, "sean-20260105T000000Z.db.gz"))
	for _, keep := range []string{
		"pre-v1/sean-20200101T000000Z.db", "sean.exe.before-1",
		"sean.db.pre-restore-20260101T000000Z", "sean-20260101T000000Z.db.bak",
		"lancedb.old.1", "notes.txt", "sean-notatimestamp.db", "sean-20260106T000000Z.db.gz",
	} {
		requireExists(t, filepath.Join(dir, keep))
	}
	prunes := backupAudits(t, st, "backup_prune")
	if len(prunes) != 1 {
		t.Fatalf("backup_prune audits = %d, want 1", len(prunes))
	}
	p := prunes[0]
	if p.Actor != "key:cfg" {
		t.Fatalf("prune audit actor = %q, want key:cfg", p.Actor)
	}
	for _, want := range []string{
		"deleted=sean-20260101T000000Z.db,sean-20260102T000000Z.db.gz",
		"trigger=count", "keep=3", "max_total_mb=0", "removed=2", "remaining_count=3",
	} {
		if !strings.Contains(p.Detail, want) {
			t.Fatalf("prune audit detail %q missing %q", p.Detail, want)
		}
	}

	// A second pass is a no-op and writes no extra prune audit.
	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	if got := len(backupAudits(t, st, "backup_prune")); got != 1 {
		t.Fatalf("backup_prune audits after no-op prune = %d, want 1", got)
	}
}

// TestPruneBackupsSizeCap verifies backup_max_total_mb is read at runtime and
// deletes oldest archives until total bytes fit under the cap.
func TestPruneBackupsSizeCap(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	saveOpsForBackupTest(t, s, 10, 64)
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	const fortyMB = int64(40 * 1024 * 1024)
	writeBackupPlaceholder(t, dir, "sean-20260101T000000Z.db.gz", fortyMB)
	writeBackupPlaceholder(t, dir, "sean-20260102T000000Z.db.gz", fortyMB)
	writeBackupPlaceholder(t, dir, "sean-20260103T000000Z.db.gz", fortyMB)

	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	requireMissing(t, filepath.Join(dir, "sean-20260101T000000Z.db.gz"))
	requireMissing(t, filepath.Join(dir, "sean-20260102T000000Z.db.gz"))
	requireExists(t, filepath.Join(dir, "sean-20260103T000000Z.db.gz"))
	prunes := backupAudits(t, st, "backup_prune")
	if len(prunes) != 1 {
		t.Fatalf("backup_prune audits = %d, want 1", len(prunes))
	}
	for _, want := range []string{"trigger=size", "keep=10", "max_total_mb=64", "removed=2", "remaining_count=1", fmt.Sprintf("remaining_bytes=%d", fortyMB)} {
		if !strings.Contains(prunes[0].Detail, want) {
			t.Fatalf("prune audit detail %q missing %q", prunes[0].Detail, want)
		}
	}
}

// TestPruneBackupsKeepsNewestEvenOverCap covers count+size triggering together
// and the invariant that the newest backup is never deleted, even when a single
// archive exceeds the cap.
func TestPruneBackupsKeepsNewestEvenOverCap(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	saveOpsForBackupTest(t, s, 1, 64)
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	const fortyMB = int64(40 * 1024 * 1024)
	writeBackupPlaceholder(t, dir, "sean-20260101T000000Z.db.gz", fortyMB)
	writeBackupPlaceholder(t, dir, "sean-20260102T000000Z.db.gz", fortyMB)
	writeBackupPlaceholder(t, dir, "sean-20260103T000000Z.db.gz", fortyMB)

	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	requireMissing(t, filepath.Join(dir, "sean-20260101T000000Z.db.gz"))
	requireMissing(t, filepath.Join(dir, "sean-20260102T000000Z.db.gz"))
	requireExists(t, filepath.Join(dir, "sean-20260103T000000Z.db.gz"))
	prunes := backupAudits(t, st, "backup_prune")
	if len(prunes) != 1 {
		t.Fatalf("backup_prune audits = %d, want 1", len(prunes))
	}
	for _, want := range []string{"trigger=count,size", "keep=1", "max_total_mb=64"} {
		if !strings.Contains(prunes[0].Detail, want) {
			t.Fatalf("prune audit detail %q missing %q", prunes[0].Detail, want)
		}
	}

	// Newest archive alone is 100MB > 64MB cap: keep=1 and the newest-file
	// invariant mean it must survive with no new deletion/audit.
	writeBackupPlaceholder(t, dir, "sean-20260104T000000Z.db.gz", 100*1024*1024)
	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	requireMissing(t, filepath.Join(dir, "sean-20260103T000000Z.db.gz"))
	requireExists(t, filepath.Join(dir, "sean-20260104T000000Z.db.gz"))
}

// TestPruneBackupsZeroCapUnlimited verifies backup_max_total_mb=0 disables the
// size bound (only keep count applies).
func TestPruneBackupsZeroCapUnlimited(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	saveOpsForBackupTest(t, s, 10, 0)
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	for i := 1; i <= 5; i++ {
		writeBackupPlaceholder(t, dir, fmt.Sprintf("sean-2026010%dT000000Z.db.gz", i), 10*1024*1024)
	}
	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		requireExists(t, filepath.Join(dir, fmt.Sprintf("sean-2026010%dT000000Z.db.gz", i)))
	}
	if got := len(backupAudits(t, st, "backup_prune")); got != 0 {
		t.Fatalf("backup_prune audits = %d, want 0 when nothing deleted", got)
	}
}

// TestPruneBackupsReadsRuntimeConfig verifies changes to OperationsConfig are
// honored on the next prune call (no hard-coded keep/cap).
func TestPruneBackupsReadsRuntimeConfig(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	saveOpsForBackupTest(t, s, 4, 0)
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	for i := 1; i <= 3; i++ {
		writeBackupPlaceholder(t, dir, fmt.Sprintf("sean-2026010%dT000000Z.db.gz", i), 8)
	}
	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		requireExists(t, filepath.Join(dir, fmt.Sprintf("sean-2026010%dT000000Z.db.gz", i)))
	}
	// Lower keep to 2 (SaveOperationsConfig may itself prune once lead wiring
	// lands), add a fourth archive, then prune explicitly: newest two remain.
	saveOpsForBackupTest(t, s, 2, 0)
	writeBackupPlaceholder(t, dir, "sean-20260104T000000Z.db.gz", 8)
	if err := s.PruneBackups(ctx, "key:cfg"); err != nil {
		t.Fatal(err)
	}
	requireExists(t, filepath.Join(dir, "sean-20260103T000000Z.db.gz"))
	requireExists(t, filepath.Join(dir, "sean-20260104T000000Z.db.gz"))
	requireMissing(t, filepath.Join(dir, "sean-20260101T000000Z.db.gz"))
	requireMissing(t, filepath.Join(dir, "sean-20260102T000000Z.db.gz"))
}

// prepareRestoreService creates a service with a backup and a post-backup
// marker, then closes the store so RestoreBackup can act on a stopped DB.
func prepareRestoreService(t *testing.T) (cfg config.Config, backupPath, dbPath string) {
	t.Helper()
	ctx := context.Background()
	s, st, _ := testService(t)
	if err := st.SetSetting(ctx, "restore_anchor", "before-backup"); err != nil {
		t.Fatal(err)
	}
	var err error
	backupPath, err = s.RunBackup(ctx, "key:test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "restore_marker", "after-backup"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return s.Cfg, backupPath, s.Cfg.SQLitePath
}

// TestRestoreBackupGzipRoundTrip restores a .db.gz backup: current DB gets a
// pre-restore anchor containing post-backup data, WAL/SHM are cleaned, and the
// restored DB has backup-time data.
func TestRestoreBackupGzipRoundTrip(t *testing.T) {
	ctx := context.Background()
	cfg, backupPath, dbPath := prepareRestoreService(t)

	preRestore, err := RestoreBackup(ctx, cfg, backupPath)
	if err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if preRestore == "" {
		t.Fatal("expected a pre-restore anchor path")
	}
	if filepath.Dir(preRestore) != filepath.Dir(dbPath) {
		t.Fatalf("pre-restore path %s not beside db %s", preRestore, dbPath)
	}
	if !strings.HasPrefix(filepath.Base(preRestore), "sean.db.pre-restore-") {
		t.Fatalf("pre-restore name %q lacks sean.db.pre-restore- prefix", filepath.Base(preRestore))
	}
	requireExists(t, preRestore)
	requireExists(t, backupPath)
	for _, suffix := range []string{"-wal", "-shm"} {
		requireMissing(t, dbPath+suffix)
	}

	if v, ok := settingValueInSQLite(t, preRestore, "restore_marker"); !ok || v != "after-backup" {
		t.Fatalf("pre-restore anchor marker = %q ok=%v, want after-backup", v, ok)
	}
	if v, ok := settingValueInSQLite(t, preRestore, "restore_anchor"); !ok || v != "before-backup" {
		t.Fatalf("pre-restore anchor missing restore_anchor: %q ok=%v", v, ok)
	}
	if _, ok := settingValueInSQLite(t, dbPath, "restore_marker"); ok {
		t.Fatal("restored database still contains post-backup marker")
	}
	if v, ok := settingValueInSQLite(t, dbPath, "restore_anchor"); !ok || v != "before-backup" {
		t.Fatalf("restored database missing backup-time anchor: %q ok=%v", v, ok)
	}
}

// TestRestoreBackupPlainDBKeepsOldDBCompatibility restores a legacy .db backup.
func TestRestoreBackupPlainDBKeepsOldDBCompatibility(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	if err := st.SetSetting(ctx, "restore_anchor", "before-backup"); err != nil {
		t.Fatal(err)
	}
	plainPath := filepath.Join(t.TempDir(), "sean-20260101T000000Z.db")
	if err := s.St.BackupSQLite(ctx, plainPath); err != nil {
		t.Fatalf("plain BackupSQLite: %v", err)
	}
	if err := st.SetSetting(ctx, "restore_marker", "after-backup"); err != nil {
		t.Fatal(err)
	}
	cfg := s.Cfg
	dbPath := cfg.SQLitePath
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	preRestore, err := RestoreBackup(ctx, cfg, plainPath)
	if err != nil {
		t.Fatalf("RestoreBackup(.db): %v", err)
	}
	if preRestore == "" {
		t.Fatal("expected pre-restore anchor for existing DB")
	}
	if _, ok := settingValueInSQLite(t, dbPath, "restore_marker"); ok {
		t.Fatal("restored legacy backup still contains post-backup marker")
	}
	if v, ok := settingValueInSQLite(t, dbPath, "restore_anchor"); !ok || v != "before-backup" {
		t.Fatalf("restored legacy backup missing anchor: %q ok=%v", v, ok)
	}
	if v, ok := settingValueInSQLite(t, preRestore, "restore_marker"); !ok || v != "after-backup" {
		t.Fatalf("pre-restore anchor missing marker: %q ok=%v", v, ok)
	}
}

// TestRestoreBackupRejectsInvalidInputsWithoutTouchingCurrentDB covers bad
// gzip, truncated gzip, CRC-corrupt gzip, non-SQLite gzip payload and corrupt
// plain .db. Every failure must leave the current database byte-identical.
func TestRestoreBackupRejectsInvalidInputsWithoutTouchingCurrentDB(t *testing.T) {
	ctx := context.Background()
	cfg, validGz, dbPath := prepareRestoreService(t)
	validBytes, err := os.ReadFile(validGz)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeSum := sha256HexBytes(before)

	badDir := t.TempDir()
	writeFile := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(badDir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	crcCorrupt := append([]byte(nil), validBytes...)
	crcCorrupt[len(crcCorrupt)-6] ^= 0xff // corrupt gzip CRC trailer
	truncated := append([]byte(nil), validBytes[:len(validBytes)-8]...)
	trailingGarbage := append(append([]byte(nil), validBytes...), []byte("trailing-garbage")...)
	var nonSQLite bytes.Buffer
	gz := gzip.NewWriter(&nonSQLite)
	_, _ = gz.Write([]byte("this is not a sqlite database at all"))
	_ = gz.Close()
	plainCorruptGz := gzipBytesOf(t, []byte("not a sqlite file"))
	cases := []struct {
		name string
		path string
	}{
		{"bad gzip header", writeFile("bad-header.db.gz", []byte("definitely not gzip"))},
		{"truncated gzip", writeFile("truncated.db.gz", truncated)},
		{"crc corrupt gzip", writeFile("crc.db.gz", crcCorrupt)},
		{"trailing garbage gzip", writeFile("trailing.db.gz", trailingGarbage)},
		{"gzip of non-sqlite", writeFile("non-sqlite.db.gz", plainCorruptGz)},
		{"plain .db of non-sqlite", writeFile("non-sqlite.db", []byte("not a sqlite file"))},
		{"empty .db", writeFile("empty.db", nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pre, err := RestoreBackup(ctx, cfg, tc.path)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if pre != "" {
				t.Fatalf("pre-restore path %q returned on failed restore", pre)
			}
			after, readErr := os.ReadFile(dbPath)
			if readErr != nil {
				t.Fatalf("current database unreadable after failed restore: %v", readErr)
			}
			if got := sha256HexBytes(after); got != beforeSum {
				t.Fatalf("current database bytes changed on failed restore (%s)", tc.name)
			}
		})
	}
	if v, ok := settingValueInSQLite(t, dbPath, "restore_marker"); !ok || v != "after-backup" {
		t.Fatalf("current database lost marker after failed restores: %q ok=%v", v, ok)
	}
	requireMissing(t, dbPath+"-wal")
	requireMissing(t, dbPath+"-shm")
	preMatches, _ := filepath.Glob(dbPath + ".pre-restore-*")
	if len(preMatches) != 0 {
		t.Fatalf("failed restores left pre-restore anchors: %v", preMatches)
	}
	stageMatches, _ := filepath.Glob(filepath.Join(filepath.Dir(dbPath), ".sean-restore-*"))
	if len(stageMatches) != 0 {
		t.Fatalf("failed restores left staging files: %v", stageMatches)
	}
}

func gzipBytesOf(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestRestoreBackupRejectsNonSQLiteBackend verifies postgres is rejected with a
// clear error.
func TestRestoreBackupRejectsNonSQLiteBackend(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		DataDir:     dir,
		DBBackend:   "postgres",
		SQLitePath:  filepath.Join(dir, "sean.db"),
		PostgresDSN: "postgres://user:pass@127.0.0.1:5432/sean?sslmode=disable",
	}
	_, err := RestoreBackup(context.Background(), cfg, filepath.Join(dir, "sean-backup.db.gz"))
	if err == nil {
		t.Fatal("expected error for postgres backend")
	}
	if !strings.Contains(err.Error(), "sqlite") || !strings.Contains(err.Error(), "postgres") {
		t.Fatalf("error %q should clearly mention sqlite and postgres", err)
	}
}

// TestRestoreBackupCreatesDatabaseWhenMissing verifies preRestorePath is empty
// and the DB is created when there was no current database.
func TestRestoreBackupCreatesDatabaseWhenMissing(t *testing.T) {
	ctx := context.Background()
	cfg, backupPath, dbPath := prepareRestoreService(t)
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	preRestore, err := RestoreBackup(ctx, cfg, backupPath)
	if err != nil {
		t.Fatalf("RestoreBackup without current DB: %v", err)
	}
	if preRestore != "" {
		t.Fatalf("preRestorePath = %q, want empty when current DB did not exist", preRestore)
	}
	requireExists(t, dbPath)
	if v, ok := settingValueInSQLite(t, dbPath, "restore_anchor"); !ok || v != "before-backup" {
		t.Fatalf("restored database missing anchor: %q ok=%v", v, ok)
	}
}

// TestRestoreBackupRemovesStaleSidecarsAndUniqueAnchors verifies stale WAL/SHM
// sidecars are removed and repeated restores produce distinct pre-restore
// anchors.
func TestRestoreBackupRemovesStaleSidecarsAndUniqueAnchors(t *testing.T) {
	ctx := context.Background()
	cfg, backupPath, dbPath := prepareRestoreService(t)
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.WriteFile(dbPath+suffix, []byte("stale "+suffix), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pre1, err := RestoreBackup(ctx, cfg, backupPath)
	if err != nil {
		t.Fatalf("first RestoreBackup with stale sidecars: %v", err)
	}
	if pre1 == "" {
		t.Fatal("expected first pre-restore anchor")
	}
	requireExists(t, pre1)
	for _, suffix := range []string{"-wal", "-shm"} {
		requireMissing(t, dbPath+suffix)
	}
	pre2, err := RestoreBackup(ctx, cfg, backupPath)
	if err != nil {
		t.Fatalf("second RestoreBackup: %v", err)
	}
	if pre2 == "" || pre2 == pre1 {
		t.Fatalf("pre-restore anchors must be unique: first=%q second=%q", pre1, pre2)
	}
	requireExists(t, pre1)
	requireExists(t, pre2)
}
