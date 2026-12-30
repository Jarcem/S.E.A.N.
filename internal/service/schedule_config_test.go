package service

import (
	"context"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/scheduler"
)

func TestSaveOperationsConfigReschedulesPendingJobs(t *testing.T) {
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
	if err := jobs.Enqueue(ctx, &scheduler.Job{ID: "job_backup_cfg", Type: "backup", NextRunAt: now.Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := jobs.Enqueue(ctx, &scheduler.Job{ID: "job_alert_cfg", Type: "alert_eval", NextRunAt: now.Add(30 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	_, err = s.SaveOperationsConfig(ctx, OperationsConfig{
		BackupIntervalHours: 2, BackupKeep: 7, LogRetentionDays: 14,
		AuditRetentionDays: 30, AlertEvalSeconds: 60,
	}, "admin")
	if err != nil {
		t.Fatalf("SaveOperationsConfig: %v", err)
	}
	backup, err := jobs.Get(ctx, "job_backup_cfg")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(backup.NextRunAt); d < 90*time.Minute || d > 2*time.Hour+10*time.Second {
		t.Fatalf("backup next_run in %v, want ~2h (hot-reloaded backup_interval_hours)", d)
	}
	alert, err := jobs.Get(ctx, "job_alert_cfg")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(alert.NextRunAt); d < 45*time.Second || d > 90*time.Second {
		t.Fatalf("alert next_run in %v, want ~60s (hot-reloaded alert_eval_seconds)", d)
	}
}

func TestWikiPlanSavesRescheduleMaintenanceAndPollInterval(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_WIKI_MAINTENANCE_INTERVAL", "")
	s, st, _ := testService(t)
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	s.AttachScheduler(jobs)
	if err := jobs.Enqueue(ctx, &scheduler.Job{ID: "job_wiki_cfg", Type: "wiki_maintenance", NextRunAt: time.Now().UTC().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	plan := DefaultWikiMaintenancePlan("domain-cfg")
	plan.IntervalMinutes = 5
	if _, err := s.SaveWikiMaintenancePlan(ctx, plan, "admin"); err != nil {
		t.Fatalf("SaveWikiMaintenancePlan: %v", err)
	}
	job, err := jobs.Get(ctx, "job_wiki_cfg")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(job.NextRunAt); d < 4*time.Minute || d > 5*time.Minute+10*time.Second {
		t.Fatalf("wiki maintenance next_run in %v, want ~5m", d)
	}
	if got := s.WikiMaintenancePollInterval(ctx); got != 5*time.Minute {
		t.Fatalf("WikiMaintenancePollInterval = %v, want 5m", got)
	}
	// Disabling the only plan must stop constraining the poll cadence and move
	// the pending job back to the default hourly cadence.
	plan.Enabled = false
	if _, err := s.SaveWikiMaintenancePlan(ctx, plan, "admin"); err != nil {
		t.Fatalf("save disabled plan: %v", err)
	}
	if got := s.WikiMaintenancePollInterval(ctx); got != time.Hour {
		t.Fatalf("poll interval with disabled plan = %v, want 1h", got)
	}
	job, _ = jobs.Get(ctx, "job_wiki_cfg")
	if d := time.Until(job.NextRunAt); d < 50*time.Minute || d > time.Hour+10*time.Second {
		t.Fatalf("wiki maintenance next_run after disable = %v, want ~1h", d)
	}
}
