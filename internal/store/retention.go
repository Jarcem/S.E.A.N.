package store

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
)

// ClearTurnConclusionContent removes the long-lived raw assistant text after a
// turn has been distilled, keeping only the conclusion digest (R-05).
func (s *Store) ClearTurnConclusionContent(ctx context.Context, id string) error {
	_, err := s.exec(ctx, "UPDATE turn_conclusion SET content = '', content_ref = '' WHERE id = ?", id)
	return err
}

// ListAuditBefore returns audit events older than cutoff (RFC3339 text), oldest
// first, for archive-before-delete retention. Callers must archive the rows
// before calling DeleteAuditBefore.
func (s *Store) ListAuditBefore(ctx context.Context, cutoff string) ([]domain.AuditEvent, error) {
	rows, err := s.query(ctx, "SELECT id,ts,actor,actor_type,action,resource_type,resource_id,acl_policy_id,decision,detail,ip FROM audit_log WHERE ts < ? ORDER BY ts, id", cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []domain.AuditEvent{}
	for rows.Next() {
		var e domain.AuditEvent
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.ActorType, &e.Action, &e.ResourceType, &e.ResourceID, &e.ACLPolicyID, &e.Decision, &e.Detail, &e.IP); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// DeleteAuditBefore removes audit events older than cutoff (RFC3339) and returns
// the number of rows removed (R-05 retention cleanup).
// ArchiveAuditBefore writes audit rows older than cutoff to an NDJSON file under
// destDir and then deletes them. It never deletes unless the archive file is non-empty.
// It is kept for compatibility with existing callers/tests; RunRetention now
// archives through archive.Archiver (R-05) so the OSS reservation is enforced.
func (s *Store) ArchiveAuditBefore(ctx context.Context, cutoff, destDir string) (string, int64, error) {
	events, err := s.ListAuditBefore(ctx, cutoff)
	if err != nil {
		return "", 0, err
	}
	if len(events) == 0 {
		return "", 0, nil
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", 0, err
	}
	// Nanosecond precision keeps two retention runs in the same second from
	// overwriting an earlier archive before its rows have been deleted.
	name := "audit-" + time.Now().UTC().Format("20060102T150405.000000000Z") + ".ndjson"
	path := filepath.Join(destDir, name)
	f, err := os.Create(path)
	if err != nil {
		return "", 0, err
	}
	enc := json.NewEncoder(f)
	for _, e := range events {
		if err := enc.Encode(e); err != nil {
			f.Close()
			return "", 0, err
		}
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
		return path, 0, fmt.Errorf("audit archive is empty")
	}
	res, err := s.exec(ctx, "DELETE FROM audit_log WHERE ts < ?", cutoff)
	if err != nil {
		return path, 0, err
	}
	n, _ := res.RowsAffected()
	return path, n, nil
}

func (s *Store) DeleteAuditBefore(ctx context.Context, cutoff string) (int64, error) {
	res, err := s.exec(ctx, "DELETE FROM audit_log WHERE ts < ?", cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// OperationalRetentionCounts reports how many operational telemetry rows a
// retention pass removed. Values are row counts, not unique searches: one
// search can have several search_feedback rows.
type OperationalRetentionCounts struct {
	SearchFeedback int64
	SearchEvents   int64
	WikiHintEvents int64
}

// DeleteOperationalLogsBefore removes operational telemetry older than cutoff
// (RFC3339 text) under the R-05/R-12 retention matrix: search_feedback,
// search_event and wiki_hint_event. Feedback rows are deleted first, and
// feedback attached to an expired search_event is removed even when its own
// created_at is newer, so no orphan feedback survives its parent event. The
// deletes run in one transaction and return per-table counts; knowledge,
// evidence, version lineage and turn_conclusion metadata are intentionally
// untouched.
func (s *Store) DeleteOperationalLogsBefore(ctx context.Context, cutoff string) (OperationalRetentionCounts, error) {
	var counts OperationalRetentionCounts
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return counts, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, s.q("DELETE FROM search_feedback WHERE created_at < ? OR search_id IN (SELECT id FROM search_event WHERE created_at < ?)"), cutoff, cutoff)
	if err != nil {
		return counts, fmt.Errorf("delete search_feedback: %w", err)
	}
	counts.SearchFeedback, _ = res.RowsAffected()

	res, err = tx.ExecContext(ctx, s.q("DELETE FROM search_event WHERE created_at < ?"), cutoff)
	if err != nil {
		return counts, fmt.Errorf("delete search_event: %w", err)
	}
	counts.SearchEvents, _ = res.RowsAffected()

	res, err = tx.ExecContext(ctx, s.q("DELETE FROM wiki_hint_event WHERE created_at < ?"), cutoff)
	if err != nil {
		return counts, fmt.Errorf("delete wiki_hint_event: %w", err)
	}
	counts.WikiHintEvents, _ = res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return OperationalRetentionCounts{}, fmt.Errorf("commit operational retention cleanup: %w", err)
	}
	return counts, nil
}

// ListExpiredDue returns active/provisional knowledge whose valid_to has passed,
// ready for the lifecycle expiry job (R-16).
func (s *Store) ListExpiredDue(ctx context.Context, cutoff string) ([]domain.Knowledge, error) {
	rows, err := s.query(ctx, "SELECT "+knowledgeCols+" FROM knowledge WHERE status IN ('active','provisional') AND valid_to IS NOT NULL AND valid_to <= ? ORDER BY valid_to, id", cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Knowledge{}
	for rows.Next() {
		k, err := scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// ListExpiringBetween returns active/provisional knowledge whose valid_to falls
// in (after, until], ready for expiry review ticket generation (R-03/R-16).
func (s *Store) ListExpiringBetween(ctx context.Context, after, until string) ([]domain.Knowledge, error) {
	rows, err := s.query(ctx, "SELECT "+knowledgeCols+" FROM knowledge WHERE status IN ('active','provisional') AND valid_to IS NOT NULL AND valid_to > ? AND valid_to <= ? ORDER BY valid_to, id", after, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Knowledge{}
	for rows.Next() {
		k, err := scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// CreateExpiryReviewTicketIfAbsent inserts an open expiry_review decision ticket
// unless the knowledge item already has any open decision ticket. It returns
// true only when a new row was inserted, so repeated or overlapping expiry-job
// runs never create duplicate open tickets per knowledge (R-03/R-16).
func (s *Store) CreateExpiryReviewTicketIfAbsent(ctx context.Context, t domain.DecisionTicket) (bool, error) {
	if t.ID == "" {
		t.ID = domain.NewID("ticket")
	}
	if t.Status == "" {
		t.Status = "open"
	}
	const insert = "INSERT INTO decision_ticket(" + decisionTicketCols + ") SELECT ?,?,?,?,?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM decision_ticket WHERE knowledge_id = ? AND status = 'open')"
	res, err := s.exec(ctx, insert,
		t.ID, t.KnowledgeID, t.Kind, t.Reason, t.Status, t.CreatedBy, t.CreatedAt, t.DecidedAt, t.DecidedBy, t.Note,
		t.KnowledgeID)
	if err != nil {
		return false, fmt.Errorf("create expiry review ticket: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// BackupSQLite writes a consistent snapshot of the SQLite database to dest using
// VACUUM INTO. It is only valid for the sqlite backend (R-12 backup).
func (s *Store) BackupSQLite(ctx context.Context, dest string) error {
	if s.Backend != "sqlite" {
		return fmt.Errorf("backup only supports the sqlite backend, got %s", s.Backend)
	}
	escaped := strings.ReplaceAll(dest, "'", "''")
	_, err := s.exec(ctx, "VACUUM INTO '"+escaped+"'")
	return err
}

// BackupSQLiteInfo describes a gzip-compressed SQLite backup written by
// BackupSQLiteGzip. Sizes are raw file byte counts; SHA256 is the hex digest of
// the final .db.gz archive, which is what audit records and restore drills
// verify.
type BackupSQLiteInfo struct {
	OriginalBytes   int64
	CompressedBytes int64
	SHA256          string
}

// BackupSQLiteGzip writes a consistent, gzip-compressed snapshot of the SQLite
// database to destGz. It stages VACUUM INTO and gzip output in a temporary
// directory beside destGz, syncs the compressed file and atomically renames it
// into place. On failure the staging directory and any partial output are
// removed, so destGz is never left as a half-written archive (R-12 backup).
func (s *Store) BackupSQLiteGzip(ctx context.Context, destGz string) (BackupSQLiteInfo, error) {
	var info BackupSQLiteInfo
	if s.Backend != "sqlite" {
		return info, fmt.Errorf("backup only supports the sqlite backend, got %s", s.Backend)
	}
	dest := filepath.Clean(destGz)
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return info, fmt.Errorf("prepare backup directory: %w", err)
	}
	tmpDir, err := os.MkdirTemp(dir, ".sean-backup-*")
	if err != nil {
		return info, fmt.Errorf("create backup staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpDB := filepath.Join(tmpDir, "snapshot.db")
	escaped := strings.ReplaceAll(tmpDB, "'", "''")
	if _, err := s.exec(ctx, "VACUUM INTO '"+escaped+"'"); err != nil {
		return info, fmt.Errorf("vacuum sqlite snapshot: %w", err)
	}
	dbInfo, err := os.Stat(tmpDB)
	if err != nil {
		return info, fmt.Errorf("stat sqlite snapshot: %w", err)
	}
	info.OriginalBytes = dbInfo.Size()

	tmpGzPath := filepath.Join(tmpDir, "snapshot.db.gz")
	outFile, err := os.OpenFile(tmpGzPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return info, fmt.Errorf("create compressed backup: %w", err)
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = outFile.Close()
			_ = os.Remove(tmpGzPath)
		}
	}()

	// BestSpeed keeps backup latency close to an uncompressed VACUUM while
	// still shrinking the SQLite page stream substantially. Hash the final
	// compressed bytes (not the source snapshot) so the audit digest matches
	// the published .db.gz file.
	hasher := sha256.New()
	zw, err := gzip.NewWriterLevel(io.MultiWriter(outFile, hasher), gzip.BestSpeed)
	if err != nil {
		return info, fmt.Errorf("start gzip stream: %w", err)
	}
	src, err := os.Open(tmpDB)
	if err != nil {
		_ = zw.Close()
		return info, fmt.Errorf("open sqlite snapshot: %w", err)
	}
	_, copyErr := io.Copy(zw, src)
	closeSrcErr := src.Close()
	closeGzErr := zw.Close()
	if copyErr != nil {
		return info, fmt.Errorf("compress sqlite snapshot: %w", copyErr)
	}
	if closeSrcErr != nil {
		return info, fmt.Errorf("close sqlite snapshot: %w", closeSrcErr)
	}
	if closeGzErr != nil {
		return info, fmt.Errorf("finalize gzip backup: %w", closeGzErr)
	}
	if err := outFile.Sync(); err != nil {
		return info, fmt.Errorf("fsync compressed backup: %w", err)
	}
	if err := outFile.Close(); err != nil {
		return info, fmt.Errorf("close compressed backup: %w", err)
	}
	cleanupTmp = false

	gzInfo, err := os.Stat(tmpGzPath)
	if err != nil {
		return info, fmt.Errorf("stat compressed backup: %w", err)
	}
	info.CompressedBytes = gzInfo.Size()
	info.SHA256 = fmt.Sprintf("%x", hasher.Sum(nil))

	if err := os.Rename(tmpGzPath, dest); err != nil {
		_ = os.Remove(tmpGzPath)
		return info, fmt.Errorf("commit compressed backup: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return info, nil
}
