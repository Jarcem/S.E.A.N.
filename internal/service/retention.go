package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// auditRetentionDays is the default audit_log retention window (R-05). It can
// be raised or lowered without changing the cleanup job shape.
const auditRetentionDays = 90

// DeleteKnowledge removes one knowledge item end-to-end (right to erasure): the
// search index is dropped, the knowledge row and its derived data are deleted,
// and an audit event records the erase.
func (s *Service) DeleteKnowledge(ctx context.Context, id, actor string) error {
	k, err := s.St.GetKnowledge(ctx, id)
	if err != nil {
		return err
	}
	if s.Search != nil {
		_ = s.Search.DeleteKnowledge(ctx, []string{id})
	}
	if err := s.St.DeleteKnowledgeByID(ctx, id); err != nil {
		return err
	}
	_ = s.audit(ctx, actor, "knowledge_delete", "knowledge", id, k.ACLPolicyID, "allow", "")
	return nil
}

// RunRetention prunes audit_log rows beyond the retention window. Other
// time-bound data (activation_trace) is already pruned opportunistically on
// write; turn_conclusion content is cleared at distillation time.
func (s *Service) RunRetention(ctx context.Context) (int64, error) {
	cutoff := time.Now().UTC().Add(-auditRetentionDays * 24 * time.Hour).Format(time.RFC3339)
	archiveDir := filepath.Join(s.Cfg.DataDir, "audit-archive")
	path, n, err := s.St.ArchiveAuditBefore(ctx, cutoff, archiveDir)
	if err != nil {
		return 0, err
	}
	_ = s.audit(ctx, "system", "retention_cleanup", "audit_log", "", "", "allow", "archived="+path)
	return n, nil
}

// ExpireKnowledge transitions active/provisional knowledge whose valid_to has
// passed into "expired" and removes it from the search index (R-16). It returns
// the number of items expired.
func (s *Service) ExpireKnowledge(ctx context.Context) (int, error) {
	due, err := s.St.ListExpiredDue(ctx, domain.Now())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, k := range due {
		if _, err := s.St.UpdateKnowledgeStatus(ctx, k.ID, "expired"); err != nil {
			return n, err
		}
		if s.Search != nil {
			_ = s.Search.DeleteKnowledge(ctx, []string{k.ID})
		}
		_ = s.audit(ctx, "system", "knowledge_expire", "knowledge", k.ID, k.ACLPolicyID, "allow", "valid_to passed")
		n++
	}
	return n, nil
}

// BackupSQLite snapshots the SQLite database into data/backups and returns the
// absolute path of the snapshot (R-12).
func (s *Service) BackupSQLite(ctx context.Context) (string, error) {
	if s.Cfg.DBBackend != "sqlite" {
		return "", errors.New("backup only supports the sqlite backend")
	}
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "sean-"+time.Now().UTC().Format("20060102T150405Z")+".db")
	if err := s.St.BackupSQLite(ctx, dest); err != nil {
		return "", err
	}
	_ = s.audit(ctx, "system", "backup", "database", dest, "", "allow", "")
	return dest, nil
}
