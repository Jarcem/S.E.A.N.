package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/scheduler"
)

func fixedSchedulerInterval(d time.Duration) func(context.Context) time.Duration {
	return func(context.Context) time.Duration { return d }
}

func schedulerAudit(t *testing.T, s *Service, action string) []string {
	t.Helper()
	events, err := s.St.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	var details []string
	for _, e := range events {
		if e.Action == action {
			details = append(details, e.Detail)
		}
	}
	return details
}

func TestSchedulerEventAudits(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)

	res := scheduler.ConsolidateResult{
		PeriodicTypes:        9,
		DeletedLegacyRows:    760000,
		CreatedPeriodicRows:  9,
		KeptPeriodicRows:     0,
		RetainedPeriodicRows: 9,
		PrunedTerminalRows:   42,
		Batches:              153,
	}
	if err := s.RecordSchedulerLegacyCleanup(ctx, res); err != nil {
		t.Fatalf("RecordSchedulerLegacyCleanup: %v", err)
	}
	details := schedulerAudit(t, s, "scheduler_legacy_cleanup")
	if len(details) != 1 {
		t.Fatalf("scheduler_legacy_cleanup audits = %d, want 1", len(details))
	}
	for _, want := range []string{
		"deleted_rows=760000", "retained_periodic_rows=9", "created_periodic_rows=9",
		"kept_periodic_rows=0", "pruned_terminal_rows=42", "periodic_types=9", "batches=153",
	} {
		if !strings.Contains(details[0], want) {
			t.Fatalf("legacy cleanup audit detail %q missing %q", details[0], want)
		}
	}

	next := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	job := scheduler.Job{
		ID: "periodic:backup", Type: "backup", Kind: scheduler.KindPeriodic,
		Status: scheduler.StatusPending, Attempt: 0, LastError: "disk full", NextRunAt: next,
	}
	if err := s.RecordSchedulerPeriodicFailure(ctx, job, errors.New("disk full")); err != nil {
		t.Fatalf("RecordSchedulerPeriodicFailure: %v", err)
	}
	failDetails := schedulerAudit(t, s, "scheduler_periodic_failed")
	if len(failDetails) != 1 {
		t.Fatalf("scheduler_periodic_failed audits = %d, want 1", len(failDetails))
	}
	for _, want := range []string{
		"job_type=backup", "job_id=periodic:backup", "kind=periodic", "status=pending",
		"next_run_at=2026-07-01T12:00:00Z", "last_error=disk full",
	} {
		if !strings.Contains(failDetails[0], want) {
			t.Fatalf("periodic failure audit detail %q missing %q", failDetails[0], want)
		}
	}
	// A nil cause must not panic or lose the audit event.
	if err := s.RecordSchedulerPeriodicFailure(ctx, job, nil); err != nil {
		t.Fatalf("nil cause audit: %v", err)
	}
	if got := len(schedulerAudit(t, s, "scheduler_periodic_failed")); got != 2 {
		t.Fatalf("periodic failure audits after nil cause = %d, want 2", got)
	}
	events, _ := s.St.ListAudit(ctx, 500, 0)
	for _, e := range events {
		if e.Action == "scheduler_periodic_failed" && e.ResourceID != "periodic:backup" {
			t.Fatalf("periodic failure audit resource_id = %q, want periodic:backup", e.ResourceID)
		}
	}
}

