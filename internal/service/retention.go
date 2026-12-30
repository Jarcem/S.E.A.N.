package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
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
	// Delete the derived index entry first; only a confirmed delete removes
	// the state row. The erasure itself stays non-fatal on index errors (old
	// behaviour). A failed delete leaves the existing state row behind as an
	// orphan for reconcile; when no row recorded an indexed fingerprint the
	// helper stamps a delete-pending fingerprint so the residual index rows are
	// still discovered and removed by the next reconcile pass.
	if derr := s.deleteIndexedKnowledge(ctx, []string{id}); derr != nil {
		s.ensureIndexDeleteRetryState(ctx, id)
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

// RetentionReport summarizes one RunRetentionReport pass. It carries the
// per-table counts needed by retention metrics without changing the legacy
// RunRetention return value (the number of audit rows archived/deleted).
type RetentionReport struct {
	AuditArchivePath          string `json:"audit_archive_path,omitempty"`
	AuditRowsArchived         int64  `json:"audit_rows_archived"`
	AuditRowsDeleted          int64  `json:"audit_rows_deleted"`
	SearchFeedbackDeleted     int64  `json:"search_feedback_deleted"`
	SearchEventsDeleted       int64  `json:"search_event_deleted"`
	WikiHintEventsDeleted     int64  `json:"wiki_hint_event_deleted"`
	SchedulerJobsDeleted      int64  `json:"scheduler_job_deleted"`
	SchedulerRunsDeleted      int64  `json:"scheduler_run_deleted"`
	SchedulerRetentionDays    int    `json:"scheduler_retention_days"`
	SchedulerRunRetentionDays int    `json:"scheduler_run_retention_days"`
}

// RetentionDeletedTotalsSetting is the settings key holding cumulative
// per-table deletion counts (JSON object) for retention metrics.
const RetentionDeletedTotalsSetting = "retention_deleted_totals"

// retentionDeletedTotalTables lists the per-table counters persisted in the
// retention_deleted_totals setting for the sean_retention_deleted_total metric.
var retentionDeletedTotalTables = []string{
	"audit_log", "search_feedback", "search_event", "wiki_hint_event", "scheduler_job", "scheduler_run",
}

// addRetentionDeletedTotals accumulates this pass's per-table deletion counts
// into the retention_deleted_totals setting (JSON object of table -> total).
func (s *Service) addRetentionDeletedTotals(ctx context.Context, rep RetentionReport) error {
	totals := map[string]int64{}
	raw, ok, err := s.St.GetSetting(ctx, RetentionDeletedTotalsSetting)
	if err != nil {
		return err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if uerr := json.Unmarshal([]byte(raw), &totals); uerr != nil {
			// Corrupt/legacy value: restart the accumulator rather than failing
			// retention on every run.
			totals = map[string]int64{}
		}
	}
	for _, table := range retentionDeletedTotalTables {
		if _, exists := totals[table]; !exists {
			totals[table] = 0
		}
	}
	add := func(table string, n int64) {
		if n > 0 {
			totals[table] += n
		}
	}
	add("audit_log", rep.AuditRowsDeleted)
	add("search_feedback", rep.SearchFeedbackDeleted)
	add("search_event", rep.SearchEventsDeleted)
	add("wiki_hint_event", rep.WikiHintEventsDeleted)
	add("scheduler_job", rep.SchedulerJobsDeleted)
	add("scheduler_run", rep.SchedulerRunsDeleted)
	b, err := json.Marshal(totals)
	if err != nil {
		return err
	}
	return s.St.SetSetting(ctx, RetentionDeletedTotalsSetting, string(b))
}

// RunRetention archives and prunes audit_log rows beyond the configured audit
// retention window and cleans operational telemetry beyond log_retention_days.
// It also prunes terminal oneshot scheduler_job history and scheduler_run
// history using scheduler_retention_days / scheduler_run_retention_days.
// It returns the number of audit rows archived and deleted.
func (s *Service) RunRetention(ctx context.Context) (int64, error) {
	rep, err := s.RunRetentionReport(ctx)
	return rep.AuditRowsDeleted, err
}

// RunRetentionReport performs the same cleanup as RunRetention and returns the
// per-table deletion counts.
func (s *Service) RunRetentionReport(ctx context.Context) (RetentionReport, error) {
	var rep RetentionReport
	ops, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		ops = DefaultOperationsConfig()
	}
	// Defensive normalization for corrupt/legacy settings: a zero window must
	// never turn the periodic cleanup into a full-table wipe.
	defaults := DefaultOperationsConfig()
	if ops.AuditRetentionDays <= 0 {
		ops.AuditRetentionDays = defaults.AuditRetentionDays
	}
	if ops.LogRetentionDays <= 0 {
		ops.LogRetentionDays = defaults.LogRetentionDays
	}
	if ops.SchedulerRetentionDays <= 0 {
		ops.SchedulerRetentionDays = defaults.SchedulerRetentionDays
	}
	if ops.SchedulerRunRetentionDays <= 0 {
		ops.SchedulerRunRetentionDays = defaults.SchedulerRunRetentionDays
	}
	now := time.Now().UTC()
	auditCutoff := now.Add(-time.Duration(ops.AuditRetentionDays) * 24 * time.Hour).Format(time.RFC3339Nano)
	logCutoff := now.Add(-time.Duration(ops.LogRetentionDays) * 24 * time.Hour).Format(time.RFC3339Nano)

	archiver, err := s.archiverFor(ctx)
	if err != nil {
		return rep, err
	}
	rows, err := s.St.ListAuditBefore(ctx, auditCutoff)
	if err != nil {
		return rep, err
	}
	var path string
	var n int64
	if len(rows) > 0 {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		for _, e := range rows {
			if err := enc.Encode(e); err != nil {
				return rep, err
			}
		}
		// Nanosecond precision keeps two retention runs in the same second from
		// overwriting an earlier archive before its rows have been deleted.
		name := "audit-" + now.Format("20060102T150405.000000000Z") + ".ndjson"
		path, err = archiver.Store(ctx, archive.AuditKind, name, buf.Bytes())
		if err != nil {
			// Archive failed (for example the reserved OSS stub): keep every
			// audit row and skip operational cleanup so nothing is lost.
			return rep, fmt.Errorf("archive audit rows: %w", err)
		}
		rep.AuditArchivePath = path
		rep.AuditRowsArchived = int64(len(rows))
		n, err = s.St.DeleteAuditBefore(ctx, auditCutoff)
		if err != nil {
			return rep, err
		}
		rep.AuditRowsDeleted = n
	}
	counts, err := s.St.DeleteOperationalLogsBefore(ctx, logCutoff)
	if err != nil {
		return rep, err
	}
	rep.SearchFeedbackDeleted = int64(counts.SearchFeedback)
	rep.SearchEventsDeleted = int64(counts.SearchEvents)
	rep.WikiHintEventsDeleted = int64(counts.WikiHintEvents)
	rep.SchedulerRetentionDays = ops.SchedulerRetentionDays
	rep.SchedulerRunRetentionDays = ops.SchedulerRunRetentionDays
	if s.Sched != nil {
		jobCutoff := now.Add(-time.Duration(ops.SchedulerRetentionDays) * 24 * time.Hour)
		deletedJobs, perr := s.Sched.PruneTerminalBefore(ctx, jobCutoff)
		if perr != nil {
			return rep, fmt.Errorf("prune scheduler terminal jobs: %w", perr)
		}
		rep.SchedulerJobsDeleted = deletedJobs
		runCutoff := now.Add(-time.Duration(ops.SchedulerRunRetentionDays) * 24 * time.Hour)
		deletedRuns, perr := s.Sched.PruneRunsBefore(ctx, runCutoff)
		if perr != nil {
			return rep, fmt.Errorf("prune scheduler runs: %w", perr)
		}
		rep.SchedulerRunsDeleted = deletedRuns
	}
	if err := s.addRetentionDeletedTotals(ctx, rep); err != nil {
		return rep, fmt.Errorf("persist retention deleted totals: %w", err)
	}
	detail := fmt.Sprintf("archived=%s audit_retention_days=%d log_retention_days=%d audit_deleted=%d search_feedback_deleted=%d search_event_deleted=%d wiki_hint_event_deleted=%d scheduler_job_deleted=%d scheduler_run_deleted=%d scheduler_retention_days=%d scheduler_run_retention_days=%d",
		path, ops.AuditRetentionDays, ops.LogRetentionDays, n, counts.SearchFeedback, counts.SearchEvents, counts.WikiHintEvents,
		rep.SchedulerJobsDeleted, rep.SchedulerRunsDeleted, ops.SchedulerRetentionDays, ops.SchedulerRunRetentionDays)
	_ = s.audit(ctx, "system", "retention_cleanup", "audit_log", "", "", "allow", detail)
	return rep, nil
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
		_ = s.deleteIndexedKnowledge(ctx, []string{k.ID})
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
// absolute path of the snapshot (R-12). It is kept for tests and legacy callers
// and delegates to the unified backup entry point (compressed .db.gz output).
func (s *Service) BackupSQLite(ctx context.Context) (string, error) {
	return s.RunBackup(ctx, "system")
}
