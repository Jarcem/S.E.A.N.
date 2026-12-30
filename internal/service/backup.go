package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
)

// ErrBackupInProgress is returned when another backup or prune operation is
// already running. The admin API maps it to HTTP 409.
var ErrBackupInProgress = errors.New("backup already in progress")

const backupTimestampLayout = "20060102T150405Z"

// backupFileNameRE matches only managed backup archives. pre-v* directories,
// upgrade anchors and ad-hoc files must never be touched by the pruner.
var backupFileNameRE = regexp.MustCompile(`^sean-\d{8}T\d{6}Z\.db(\.gz)?$`)

// RunBackup is the single entry point for manual and scheduled SQLite backups.
// A service-level try-lock makes manual and scheduled runs mutually exclusive
// and returns ErrBackupInProgress when another run is active. On success it
// writes a compressed .db.gz snapshot, records backup_last_success_at and an
// audit event (original size, compressed size, sha256, duration), then prunes
// older backups according to the current OperationsConfig (R-12).
func (s *Service) RunBackup(ctx context.Context, actor string) (string, error) {
	if !s.backupMu.TryLock() {
		return "", ErrBackupInProgress
	}
	defer s.backupMu.Unlock()
	return s.runBackupLocked(ctx, actor)
}

// RunScheduledBackup is the scheduler entry point. It uses the same unified
// path as manual backups so cadence and manual runs are mutually exclusive and
// share success bookkeeping and pruning (R-12).
func (s *Service) RunScheduledBackup(ctx context.Context) (string, error) {
	return s.RunBackup(ctx, "system")
}

func (s *Service) runBackupLocked(ctx context.Context, actor string) (string, error) {
	if s.St == nil || s.St.Backend != "sqlite" {
		return "", errors.New("backup only supports the sqlite backend")
	}
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dest, err := nextBackupPath(ctx, dir)
	if err != nil {
		return "", err
	}
	started := time.Now()
	info, err := s.St.BackupSQLiteGzip(ctx, dest)
	if err != nil {
		return "", err
	}
	elapsed := time.Since(started)
	detail := fmt.Sprintf("format=gzip original_bytes=%d compressed_bytes=%d sha256=%s duration_ms=%d",
		info.OriginalBytes, info.CompressedBytes, info.SHA256, elapsed.Milliseconds())
	_ = s.audit(ctx, actor, "backup", "database", dest, "", "allow", detail)
	if err := s.St.SetSetting(ctx, "backup_last_success_at", domain.Now()); err != nil {
		return dest, err
	}
	if err := s.pruneBackups(ctx, actor); err != nil {
		return dest, err
	}
	return dest, nil
}

// nextBackupPath picks the canonical sean-YYYYMMDDTHHMMSSZ.db.gz name. If a
// backup already exists for the current second it waits for the next timestamp
// tick instead of overwriting that archive.
func nextBackupPath(ctx context.Context, dir string) (string, error) {
	for {
		name := "sean-" + time.Now().UTC().Format(backupTimestampLayout) + ".db.gz"
		path := filepath.Join(dir, name)
		_, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// PruneBackups applies the configured backup retention policy to
// <DataDir>/backups. Keep count and total-size cap are read at runtime from
// OperationsConfig (backup_keep, backup_max_total_mb; 0 means unlimited). It
// serialises with RunBackup so a config-save prune cannot race a backup in
// progress. Only files matching backupFileNameRE are considered, and the newest
// backup is always retained even if it alone exceeds the total-size cap.
func (s *Service) PruneBackups(ctx context.Context, actor string) error {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	return s.pruneBackups(ctx, actor)
}

type backupFile struct {
	name string
	path string
	size int64
	ts   string
}

func (s *Service) pruneBackups(ctx context.Context, actor string) error {
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	files := make([]backupFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !backupFileNameRE.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		ts := e.Name()[len("sean-") : len("sean-")+len(backupTimestampLayout)]
		files = append(files, backupFile{name: e.Name(), path: filepath.Join(dir, e.Name()), size: info.Size(), ts: ts})
	}
	if len(files) == 0 {
		return nil
	}
	// Timestamp order is the retention order; .db before .db.gz on ties so an
	// old uncompressed archive is removed before the compressed one.
	sort.Slice(files, func(i, j int) bool {
		if files[i].ts != files[j].ts {
			return files[i].ts < files[j].ts
		}
		return files[i].name < files[j].name
	})

	ops, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		return fmt.Errorf("load operations config for backup prune: %w", err)
	}
	keep := ops.BackupKeep
	if keep < 1 {
		// Valid config always has keep >= 1. If a corrupted stored config slips
		// through, still never delete the newest backup.
		keep = 1
	}
	capBytes := int64(0)
	if ops.BackupMaxTotalMB > 0 {
		capBytes = int64(ops.BackupMaxTotalMB) * 1024 * 1024
	}
	total := int64(0)
	for _, f := range files {
		total += f.size
	}
	remaining := len(files)
	countTriggered, sizeTriggered := false, false
	var deleted []string
	var freed int64
	var removeErr error
	// Never consider files[len(files)-1]: the newest backup stays even when it
	// alone exceeds backup_max_total_mb.
	for i := 0; i < len(files)-1; i++ {
		overCount := remaining > keep
		overSize := capBytes > 0 && total > capBytes
		if !overCount && !overSize {
			break
		}
		if overCount {
			countTriggered = true
		}
		if overSize {
			sizeTriggered = true
		}
		f := files[i]
		if err := os.Remove(f.path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				remaining--
				total -= f.size
				continue
			}
			removeErr = err
			break
		}
		deleted = append(deleted, f.name)
		freed += f.size
		remaining--
		total -= f.size
	}
	if len(deleted) > 0 {
		triggers := make([]string, 0, 2)
		if countTriggered {
			triggers = append(triggers, "count")
		}
		if sizeTriggered {
			triggers = append(triggers, "size")
		}
		detail := fmt.Sprintf("deleted=%s trigger=%s keep=%d max_total_mb=%d removed=%d freed_bytes=%d remaining_count=%d remaining_bytes=%d",
			strings.Join(deleted, ","), strings.Join(triggers, ","), keep, ops.BackupMaxTotalMB, len(deleted), freed, remaining, total)
		_ = s.audit(ctx, actor, "backup_prune", "backup", dir, "", "allow", detail)
	}
	if removeErr != nil {
		return fmt.Errorf("prune backup files: %w", removeErr)
	}
	return nil
}
