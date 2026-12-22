package service

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// RunScheduledBackup creates a SQLite snapshot, records the last success time,
// and prunes older backups down to the configured keep count (R-12).
func (s *Service) RunScheduledBackup(ctx context.Context) (string, error) {
	path, err := s.BackupSQLite(ctx)
	if err != nil {
		return "", err
	}
	if err := s.St.SetSetting(ctx, "backup_last_success_at", domain.Now()); err != nil {
		return path, err
	}
	cfg, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		cfg = DefaultOperationsConfig()
	}
	s.pruneBackups(cfg.BackupKeep)
	return path, nil
}

func (s *Service) pruneBackups(keep int) {
	if keep <= 0 {
		keep = 14
	}
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "sean-") || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		files = append(files, e.Name())
	}
	sort.Strings(files)
	for len(files) > keep {
		old := filepath.Join(dir, files[0])
		_ = os.Remove(old)
		files = files[1:]
	}
}
