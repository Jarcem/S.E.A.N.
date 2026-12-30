package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/scheduler"
)

// AlertEvent is one evaluated alert condition (R-12).
type AlertEvent struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// Storage-governance alert thresholds (design §5.5.2). Only the values below
// are fixed policy constants; retention periods and maintenance/reconcile
// intervals are always read from OperationsConfig/env at evaluation time.
const (
	schedulerJobHistoryThreshold   = 50000
	indexReconcileBacklogThreshold = 100
	sqliteFreelistMinBytes         = 64 * 1024 * 1024
	alertMessageErrorChars         = 300
)

// EvaluateAlerts is a pure evaluation of the current operational signals.
//
// The legacy rules (backup_stale, queue_backlog) come first, followed by the
// storage-governance rules in a fixed order:
//
//	scheduler_periodic_failed, scheduler_duplicate_chains, scheduler_job_history,
//	index_reconcile_backlog, vector_maintenance_stale, backup_total_exceeded,
//	sqlite_freelist_high, embedding_rebuild_required, embedding_rebuild_failed
//
// Evaluation never fails the caller on a missing table/setting: each rule is
// evaluated best-effort and simply does not fire when its data is unavailable.
func (s *Service) EvaluateAlerts(ctx context.Context) ([]AlertEvent, error) {
	var events []AlertEvent
	lastRaw, ok, err := s.St.GetSetting(ctx, "backup_last_success_at")
	if err == nil {
		stale := false
		if !ok || lastRaw == "" {
			stale = true
		} else if t, err := time.Parse(time.RFC3339Nano, lastRaw); err != nil || time.Since(t) > 26*time.Hour {
			stale = true
		}
		if stale {
			events = append(events, AlertEvent{Rule: "backup_stale", Severity: "P1", Message: "no successful backup in the last 26 hours"})
		}
	}
	if s.Sched != nil {
		if n, err := s.Sched.CountByStatus(ctx, scheduler.StatusPending); err == nil && n > 500 {
			events = append(events, AlertEvent{Rule: "queue_backlog", Severity: "P2", Message: fmt.Sprintf("pending scheduler jobs = %d", n)})
		}
	}
	events = append(events, s.evaluateStorageAlerts(ctx)...)
	return events, nil
}

