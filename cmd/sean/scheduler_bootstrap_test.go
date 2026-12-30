package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

func newSchedulerBootstrapEnv(t *testing.T) (*store.Store, *service.Service) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{
		DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"),
		ConfigSeed: 424242, EmbeddingDim: 32, SearchBackend: "embedded",
	}
	st, err := store.Open(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc, err := service.New(context.Background(), st, cfg)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return st, svc
}

func scalarCount(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func insertLegacySchedulerRow(t *testing.T, st *store.Store, id, jobType, status string, next, updated time.Time) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		id, jobType, "null", status, 0, "", next.UTC().Format(time.RFC3339Nano), updated.UTC().Format(time.RFC3339Nano), updated.UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("insert legacy scheduler row %s: %v", id, err)
	}
}

func TestSetupSchedulerStartupOrderAndLegacyCleanup(t *testing.T) {
	ctx := context.Background()
	st, svc := newSchedulerBootstrapEnv(t)
	now := time.Now().UTC()

	// Seed an old-version world: scheduler_job exists with legacy columns and
	// duplicate periodic chains, and no partial unique index yet.
	if _, err := scheduler.NewStore(ctx, st); err != nil {
		t.Fatalf("pre-create scheduler tables: %v", err)
	}
	if got := scalarCount(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='uq_scheduler_periodic_pending'`); got != 0 {
		t.Fatalf("NewStore must not create the partial unique index early (found %d)", got)
	}
	earliest := now.Add(-90 * time.Minute)
	for i := 0; i < 3; i++ {
		next := now.Add(time.Duration(i+1) * time.Minute)
		if i == 1 {
			next = earliest
		}
		insertLegacySchedulerRow(t, st, "legacy_reconcile_"+string(rune('a'+i)), "reconcile", "pending", next, now.Add(-time.Hour))
	}
	insertLegacySchedulerRow(t, st, "legacy_backup_a", "backup", "pending", now.Add(time.Hour), now.Add(-time.Hour))
	insertLegacySchedulerRow(t, st, "legacy_backup_b", "backup", "pending", now.Add(2*time.Hour), now.Add(-time.Hour))
	insertLegacySchedulerRow(t, st, "legacy_old_done", "source_import", "done", now.Add(-30*24*time.Hour), now.Add(-30*24*time.Hour))
	insertLegacySchedulerRow(t, st, "legacy_recent_done", "source_import", "done", now.Add(-24*time.Hour), now.Add(-24*time.Hour))
	seededRows := 7

	type snapshot struct {
		totalJobs      int
		canonical      int
		legacyPeriodic int
		uniqueIndex    int
		runTable       int
		cleanupAudits  int
	}
	var stages []string
	snaps := map[string]snapshot{}
	hooks := schedulerBootstrapHooks{Stage: func(stage string) {
		stages = append(stages, stage)
		snaps[stage] = snapshot{
			totalJobs:      scalarCount(t, st, `SELECT COUNT(*) FROM scheduler_job`),
			canonical:      scalarCount(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE kind='periodic'`),
			legacyPeriodic: scalarCount(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE job_type IN ('reconcile','backup') AND id <> ('periodic:' || job_type)`),
			uniqueIndex:    scalarCount(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='uq_scheduler_periodic_pending'`),
			runTable:       scalarCount(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='scheduler_run'`),
			cleanupAudits:  scalarCount(t, st, `SELECT COUNT(*) FROM audit_log WHERE action='scheduler_legacy_cleanup'`),
		}
	}}

	exec, err := setupScheduler(ctx, st, svc, hooks)
	if err != nil {
		t.Fatalf("setupScheduler: %v", err)
	}
	wantStages := []string{"store_ready", "periodic_registered", "legacy_consolidated", "periodic_ensured", "constraint_ensured", "ready"}
	if len(stages) != len(wantStages) {
		t.Fatalf("stages = %v, want %v", stages, wantStages)
	}
	for i, want := range wantStages {
		if stages[i] != want {
			t.Fatalf("stage[%d] = %q, want %q (all=%v)", i, stages[i], want, stages)
		}
	}

	// NewStore creates tables/columns/normal indexes only; run history table is
	// present, but the skeleton is otherwise untouched before migration.
	s := snaps["store_ready"]
	if s.runTable != 1 || s.uniqueIndex != 0 || s.totalJobs != seededRows || s.legacyPeriodic != 5 {
		t.Fatalf("store_ready snapshot = %+v", s)
	}
	// Registering periodic jobs must not mutate the database yet.
	s = snaps["periodic_registered"]
	if s.totalJobs != seededRows || s.canonical != 0 || s.uniqueIndex != 0 || s.cleanupAudits != 0 {
		t.Fatalf("periodic_registered snapshot = %+v", s)
	}
	// Consolidation merges legacy chains and creates the 9 canonical rows, but
	// the unique index is still deferred.
	s = snaps["legacy_consolidated"]
	if s.legacyPeriodic != 0 || s.canonical != 9 || s.uniqueIndex != 0 || s.cleanupAudits != 0 {
		t.Fatalf("legacy_consolidated snapshot = %+v", s)
	}
	// EnsurePeriodic is idempotent and still before the constraint.
	s = snaps["periodic_ensured"]
	if s.canonical != 9 || s.uniqueIndex != 0 || s.legacyPeriodic != 0 {
		t.Fatalf("periodic_ensured snapshot = %+v", s)
	}
	// The partial unique index is created last.
	s = snaps["constraint_ensured"]
	if s.uniqueIndex != 1 || s.canonical != 9 {
		t.Fatalf("constraint_ensured snapshot = %+v", s)
	}
	// Ready: legacy cleanup audit written; cleanup pruned the 30-day old
	// terminal row (default scheduler_retention_days=7) but kept the recent one.
	s = snaps["ready"]
	if s.cleanupAudits != 1 || s.runTable != 1 {
		t.Fatalf("ready snapshot = %+v", s)
	}

	// Exactly the 9 existing periodic types are registered; lance_maintenance is
	// intentionally left for the lead to register after merge.
	types := exec.PeriodicTypes()
	wantTypes := []string{
		"reconcile", "promote_observations", "activation_maintenance", "retention", "expire_knowledge",
		"wiki_reconcile", "backup", "alert_eval", "wiki_maintenance",
	}
	if len(types) != len(wantTypes) {
		t.Fatalf("registered periodic types = %d, want %d: %+v", len(types), len(wantTypes), types)
	}
	for i, want := range wantTypes {
		if types[i].Type != want || types[i].Interval == nil {
			t.Fatalf("periodic type[%d] = %+v, want %s with interval", i, types[i], want)
		}
	}
	for _, pt := range types {
		if pt.Type == "lance_maintenance" {
			t.Fatal("lance_maintenance must not be registered by this branch")
		}
	}

	jobs, err := svc.Sched.ListPeriodicJobs(ctx)
	if err != nil {
		t.Fatalf("ListPeriodicJobs: %v", err)
	}
	if len(jobs) != 9 {
		t.Fatalf("canonical periodic rows = %d, want 9", len(jobs))
	}
	for _, j := range jobs {
		if j.ID != scheduler.PeriodicID(j.Type) || j.Kind != scheduler.KindPeriodic || j.Status != scheduler.StatusPending {
			t.Fatalf("unexpected canonical row: %+v", j)
		}
	}
	reconcile, err := svc.Sched.Get(ctx, "periodic:reconcile")
	if err != nil {
		t.Fatal(err)
	}
	if !reconcile.NextRunAt.Equal(earliest) {
		t.Fatalf("reconcile next_run_at = %v, want earliest legacy pending %v", reconcile.NextRunAt, earliest)
	}
	if _, err := svc.Sched.Get(ctx, "legacy_recent_done"); err != nil {
		t.Fatalf("recent oneshot terminal row was pruned: %v", err)
	}
	if _, err := svc.Sched.Get(ctx, "legacy_old_done"); err == nil {
		t.Fatal("old oneshot terminal row survived startup cleanup")
	}

	// The partial unique index rejects duplicate periodic chains after startup.
	if _, err := st.DB.ExecContext(ctx,
		`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		"dup_after_startup", "reconcile", "null", "pending", 0, "", now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), "periodic", "", nil); err == nil {
		t.Fatal("unique index allowed duplicate periodic row after startup")
	}

	// The legacy cleanup audit records the migration counts.
	var detail string
	if err := st.DB.QueryRowContext(ctx, `SELECT detail FROM audit_log WHERE action='scheduler_legacy_cleanup'`).Scan(&detail); err != nil {
		t.Fatalf("read cleanup audit: %v", err)
	}
	for _, want := range []string{"deleted_rows=5", "retained_periodic_rows=9", "created_periodic_rows=9", "pruned_terminal_rows=1"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("cleanup audit detail %q missing %q", detail, want)
		}
	}
}