func insertSchedulerJobRow(t *testing.T, s *Service, id, jobType, status, updatedAt string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.St.DB.ExecContext(context.Background(),
		`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, jobType, "null", status, 1, "", now, updatedAt, updatedAt, "oneshot", "", nil); err != nil {
		t.Fatalf("insert scheduler_job %s: %v", id, err)
	}
}

func insertSchedulerRunRow(t *testing.T, s *Service, id, jobType, kind, status, startedAt string, finishedAt any) {
	t.Helper()
	if _, err := s.St.DB.ExecContext(context.Background(),
		`INSERT INTO scheduler_run(id,job_type,kind,started_at,finished_at,status,attempt,error,duration_ms) VALUES(?,?,?,?,?,?,?,?,?)`,
		id, jobType, kind, startedAt, finishedAt, status, 1, "", 0); err != nil {
		t.Fatalf("insert scheduler_run %s: %v", id, err)
	}
}

func TestRunRetentionPrunesSchedulerHistoryAndTracksTotals(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)

	ops := DefaultOperationsConfig()
	ops.AuditRetentionDays = 1
	ops.LogRetentionDays = 1
	ops.SchedulerRetentionDays = 3
	ops.SchedulerRunRetentionDays = 2
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	oldUpdated := now.Add(-4 * 24 * time.Hour).Format(time.RFC3339Nano)
	veryOldUpdated := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339Nano)
	recentUpdated := now.Add(-24 * time.Hour).Format(time.RFC3339Nano)

	// Oneshot terminal rows: old done/failed are pruned; recent terminal and
	// old pending survive.
	insertSchedulerJobRow(t, s, "job_ret_old_done", "source_import", "done", oldUpdated)
	insertSchedulerJobRow(t, s, "job_ret_old_failed", "distillation", "failed", veryOldUpdated)
	insertSchedulerJobRow(t, s, "job_ret_recent_done", "source_import", "done", recentUpdated)
	insertSchedulerJobRow(t, s, "job_ret_old_pending", "source_import", "pending", veryOldUpdated)

	// Periodic singleton row must survive scheduler retention even though its
	// updated_at is old: only oneshot terminal rows are pruned.
	if _, err := jobs.EnsurePeriodic(ctx, []scheduler.PeriodicType{{Type: "reconcile", Interval: fixedSchedulerInterval(24 * time.Hour)}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET updated_at=? WHERE id=?", veryOldUpdated, "periodic:reconcile"); err != nil {
		t.Fatal(err)
	}

	// scheduler_run history: two old rows (one done, one stale running) and one
	// recent row; scheduler_run_retention_days=2 keeps only the recent one.
	oldStarted := now.Add(-5 * 24 * time.Hour).Format(time.RFC3339Nano)
	oldFinished := now.Add(-5 * 24 * time.Hour).Format(time.RFC3339Nano)
	recentStarted := now.Add(-12 * time.Hour).Format(time.RFC3339Nano)
	recentFinished := now.Add(-12 * time.Hour).Format(time.RFC3339Nano)
	insertSchedulerRunRow(t, s, "run_ret_old_done", "source_import", "oneshot", "done", oldStarted, oldFinished)
	insertSchedulerRunRow(t, s, "run_ret_old_running", "reconcile", "periodic", "running", oldStarted, nil)
	insertSchedulerRunRow(t, s, "run_ret_recent", "backup", "periodic", "done", recentStarted, recentFinished)

	// One old audit row so the legacy return-value contract is exercised too.
	if err := st.InsertAudit(ctx, domain.AuditEvent{
		ID: "audit_ret_old", TS: now.Add(-5 * 24 * time.Hour).Format(time.RFC3339Nano),
		Action: "test_old", Decision: "allow",
	}); err != nil {
		t.Fatal(err)
	}

	rep, err := s.RunRetentionReport(ctx)
	if err != nil {
		t.Fatalf("RunRetentionReport: %v", err)
	}
	if rep.SchedulerJobsDeleted != 2 || rep.SchedulerRunsDeleted != 2 {
		t.Fatalf("scheduler deletions = jobs:%d runs:%d, want 2/2", rep.SchedulerJobsDeleted, rep.SchedulerRunsDeleted)
	}
	if rep.AuditRowsDeleted != 1 || rep.AuditRowsArchived != 1 || rep.AuditArchivePath == "" {
		t.Fatalf("audit report = %+v, want 1 archived/deleted with path", rep)
	}
	if rep.SchedulerRetentionDays != 3 || rep.SchedulerRunRetentionDays != 2 {
		t.Fatalf("report retention days = %d/%d, want 3/2", rep.SchedulerRetentionDays, rep.SchedulerRunRetentionDays)
	}

	jobExists := func(id string) bool {
		var n int
		if err := st.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM scheduler_job WHERE id=?", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	for _, gone := range []string{"job_ret_old_done", "job_ret_old_failed"} {
		if jobExists(gone) {
			t.Fatalf("old terminal scheduler job %s survived retention", gone)
		}
	}
	for _, kept := range []string{"job_ret_recent_done", "job_ret_old_pending", "periodic:reconcile"} {
		if !jobExists(kept) {
			t.Fatalf("scheduler job %s was incorrectly pruned", kept)
		}
	}
	var runCount int
	if err := st.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM scheduler_run").Scan(&runCount); err != nil {
		t.Fatal(err)
	}
	if runCount != 1 {
		t.Fatalf("scheduler_run rows = %d, want 1 recent", runCount)
	}

	details := schedulerAudit(t, s, "retention_cleanup")
	if len(details) != 1 {
		t.Fatalf("retention_cleanup audits = %d, want 1", len(details))
	}
	for _, want := range []string{
		"audit_deleted=1", "scheduler_job_deleted=2", "scheduler_run_deleted=2",
		"scheduler_retention_days=3", "scheduler_run_retention_days=2",
	} {
		if !strings.Contains(details[0], want) {
			t.Fatalf("retention audit detail %q missing %q", details[0], want)
		}
	}

	readTotals := func() map[string]int64 {
		t.Helper()
		raw, ok, err := st.GetSetting(ctx, "retention_deleted_totals")
		if err != nil || !ok {
			t.Fatalf("retention_deleted_totals missing: ok=%v err=%v", ok, err)
		}
		totals := map[string]int64{}
		if err := json.Unmarshal([]byte(raw), &totals); err != nil {
			t.Fatalf("parse retention_deleted_totals %q: %v", raw, err)
		}
		return totals
	}
	totals := readTotals()
	for _, table := range []string{"audit_log", "search_feedback", "search_event", "wiki_hint_event", "scheduler_job", "scheduler_run"} {
		if _, ok := totals[table]; !ok {
			t.Fatalf("retention_deleted_totals missing table %q: %+v", table, totals)
		}
	}
	if totals["audit_log"] != 1 || totals["scheduler_job"] != 2 || totals["scheduler_run"] != 2 {
		t.Fatalf("retention_deleted_totals = %+v, want audit_log=1 scheduler_job=2 scheduler_run=2", totals)
	}

	// Legacy wrapper returns the audit row count and leaves totals cumulative.
	n, err := s.RunRetention(ctx)
	if err != nil || n != 0 {
		t.Fatalf("second RunRetention = %d, err=%v, want 0,nil", n, err)
	}
	if totals = readTotals(); totals["scheduler_job"] != 2 || totals["scheduler_run"] != 2 || totals["audit_log"] != 1 {
		t.Fatalf("totals changed on no-op pass: %+v", totals)
	}

	// Runtime retention windows: raise both windows to 30 days; a 5-day-old
	// terminal row must survive, while a 40-day-old one is deleted and the
	// cumulative total advances.
	ops.SchedulerRetentionDays = 30
	ops.SchedulerRunRetentionDays = 30
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}
	insertSchedulerJobRow(t, s, "job_ret_5d_done", "source_import", "done", now.Add(-5*24*time.Hour).Format(time.RFC3339Nano))
	insertSchedulerJobRow(t, s, "job_ret_40d_done", "source_import", "done", now.Add(-40*24*time.Hour).Format(time.RFC3339Nano))
	rep2, err := s.RunRetentionReport(ctx)
	if err != nil {
		t.Fatalf("RunRetentionReport with raised windows: %v", err)
	}
	if rep2.SchedulerJobsDeleted != 1 || rep2.SchedulerRetentionDays != 30 || rep2.SchedulerRunRetentionDays != 30 {
		t.Fatalf("raised-window report = %+v, want jobs_deleted=1 days=30/30", rep2)
	}
	if !jobExists("job_ret_5d_done") {
		t.Fatal("5d terminal job pruned under 30d window")
	}
	if jobExists("job_ret_40d_done") {
		t.Fatal("40d terminal job survived 30d window")
	}
	if totals = readTotals(); totals["scheduler_job"] != 3 {
		t.Fatalf("cumulative scheduler_job total = %d, want 3", totals["scheduler_job"])
	}
}

func TestEffectivePeriodicIntervals(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)

	// Defaults.
	if got := s.EffectiveReconcileInterval(ctx); got != 5*time.Minute {
		t.Fatalf("default reconcile interval = %v", got)
	}
	if got := s.EffectivePromoteInterval(ctx); got != time.Minute {
		t.Fatalf("default promote interval = %v", got)
	}
	if got := s.EffectiveActivationMaintenanceInterval(ctx); got != time.Hour {
		t.Fatalf("default activation maintenance interval = %v", got)
	}
	if got := s.EffectiveRetentionInterval(ctx); got != 24*time.Hour {
		t.Fatalf("default retention interval = %v", got)
	}
	if got := s.EffectiveExpireInterval(ctx); got != time.Hour {
		t.Fatalf("default expire interval = %v", got)
	}
	if got := s.EffectiveWikiReconcileInterval(ctx); got != time.Hour {
		t.Fatalf("default wiki reconcile interval = %v", got)
	}
	if got := s.EffectiveBackupInterval(ctx); got != 24*time.Hour {
		t.Fatalf("default backup interval = %v", got)
	}
	if got := s.EffectiveAlertInterval(ctx); got != 30*time.Second {
		t.Fatalf("default alert interval = %v", got)
	}
	if got := s.WikiMaintenancePollInterval(ctx); got != time.Hour {
		t.Fatalf("default wiki maintenance interval = %v", got)
	}

	// Environment overrides, re-read on every call (no cached startup value).
	t.Setenv("SEAN_RECONCILE_INTERVAL", "7m")
	t.Setenv("SEAN_PROMOTE_INTERVAL", "3m")
	t.Setenv("SEAN_ACTIVATION_MAINTENANCE_INTERVAL", "2h")
	t.Setenv("SEAN_RETENTION_INTERVAL", "6h")
	t.Setenv("SEAN_EXPIRE_INTERVAL", "4h")
	t.Setenv("SEAN_WIKI_RECONCILE_INTERVAL", "5h")
	t.Setenv("SEAN_BACKUP_INTERVAL", "12h")
	t.Setenv("SEAN_ALERT_EVAL_INTERVAL", "45s")
	t.Setenv("SEAN_WIKI_MAINTENANCE_INTERVAL", "10m")
	checks := []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"reconcile", s.EffectiveReconcileInterval(ctx), 7 * time.Minute},
		{"promote", s.EffectivePromoteInterval(ctx), 3 * time.Minute},
		{"activation", s.EffectiveActivationMaintenanceInterval(ctx), 2 * time.Hour},
		{"retention", s.EffectiveRetentionInterval(ctx), 6 * time.Hour},
		{"expire", s.EffectiveExpireInterval(ctx), 4 * time.Hour},
		{"wiki_reconcile", s.EffectiveWikiReconcileInterval(ctx), 5 * time.Hour},
		{"backup", s.EffectiveBackupInterval(ctx), 12 * time.Hour},
		{"alert", s.EffectiveAlertInterval(ctx), 45 * time.Second},
		{"wiki_maintenance", s.WikiMaintenancePollInterval(ctx), 10 * time.Minute},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s interval = %v, want %v", c.name, c.got, c.want)
		}
	}
	// Invalid env values fall back to the documented default.
	t.Setenv("SEAN_RECONCILE_INTERVAL", "not-a-duration")
	if got := s.EffectiveReconcileInterval(ctx); got != 5*time.Minute {
		t.Fatalf("invalid env reconcile interval = %v, want 5m default", got)
	}
}

func TestSaveOperationsConfigReschedulesPeriodicSingleton(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_BACKUP_INTERVAL", "")
	t.Setenv("SEAN_ALERT_EVAL_INTERVAL", "")
	s, st, _ := testService(t)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	now := time.Now().UTC()
	if _, err := jobs.EnsurePeriodic(ctx, []scheduler.PeriodicType{
		{Type: "backup", Interval: fixedSchedulerInterval(24 * time.Hour)},
		{Type: "alert_eval", Interval: fixedSchedulerInterval(30 * time.Second)},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.ReschedulePendingByType(ctx, "backup", now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.ReschedulePendingByType(ctx, "alert_eval", now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = s.SaveOperationsConfig(ctx, OperationsConfig{
		BackupIntervalHours: 2, BackupKeep: 7, LogRetentionDays: 14,
		AuditRetentionDays: 30, AlertEvalSeconds: 60,
	}, "admin")
	if err != nil {
		t.Fatalf("SaveOperationsConfig: %v", err)
	}
	backup, err := jobs.Get(ctx, "periodic:backup")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(backup.NextRunAt); d < 90*time.Minute || d > 2*time.Hour+10*time.Second {
		t.Fatalf("periodic backup next_run in %v, want ~2h", d)
	}
	alert, err := jobs.Get(ctx, "periodic:alert_eval")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(alert.NextRunAt); d < 45*time.Second || d > 90*time.Second {
		t.Fatalf("periodic alert next_run in %v, want ~60s", d)
	}
}