// evaluateStorageAlerts evaluates the storage-governance alert rules appended
// after the legacy rules. Rule order is fixed so audit events and webhook
// payloads are deterministic.
func (s *Service) evaluateStorageAlerts(ctx context.Context) []AlertEvent {
	var events []AlertEvent
	now := time.Now().UTC()
	ops, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		ops = DefaultOperationsConfig()
	}
	defaults := DefaultOperationsConfig()
	if ops.SchedulerRetentionDays <= 0 {
		ops.SchedulerRetentionDays = defaults.SchedulerRetentionDays
	}

	// scheduler_periodic_failed (P1): a periodic job kept alive after exhausting
	// its per-cycle retry budget (last_error non-empty) must be surfaced.
	if failures, ferr := s.SchedulerPeriodicFailures(ctx); ferr == nil && len(failures) > 0 {
		sort.SliceStable(failures, func(i, j int) bool {
			if failures[i].Type != failures[j].Type {
				return failures[i].Type < failures[j].Type
			}
			return failures[i].ID < failures[j].ID
		})
		parts := make([]string, 0, len(failures))
		for _, f := range failures {
			msg := strings.TrimSpace(f.LastError)
			if msg == "" {
				msg = "failed"
			}
			parts = append(parts, fmt.Sprintf("%s: %s", f.Type, truncateRunes(msg, alertMessageErrorChars)))
		}
		events = append(events, AlertEvent{
			Rule:     "scheduler_periodic_failed",
			Severity: "P1",
			Message:  "periodic scheduler failure: " + strings.Join(parts, "; "),
		})
	}

	// scheduler_duplicate_chains (P1): more than one pending row for a periodic
	// job type means the singleton invariant was bypassed.
	if pending, perr := s.SchedulerPendingPeriodicChains(ctx); perr == nil {
		var dupTypes []string
		for jobType, n := range pending {
			if n > 1 {
				dupTypes = append(dupTypes, jobType)
			}
		}
		if len(dupTypes) > 0 {
			sort.Strings(dupTypes)
			parts := make([]string, 0, len(dupTypes))
			for _, jobType := range dupTypes {
				parts = append(parts, fmt.Sprintf("%s=%d", jobType, pending[jobType]))
			}
			events = append(events, AlertEvent{
				Rule:     "scheduler_duplicate_chains",
				Severity: "P1",
				Message:  "duplicate pending periodic chains (expected <= 1 per job_type): " + strings.Join(parts, ", "),
			})
		}
	}

	// scheduler_job_history (P2): terminal history above the hard threshold, or
	// terminal rows that outlived the configured scheduler retention window.
	historyCutoff := now.Add(-time.Duration(ops.SchedulerRetentionDays) * 24 * time.Hour)
	terminal, termErr := s.SchedulerTerminalRows(ctx)
	expired, expErr := s.SchedulerTerminalBefore(ctx, historyCutoff.Format(time.RFC3339Nano))
	if (termErr == nil && terminal > schedulerJobHistoryThreshold) || (expErr == nil && expired > 0) {
		events = append(events, AlertEvent{
			Rule:     "scheduler_job_history",
			Severity: "P2",
			Message: fmt.Sprintf("scheduler terminal job history = %d (threshold %d); rows older than scheduler_retention_days=%d (before %s) = %d",
				terminal, schedulerJobHistoryThreshold, ops.SchedulerRetentionDays, historyCutoff.Format(time.RFC3339Nano), expired),
		})
	}

	// index_reconcile_backlog (P2): dirty+stale above threshold, or the last
	// reconcile pass is older than 2x the configured reconcile interval.
	idx := s.IndexStorageStats(ctx, now)
	backlog := idx.Dirty + idx.Stale
	reconcileStale := false
	lastRunRaw := strings.TrimSpace(idx.LastReconcileAt)
	reconcileInterval := s.EffectiveReconcileInterval(ctx)
	if lastRunRaw != "" {
		if t, parseErr := time.Parse(time.RFC3339Nano, lastRunRaw); parseErr != nil {
			reconcileStale = true
		} else if now.Sub(t) > 2*reconcileInterval {
			reconcileStale = true
		}
	}
	if backlog > indexReconcileBacklogThreshold || reconcileStale {
		events = append(events, AlertEvent{
			Rule:     "index_reconcile_backlog",
			Severity: "P2",
			Message: fmt.Sprintf("index reconcile backlog: dirty=%d stale=%d total=%d (threshold %d); last_reconcile_at=%q (stale after %s; reconcile_interval=%s)",
				idx.Dirty, idx.Stale, backlog, indexReconcileBacklogThreshold, lastRunRaw, 2*reconcileInterval, reconcileInterval),
		})
	}

	// vector_maintenance_stale (P2): only meaningful when LanceDB is the active
	// search backend. No snapshot yet -> skip (no false positive every cycle).
	if s.Cfg.SearchBackend == "lancedb" && s.Search != nil {
		stats, found, verr := s.VectorMaintenanceStats(ctx)
		switch {
		case verr != nil:
			events = append(events, AlertEvent{
				Rule:     "vector_maintenance_stale",
				Severity: "P2",
				Message:  "vector maintenance state unreadable: " + truncateRunes(verr.Error(), alertMessageErrorChars),
			})
		case found:
			var parts []string
			staleMaintenance := false
			if stats.State == "failed" {
				parts = append(parts, "state=failed")
			} else if strings.TrimSpace(stats.State) != "" {
				parts = append(parts, "state="+strings.TrimSpace(stats.State))
			}
			if strings.TrimSpace(stats.Error) != "" {
				parts = append(parts, "error="+truncateRunes(strings.TrimSpace(stats.Error), alertMessageErrorChars))
			}
			if strings.TrimSpace(stats.LastMaintenance.Error) != "" {
				parts = append(parts, "last_maintenance.error="+truncateRunes(strings.TrimSpace(stats.LastMaintenance.Error), alertMessageErrorChars))
			}
			if atRaw := strings.TrimSpace(stats.LastMaintenance.At); atRaw != "" {
				interval := s.EffectiveVectorMaintenanceInterval(ctx)
				if at, parseErr := time.Parse(time.RFC3339Nano, atRaw); parseErr != nil {
					staleMaintenance = true
					parts = append(parts, fmt.Sprintf("last_maintenance.at=%q is unparseable (2x interval=%s)", atRaw, 2*interval))
				} else if now.Sub(at) > 2*interval {
					staleMaintenance = true
					parts = append(parts, fmt.Sprintf("last successful maintenance at %s is older than 2x interval (%s)", atRaw, 2*interval))
				}
			}
			failed := stats.State == "failed" || strings.TrimSpace(stats.Error) != "" || strings.TrimSpace(stats.LastMaintenance.Error) != ""
			if failed || staleMaintenance {
				events = append(events, AlertEvent{
					Rule:     "vector_maintenance_stale",
					Severity: "P2",
					Message:  "vector maintenance stale: " + strings.Join(parts, "; "),
				})
			}
		}
	}

	// backup_total_exceeded (P2): the size cap only applies when > 0; a count
	// above backup_keep means pruning failed even when the cap is unlimited.
	bs := s.BackupStorageStats(ctx)
	keep := bs.Keep
	if keep < 1 {
		keep = defaults.BackupKeep
	}
	capBytes := int64(bs.MaxTotalMB) * 1024 * 1024
	overCount := bs.Count > keep
	overSize := bs.MaxTotalMB > 0 && bs.TotalBytes > capBytes
	if overCount || overSize {
		events = append(events, AlertEvent{
			Rule:     "backup_total_exceeded",
			Severity: "P2",
			Message: fmt.Sprintf("backup retention exceeded: count=%d keep=%d total_bytes=%d max_total_mb=%d cap_bytes=%d",
				bs.Count, keep, bs.TotalBytes, bs.MaxTotalMB, capBytes),
		})
	}

	// sqlite_freelist_high (P2, SQLite only): freelist above max(64MB, 25% of
	// the database file size).
	if s.St != nil && s.St.Backend == "sqlite" {
		db := s.DBFileStats(ctx)
		if sqliteFreelistHigh(db.FreelistBytes, db.SizeBytes) {
			events = append(events, AlertEvent{
				Rule:     "sqlite_freelist_high",
				Severity: "P2",
				Message:  fmt.Sprintf("sqlite freelist high: freelist_bytes=%d total_bytes=%d (threshold=max(64MB, 25%% of db))", db.FreelistBytes, db.SizeBytes),
			})
		}
	}

	// embedding_rebuild_required (P1): index/model mismatch or a pending
	// rebuild; operator action is included in the message.
	if est, eerr := s.EmbeddingState(ctx); eerr == nil {
		required := est.Status == EmbeddingStatusRebuildRequired ||
			est.Status == EmbeddingStatusRebuilding ||
			(est.Required && est.Status != EmbeddingStatusOK)
		if required {
			events = append(events, AlertEvent{
				Rule:     "embedding_rebuild_required",
				Severity: "P1",
				Message: fmt.Sprintf("embedding index rebuild required: status=%s current_model=%s current_dim=%d index_model=%s index_dim=%d action=%s",
					est.Status, est.CurrentModel, est.CurrentDim, est.IndexModel, est.IndexDim, est.Action),
			})
		}
		// embedding_rebuild_failed (P1): a failed rebuild/baseline carries the
		// recorded error.
		if est.Status == EmbeddingStatusFailed {
			lastErr := strings.TrimSpace(est.LastError)
			if lastErr == "" {
				lastErr = "unknown error"
			}
			events = append(events, AlertEvent{
				Rule:     "embedding_rebuild_failed",
				Severity: "P1",
				Message: fmt.Sprintf("embedding index rebuild failed: current_model=%s current_dim=%d index_model=%s index_dim=%d last_error=%s action=%s",
					est.CurrentModel, est.CurrentDim, est.IndexModel, est.IndexDim, truncateRunes(lastErr, 500), est.Action),
			})
		}
	}
	return events
}

