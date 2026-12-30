package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Jarcem/SEAN/internal/scheduler"
)

// RecordSchedulerLegacyCleanup records the startup scheduler migration result
// as the scheduler_legacy_cleanup audit event. It is called by cmd/sean after
// ConsolidateLegacyPeriodic succeeds; the audit row itself is never cleaned by
// the migration.
func (s *Service) RecordSchedulerLegacyCleanup(ctx context.Context, res scheduler.ConsolidateResult) error {
	detail := fmt.Sprintf("deleted_rows=%d retained_periodic_rows=%d created_periodic_rows=%d kept_periodic_rows=%d pruned_terminal_rows=%d periodic_types=%d batches=%d",
		res.DeletedLegacyRows, res.RetainedPeriodicRows, res.CreatedPeriodicRows, res.KeptPeriodicRows, res.PrunedTerminalRows, res.PeriodicTypes, res.Batches)
	return s.audit(ctx, "system", "scheduler_legacy_cleanup", "scheduler_job", "", "", "allow", detail)
}

// RecordSchedulerPeriodicFailure records a periodic job that exhausted its
// per-cycle retry budget and was kept alive until its next interval. The job's
// last_error remains set on the row (exposed through ListPeriodicFailures for
// alert evaluation) and this audit event preserves the failure and next cycle.
func (s *Service) RecordSchedulerPeriodicFailure(ctx context.Context, job scheduler.Job, cause error) error {
	errText := "unknown error"
	if cause != nil {
		errText = cause.Error()
	}
	nextRunAt := ""
	if !job.NextRunAt.IsZero() {
		nextRunAt = job.NextRunAt.UTC().Format(time.RFC3339Nano)
	}
	detail := fmt.Sprintf("job_type=%s job_id=%s kind=%s status=%s next_run_at=%s last_error=%s",
		job.Type, job.ID, job.Kind, job.Status, nextRunAt, errText)
	return s.audit(ctx, "system", "scheduler_periodic_failed", "scheduler_job", job.ID, "", "allow", detail)
}
