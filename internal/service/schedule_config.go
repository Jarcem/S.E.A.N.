package service

import (
	"context"
	"os"
	"time"
)

// envDuration parses an optional duration environment variable. It is used for
// scheduler cadence overrides that have historically been deployment-level
// knobs; when unset/invalid the persisted configuration (or the built-in
// default) applies.
func envDuration(key string) (time.Duration, bool) {
	raw := os.Getenv(key)
	if raw == "" {
		return 0, false
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

// EffectiveBackupInterval returns the interval used for the next scheduled
// backup. SEAN_BACKUP_INTERVAL overrides the persisted operations config for
// deployments that pin the cadence; otherwise backup_interval_hours is read
// from the current OperationsConfig on every schedule.
func (s *Service) EffectiveBackupInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_BACKUP_INTERVAL"); ok {
		return d
	}
	if ops, err := s.LoadOperationsConfig(ctx); err == nil && ops.BackupIntervalHours > 0 {
		return time.Duration(ops.BackupIntervalHours) * time.Hour
	}
	return 24 * time.Hour
}

// EffectiveAlertInterval returns the interval used for the next alert
// evaluation. SEAN_ALERT_EVAL_INTERVAL overrides the persisted
// alert_eval_seconds setting.
func (s *Service) EffectiveAlertInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_ALERT_EVAL_INTERVAL"); ok {
		return d
	}
	if ops, err := s.LoadOperationsConfig(ctx); err == nil && ops.AlertEvalSeconds > 0 {
		return time.Duration(ops.AlertEvalSeconds) * time.Second
	}
	return 30 * time.Second
}

// EffectiveReconcileInterval returns the scheduler cadence for the periodic
// index reconcile job. SEAN_RECONCILE_INTERVAL remains the deployment override
// (default 5 minutes); the interval is re-read on every completion so it can be
// changed without a restart.
func (s *Service) EffectiveReconcileInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_RECONCILE_INTERVAL"); ok {
		return d
	}
	return 5 * time.Minute
}

// EffectivePromoteInterval returns the scheduler cadence for promoting observed
// knowledge. SEAN_PROMOTE_INTERVAL overrides the default of 1 minute.
func (s *Service) EffectivePromoteInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_PROMOTE_INTERVAL"); ok {
		return d
	}
	return time.Minute
}

// EffectiveActivationMaintenanceInterval returns the scheduler cadence for
// activation maintenance. SEAN_ACTIVATION_MAINTENANCE_INTERVAL overrides the
// default of 1 hour.
func (s *Service) EffectiveActivationMaintenanceInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_ACTIVATION_MAINTENANCE_INTERVAL"); ok {
		return d
	}
	return time.Hour
}

// EffectiveRetentionInterval returns the scheduler cadence for the retention
// cleanup job. SEAN_RETENTION_INTERVAL overrides the default of 24 hours.
func (s *Service) EffectiveRetentionInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_RETENTION_INTERVAL"); ok {
		return d
	}
	return 24 * time.Hour
}

// EffectiveExpireInterval returns the scheduler cadence for knowledge expiry.
// SEAN_EXPIRE_INTERVAL overrides the default of 1 hour.
func (s *Service) EffectiveExpireInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_EXPIRE_INTERVAL"); ok {
		return d
	}
	return time.Hour
}

// EffectiveWikiReconcileInterval returns the scheduler cadence for wiki
// reconciliation. SEAN_WIKI_RECONCILE_INTERVAL overrides the default of 1 hour.
func (s *Service) EffectiveWikiReconcileInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_WIKI_RECONCILE_INTERVAL"); ok {
		return d
	}
	return time.Hour
}

// RescheduleOperationsJobs updates pending backup/alert_eval jobs after
// operations config is saved so changed intervals take effect immediately
// (without waiting for the previous schedule or a restart). Running jobs keep
// their current execution; their next enqueue reads the new interval.
func (s *Service) RescheduleOperationsJobs(ctx context.Context) error {
	if s.Sched == nil {
		return nil
	}
	now := time.Now().UTC()
	if _, err := s.Sched.ReschedulePendingByType(ctx, "backup", now.Add(s.EffectiveBackupInterval(ctx))); err != nil {
		return err
	}
	if _, err := s.Sched.ReschedulePendingByType(ctx, "alert_eval", now.Add(s.EffectiveAlertInterval(ctx))); err != nil {
		return err
	}
	// Vector maintenance cadence is also config-driven; reschedule its single
	// periodic row so interval edits take effect without a restart.
	if err := s.RescheduleLanceMaintenance(ctx); err != nil {
		return err
	}
	return nil
}

// WikiMaintenancePollInterval returns the scheduler cadence for the single
// wiki_maintenance job. It is the minimum interval_minutes among enabled
// plans (default 60m when no enabled plan exists); SEAN_WIKI_MAINTENANCE_INTERVAL
// remains a deployment override. Per-domain interval gating is enforced inside
// RunWikiMaintenance.
func (s *Service) WikiMaintenancePollInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_WIKI_MAINTENANCE_INTERVAL"); ok {
		return d
	}
	plans, err := s.LoadWikiMaintenancePlans(ctx)
	if err == nil {
		var min time.Duration
		for _, p := range plans {
			if !p.Enabled || p.IntervalMinutes <= 0 {
				continue
			}
			d := time.Duration(p.IntervalMinutes) * time.Minute
			if min == 0 || d < min {
				min = d
			}
		}
		if min > 0 {
			return min
		}
	}
	return time.Hour
}

// RescheduleWikiMaintenance updates the pending wiki_maintenance job when a
// domain plan is saved/deleted so a shorter interval is picked up without a
// restart.
func (s *Service) RescheduleWikiMaintenance(ctx context.Context) error {
	if s.Sched == nil {
		return nil
	}
	_, err := s.Sched.ReschedulePendingByType(ctx, "wiki_maintenance", time.Now().UTC().Add(s.WikiMaintenancePollInterval(ctx)))
	return err
}
