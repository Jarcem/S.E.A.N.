package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Jarcem/SEAN/internal/archive"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/wiki"
)

// Retention matrix (R-05 / R-12)
//
// RunRetention is the single age-based cleanup pass. It reads OperationsConfig
// (LoadOperationsConfig), so the admin-console knobs are authoritative:
//
//   - audit_log: rows older than audit_retention_days (default 90) are archived
//     as NDJSON under <DataDir>/audit-archive and only then deleted.
//   - operational telemetry: search_event, search_feedback and wiki_hint_event
//     rows older than log_retention_days (default 30) are deleted; feedback is
//     removed before its parent search_event so no orphan feedback remains.
//   - activation_trace: fixed 7-day TTL; pruned opportunistically on write and
//     by activation maintenance (unchanged; not driven by log_retention_days).
//   - turn_conclusion: metadata/digest rows are retained; raw content is
//     cleared after successful distillation (ClearTurnConclusionContent), not
//     by age.
//   - knowledge, knowledge_version, knowledge_chunk, evidence and wiki lineage:
//     retained until an explicit right-to-erasure DeleteKnowledge call; this
//     job never removes knowledge lineage.
//   - decision_ticket: kept until its knowledge is erased. ExpireKnowledge opens
//     expiry_review tickets within expiry_review_days.
//   - backups: backup_interval_hours and backup_keep remain handled by the
//     backup job/pruner; RunRetention never touches backup files.

// DeleteKnowledge removes one knowledge item end-to-end (right to erasure): the
// search index is dropped, the knowledge row and every residual reference are
// deleted in one transaction, the LLM-Wiki page is unlinked, the raw source
// file is removed when the last knowledge reference to its source document is
// gone, and an audit event records the erase.
func (s *Service) DeleteKnowledge(ctx context.Context, id, actor string) error {
	k, err := s.St.GetKnowledge(ctx, id)
	if err != nil {
		return err
	}
	if s.Search != nil {
		_ = s.Search.DeleteKnowledge(ctx, []string{id})
	}
	res, err := s.St.EraseKnowledge(ctx, id)
	if err != nil {
		return err
	}
	var wikiErr, fileErr error
	wikiDeleted := false
	if s.Wiki != nil && res.NodeID != "" {
		if derr := s.Wiki.Delete(res.NodeID); derr != nil {
			if !errors.Is(derr, wiki.ErrNotFound) {
				wikiErr = derr
			}
		} else {
			wikiDeleted = true
		}
	}
	sourceFileRemoved := false
	if res.SourceDocumentDeleted && res.RawFileRef != "" {
		if rerr := os.Remove(res.RawFileRef); rerr != nil && !os.IsNotExist(rerr) {
			fileErr = rerr
		} else {
			sourceFileRemoved = true
		}
	}
	detail := fmt.Sprintf("source_document_deleted=%t source_file_removed=%t wiki_page_deleted=%t search_refs_scrubbed=%d hint_refs_scrubbed=%d",
		res.SourceDocumentDeleted, sourceFileRemoved, wikiDeleted, res.SearchRefsScrubbed, res.HintRefsScrubbed)
	if wikiErr != nil {
		detail += " wiki_delete_error=" + wikiErr.Error()
	}
	if fileErr != nil {
		detail += " source_file_error=" + fileErr.Error()
	}
	_ = s.audit(ctx, actor, "knowledge_delete", "knowledge", id, k.ACLPolicyID, "allow", detail)
	if wikiErr != nil {
		return fmt.Errorf("delete wiki page for %s: %w", id, wikiErr)
	}
	if fileErr != nil {
		return fmt.Errorf("delete source file for %s: %w", id, fileErr)
	}
	return nil
}