// sqliteFreelistHigh reports whether a SQLite freelist is both above the 64MB
// floor and above 25% of the database file size.
func sqliteFreelistHigh(freelistBytes, dbBytes int64) bool {
	if freelistBytes <= 0 {
		return false
	}
	threshold := int64(sqliteFreelistMinBytes)
	if quarter := dbBytes / 4; quarter > threshold {
		threshold = quarter
	}
	return freelistBytes > threshold
}

func (s *Service) sendAlertWebhook(url string, events []AlertEvent) error {
	if url == "" || len(events) == 0 {
		return nil
	}
	b, err := json.Marshal(events)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("alert webhook returned %d", resp.StatusCode)
	}
	return nil
}

// RunAlertEvaluation evaluates alerts, writes audit events, and posts the webhook.
func (s *Service) RunAlertEvaluation(ctx context.Context, actor string) error {
	cfg, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		cfg = DefaultOperationsConfig()
	}
	events, err := s.EvaluateAlerts(ctx)
	if err != nil {
		return err
	}
	for _, e := range events {
		_ = s.audit(ctx, actor, "alert", "alert", e.Rule, "", "allow", e.Message)
	}
	if len(events) > 0 {
		return s.sendAlertWebhook(cfg.AlertWebhookURL, events)
	}
	return nil
}