func TestSetupSchedulerAbortsOnLegacyRunningRow(t *testing.T) {
	ctx := context.Background()
	st, svc := newSchedulerBootstrapEnv(t)
	now := time.Now().UTC()
	if _, err := scheduler.NewStore(ctx, st); err != nil {
		t.Fatal(err)
	}
	insertLegacySchedulerRow(t, st, "legacy_running", "reconcile", "running", now, now)
	insertLegacySchedulerRow(t, st, "legacy_pending", "reconcile", "pending", now, now)

	exec, err := setupScheduler(ctx, st, svc, schedulerBootstrapHooks{})
	if err == nil {
		t.Fatal("setupScheduler should abort while a legacy periodic row is running")
	}
	if exec != nil {
		t.Fatalf("executor returned despite abort: %+v", exec)
	}
	if !strings.Contains(err.Error(), "stop old instances") {
		t.Fatalf("abort error should instruct stopping old instances: %v", err)
	}
	if got := scalarCount(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE id IN ('legacy_running','legacy_pending')`); got != 2 {
		t.Fatalf("legacy rows changed despite abort: %d remain", got)
	}
	if got := scalarCount(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE kind='periodic'`); got != 0 {
		t.Fatalf("canonical rows created despite abort: %d", got)
	}
	if got := scalarCount(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='uq_scheduler_periodic_pending'`); got != 0 {
		t.Fatalf("constraint created despite abort: %d", got)
	}
	if got := scalarCount(t, st, `SELECT COUNT(*) FROM audit_log WHERE action='scheduler_legacy_cleanup'`); got != 0 {
		t.Fatalf("cleanup audit written despite abort: %d", got)
	}
}

func TestSetupSchedulerRunHistorySwitchIsRuntime(t *testing.T) {
	ctx := context.Background()
	st, svc := newSchedulerBootstrapEnv(t)

	ops := service.DefaultOperationsConfig()
	ops.SchedulerRunHistoryEnabled = false
	if _, err := svc.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatalf("disable run history: %v", err)
	}
	exec, err := setupScheduler(ctx, st, svc, schedulerBootstrapHooks{})
	if err != nil {
		t.Fatalf("setupScheduler: %v", err)
	}
	payload, _ := json.Marshal(service.ImportJobPayload{JobID: "missing_disabled"})
	offJob := &scheduler.Job{Type: "source_import", Payload: payload, NextRunAt: time.Now().UTC().Add(-time.Second)}
	if err := svc.Sched.Enqueue(ctx, offJob); err != nil {
		t.Fatal(err)
	}
	if n, err := exec.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("disabled-run ProcessOnce: n=%d err=%v", n, err)
	}
	if got := scalarCount(t, st, `SELECT COUNT(*) FROM scheduler_run`); got != 0 {
		t.Fatalf("scheduler_run rows while history disabled = %d, want 0", got)
	}

	// Toggle the persisted setting on: the very next claim reads it at runtime
	// and records history (no restart needed).
	ops.SchedulerRunHistoryEnabled = true
	if _, err := svc.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatalf("enable run history: %v", err)
	}
	onPayload, _ := json.Marshal(service.ImportJobPayload{JobID: "missing_enabled"})
	onJob := &scheduler.Job{Type: "source_import", Payload: onPayload, NextRunAt: time.Now().UTC().Add(-time.Second)}
	if err := svc.Sched.Enqueue(ctx, onJob); err != nil {
		t.Fatal(err)
	}
	if n, err := exec.ProcessOnce(ctx); err != nil || n < 1 {
		t.Fatalf("enabled-run ProcessOnce: n=%d err=%v", n, err)
	}
	if got := scalarCount(t, st, `SELECT COUNT(*) FROM scheduler_run WHERE job_type='source_import'`); got < 1 {
		t.Fatalf("scheduler_run rows after enabling history = %d, want >= 1", got)
	}
}