// RunRetention archives and prunes audit_log rows beyond the configured audit
// retention window and cleans operational telemetry beyond log_retention_days.
// It returns the number of audit rows archived and deleted.
func (s *Service) RunRetention(ctx context.Context) (int64, error) {
	ops, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		ops = DefaultOperationsConfig()
	}
	// Defensive normalization for corrupt/legacy settings: a zero window must
	// never turn the periodic cleanup into a full-table wipe.
	if ops.AuditRetentionDays <= 0 {
		ops.AuditRetentionDays = DefaultOperationsConfig().AuditRetentionDays
	}
	if ops.LogRetentionDays <= 0 {
		ops.LogRetentionDays = DefaultOperationsConfig().LogRetentionDays
	}
	now := time.Now().UTC()
	auditCutoff := now.Add(-time.Duration(ops.AuditRetentionDays) * 24 * time.Hour).Format(time.RFC3339Nano)
	logCutoff := now.Add(-time.Duration(ops.LogRetentionDays) * 24 * time.Hour).Format(time.RFC3339Nano)

	archiver, err := s.archiverFor(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := s.St.ListAuditBefore(ctx, auditCutoff)
	if err != nil {
		return 0, err
	}
	var path string
	var n int64
	if len(rows) > 0 {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		for _, e := range rows {
			if err := enc.Encode(e); err != nil {
				return 0, err
			}
		}
		// Nanosecond precision keeps two retention runs in the same second from
		// overwriting an earlier archive before its rows have been deleted.
		name := "audit-" + now.Format("20060102T150405.000000000Z") + ".ndjson"
		path, err = archiver.Store(ctx, archive.AuditKind, name, buf.Bytes())
		if err != nil {
			// Archive failed (for example the reserved OSS stub): keep every
			// audit row and skip operational cleanup so nothing is lost.
			return 0, fmt.Errorf("archive audit rows: %w", err)
		}
		n, err = s.St.DeleteAuditBefore(ctx, auditCutoff)
		if err != nil {
			return 0, err
		}
	}
	counts, err := s.St.DeleteOperationalLogsBefore(ctx, logCutoff)
	if err != nil {
		return n, err
	}
	detail := fmt.Sprintf("archived=%s audit_retention_days=%d log_retention_days=%d audit_deleted=%d search_feedback_deleted=%d search_event_deleted=%d wiki_hint_event_deleted=%d",
		path, ops.AuditRetentionDays, ops.LogRetentionDays, n, counts.SearchFeedback, counts.SearchEvents, counts.WikiHintEvents)
	_ = s.audit(ctx, "system", "retention_cleanup", "audit_log", "", "", "allow", detail)
	return n, nil
}

// ExpireKnowledge is the expiry-job entry point (R-03/R-16). It first opens
// expiry_review decision tickets for active/provisional knowledge expiring
// within the configured expiry_review_days window (default 7; 0 disables), then
// transitions due items (valid_to passed) into "expired" and removes them from
// the search index. Ticket creation is idempotent per knowledge: an item that
// already has an open decision ticket is not given another one. It returns the
// number of items expired.
func (s *Service) ExpireKnowledge(ctx context.Context) (int, error) {
	now := time.Now().UTC()
	gov, err := s.LoadGovernanceConfig(ctx)
	if err != nil {
		gov = DefaultGovernanceConfig()
	}
	if err := s.createExpiryReviewTickets(ctx, now, gov.ExpiryReviewDays); err != nil {
		return 0, err
	}
	due, err := s.St.ListExpiredDue(ctx, now.Format(time.RFC3339Nano))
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

// createExpiryReviewTickets opens one expiry_review decision ticket for each
// active/provisional knowledge item whose valid_to falls within the next
// reviewDays days. reviewDays <= 0 disables expiry-review tickets, and
// unparsable valid_to values are ignored. Existing open tickets (any kind) for
// the same knowledge suppress duplicates.
func (s *Service) createExpiryReviewTickets(ctx context.Context, now time.Time, reviewDays int) error {
	if reviewDays <= 0 {
		return nil
	}
	after := now.Format(time.RFC3339Nano)
	untilTime := now.Add(time.Duration(reviewDays) * 24 * time.Hour)
	until := untilTime.Format(time.RFC3339Nano)
	candidates, err := s.St.ListExpiringBetween(ctx, after, until)
	if err != nil {
		return err
	}
	for _, k := range candidates {
		if k.ValidTo == nil {
			continue
		}
		validTo, err := time.Parse(time.RFC3339Nano, *k.ValidTo)
		if err != nil || !validTo.After(now) || validTo.After(untilTime) {
			continue
		}
		reason := fmt.Sprintf("knowledge expires at %s (within %d day(s) expiry review window); review before expiry", *k.ValidTo, reviewDays)
		t := domain.DecisionTicket{
			ID:          domain.NewID("ticket"),
			KnowledgeID: k.ID,
			Kind:        "expiry_review",
			Reason:      reason,
			Status:      "open",
			CreatedBy:   "system",
			CreatedAt:   domain.Now(),
		}
		created, err := s.St.CreateExpiryReviewTicketIfAbsent(ctx, t)
		if err != nil {
			return err
		}
		if created {
			_ = s.audit(ctx, "system", "expiry_review_ticket", "knowledge", k.ID, k.ACLPolicyID, "allow", reason)
		}
	}
	return nil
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
