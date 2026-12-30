package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/store"
)

func fixedInterval(d time.Duration) func(context.Context) time.Duration {
	return func(context.Context) time.Duration { return d }
}

func mustEnsurePeriodic(t *testing.T, ctx context.Context, s *Store, types []PeriodicType, now time.Time) EnsurePeriodicResult {
	t.Helper()
	res, err := s.EnsurePeriodic(ctx, types, now)
	if err != nil {
		t.Fatalf("EnsurePeriodic: %v", err)
	}
	return res
}

func rawInsertLegacyJob(t *testing.T, s *Store, id, jobType, status, nextRunAt, updatedAt string) {
	t.Helper()
	// Old rows predate kind/run_token/lease_until; omit those columns so the
	// defaults (kind='oneshot', run_token='', lease_until NULL) apply.
	if _, err := s.db.ExecContext(context.Background(),
		`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		id, jobType, "null", status, 0, "", nextRunAt, updatedAt, updatedAt); err != nil {
		t.Fatalf("insert legacy row %s: %v", id, err)
	}
}

func TestEnsurePeriodicIdempotentAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	types := []PeriodicType{
		{Type: "reconcile", Interval: fixedInterval(5 * time.Minute)},
		{Type: "backup", Interval: fixedInterval(24 * time.Hour)},
		{Type: "alert_eval", Interval: fixedInterval(30 * time.Second)},
	}
	res := mustEnsurePeriodic(t, ctx, s, types, t0)
	if res.Created != 3 || res.Existing != 0 {
		t.Fatalf("first ensure = %+v, want created=3 existing=0", res)
	}
	jobs, err := s.ListPeriodicJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("periodic rows = %d, want 3", len(jobs))
	}
	wantIntervals := map[string]time.Duration{"reconcile": 5 * time.Minute, "backup": 24 * time.Hour, "alert_eval": 30 * time.Second}
	for _, j := range jobs {
		if j.ID != PeriodicID(j.Type) {
			t.Fatalf("periodic id = %q, want %q", j.ID, PeriodicID(j.Type))
		}
		if j.Kind != KindPeriodic || j.Status != StatusPending || j.Attempt != 0 {
			t.Fatalf("unexpected periodic row: %+v", j)
		}
		if j.RunToken != "" || j.LeaseUntil != nil {
			t.Fatalf("new periodic row has lease/token: %+v", j)
		}
		if !j.NextRunAt.Equal(t0.Add(wantIntervals[j.Type])) {
			t.Fatalf("%s next_run_at = %v, want %v", j.Type, j.NextRunAt, t0.Add(wantIntervals[j.Type]))
		}
	}

	// A pending reschedule (as done when ops config changes) must survive a
	// restart: EnsurePeriodic never overwrites an existing next_run_at.
	custom := t0.Add(3 * time.Hour)
	if n, err := s.ReschedulePendingByType(ctx, "backup", custom); err != nil || n != 1 {
		t.Fatalf("reschedule backup: n=%d err=%v", n, err)
	}

	// Simulate restarting the process: reopen the scheduler store on the same
	// underlying DB, re-ensure several times and re-apply the constraint.
	for i := 0; i < 4; i++ {
		s2, err := NewStore(ctx, &store.Store{DB: s.db, Backend: s.backend})
		if err != nil {
			t.Fatalf("reopen store: %v", err)
		}
		res2 := mustEnsurePeriodic(t, ctx, s2, types, t0.Add(time.Duration(i+1)*time.Hour))
		if res2.Created != 0 || res2.Existing != 3 {
			t.Fatalf("restart %d ensure = %+v, want created=0 existing=3", i, res2)
		}
		if err := s2.EnsurePeriodicConstraint(ctx); err != nil {
			t.Fatalf("restart %d constraint: %v", i, err)
		}
	}
	if err := s.EnsurePeriodicConstraint(ctx); err != nil {
		t.Fatalf("idempotent constraint: %v", err)
	}
	jobs, _ = s.ListPeriodicJobs(ctx)
	if len(jobs) != 3 {
		t.Fatalf("periodic rows after restarts = %d, want 3", len(jobs))
	}
	backup, err := s.Get(ctx, "periodic:backup")
	if err != nil {
		t.Fatal(err)
	}
	if !backup.NextRunAt.Equal(custom) {
		t.Fatalf("backup next_run_at after restarts = %v, want preserved %v", backup.NextRunAt, custom)
	}
	var total int
	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM scheduler_job").Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("scheduler_job rows = %d, want 3", total)
	}

	// Verify the defensive partial unique index actually rejects a second
	// periodic chain for the same type.
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		"duplicate_reconcile", "reconcile", "null", "pending", 0, "", formatTime(t0), formatTime(t0), formatTime(t0), KindPeriodic, "", nil); err == nil {
		t.Fatal("partial unique index allowed a second periodic pending row")
	}
}

func TestConsolidateLegacyPeriodicMergesChainsAndPrunesTerminal(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-7 * 24 * time.Hour)
	types := []PeriodicType{
		{Type: "reconcile", Interval: fixedInterval(5 * time.Minute)},
		{Type: "backup", Interval: fixedInterval(24 * time.Hour)},
		{Type: "alert_eval", Interval: fixedInterval(30 * time.Second)},
	}

	// Seed a legacy world: 30-40 duplicate pending chains per periodic type,
	// old periodic done/failed history, terminal oneshot history and a
	// canonical backup row that already exists and must be preserved.
	earliestReconcile := now.Add(-2 * time.Hour)
	reconcileLegacy := 0
	for i := 0; i < 42; i++ {
		next := now.Add(time.Duration(i) * time.Minute)
		if i == 17 {
			next = earliestReconcile
		}
		rawInsertLegacyJob(t, s, "legacy_rec_"+itoa(i), "reconcile", "pending", formatTime(next), formatTime(now.Add(-time.Hour)))
		reconcileLegacy++
	}
	// Legacy periodic history rows (done/failed) must also be removed by the
	// consolidation, not merely pruned by age.
	rawInsertLegacyJob(t, s, "legacy_rec_done", "reconcile", "done", formatTime(now.Add(-30*time.Minute)), formatTime(now.Add(-10*time.Minute)))
	rawInsertLegacyJob(t, s, "legacy_rec_failed", "reconcile", "failed", formatTime(now.Add(-20*time.Minute)), formatTime(now.Add(-5*time.Minute)))
	reconcileLegacy += 2

	backupLegacy := 0
	for i := 0; i < 31; i++ {
		rawInsertLegacyJob(t, s, "legacy_bak_"+itoa(i), "backup", "pending", formatTime(now.Add(time.Duration(i+1)*time.Hour)), formatTime(now.Add(-time.Hour)))
		backupLegacy++
	}
	rawInsertLegacyJob(t, s, "legacy_bak_failed", "backup", "failed", formatTime(now.Add(-4*time.Hour)), formatTime(now.Add(-3*time.Hour)))
	backupLegacy++

	alertLegacy := 0
	for i := 0; i < 35; i++ {
		// No legacy pending alert_eval chain: its canonical row must fall back
		// to now+interval. These historical rows still count as legacy cleanup.
		rawInsertLegacyJob(t, s, "legacy_alert_"+itoa(i), "alert_eval", "done", formatTime(now.Add(time.Duration(i+1)*time.Second)), formatTime(now.Add(-time.Hour)))
		alertLegacy++
	}

	// Existing canonical backup row with a custom next_run_at (must be kept).
	if err := s.Enqueue(ctx, &Job{ID: "periodic:backup", Type: "backup", Kind: KindPeriodic, NextRunAt: now.Add(10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	existingBackupNext := now.Add(10 * time.Minute)

	// Oneshot jobs: old terminal rows past cutoff should be pruned; recent
	// terminal, pending and periodic rows must survive.
	rawInsertLegacyJob(t, s, "oneshot_old_done", "source_import", "done", formatTime(now.Add(-10*24*time.Hour)), formatTime(cutoff.Add(-72*time.Hour)))
	rawInsertLegacyJob(t, s, "oneshot_old_failed", "distillation", "failed", formatTime(now.Add(-10*24*time.Hour)), formatTime(cutoff.Add(-48*time.Hour)))
	rawInsertLegacyJob(t, s, "oneshot_recent_done", "source_import", "done", formatTime(now.Add(-24*time.Hour)), formatTime(cutoff.Add(24*time.Hour)))
	rawInsertLegacyJob(t, s, "oneshot_pending_old", "source_import", "pending", formatTime(now.Add(2*time.Hour)), formatTime(cutoff.Add(-24*time.Hour)))

	res, err := s.ConsolidateLegacyPeriodic(ctx, types, now, WithTerminalBefore(cutoff), WithBatchSize(7))
	if err != nil {
		t.Fatalf("ConsolidateLegacyPeriodic: %v", err)
	}
	wantLegacy := int64(reconcileLegacy + backupLegacy + alertLegacy)
	if res.PeriodicTypes != 3 || res.DeletedLegacyRows != wantLegacy {
		t.Fatalf("deleted legacy = %d (types=%d), want %d", res.DeletedLegacyRows, res.PeriodicTypes, wantLegacy)
	}
	if res.CreatedPeriodicRows != 2 || res.KeptPeriodicRows != 1 || res.RetainedPeriodicRows != 3 {
		t.Fatalf("periodic result created=%d kept=%d retained=%d, want 2/1/3", res.CreatedPeriodicRows, res.KeptPeriodicRows, res.RetainedPeriodicRows)
	}
	if res.PrunedTerminalRows != 2 {
		t.Fatalf("pruned terminal = %d, want 2", res.PrunedTerminalRows)
	}
	if res.Batches < 2 {
		t.Fatalf("batches = %d, want multiple batches with batch size 7", res.Batches)
	}

	jobs, err := s.ListPeriodicJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("periodic rows after consolidation = %d, want 3", len(jobs))
	}
	byType := map[string]Job{}
	for _, j := range jobs {
		byType[j.Type] = j
	}
	if !byType["reconcile"].NextRunAt.Equal(earliestReconcile) {
		t.Fatalf("reconcile next_run_at = %v, want earliest legacy pending %v", byType["reconcile"].NextRunAt, earliestReconcile)
	}
	if !byType["backup"].NextRunAt.Equal(existingBackupNext) {
		t.Fatalf("backup next_run_at = %v, want preserved canonical %v", byType["backup"].NextRunAt, existingBackupNext)
	}
	if !byType["alert_eval"].NextRunAt.Equal(now.Add(30 * time.Second)) {
		t.Fatalf("alert_eval next_run_at = %v, want now+interval", byType["alert_eval"].NextRunAt)
	}
	for typ, j := range byType {
		if j.ID != PeriodicID(typ) || j.Kind != KindPeriodic || j.Status != StatusPending {
			t.Fatalf("unexpected canonical %s row: %+v", typ, j)
		}
	}
	for _, gone := range []string{"legacy_rec_0", "legacy_rec_17", "legacy_rec_done", "legacy_rec_failed", "legacy_bak_0", "legacy_bak_failed", "legacy_alert_0", "oneshot_old_done", "oneshot_old_failed"} {
		if _, err := s.Get(ctx, gone); !errors.Is(err, ErrNotFound) {
			t.Fatalf("legacy row %s still exists (err=%v)", gone, err)
		}
	}
	for _, kept := range []string{"oneshot_recent_done", "oneshot_pending_old"} {
		if _, err := s.Get(ctx, kept); err != nil {
			t.Fatalf("row %s should survive consolidation: %v", kept, err)
		}
	}

	// Idempotent second pass: nothing deleted or created, canonical rows kept.
	res2, err := s.ConsolidateLegacyPeriodic(ctx, types, now, WithTerminalBefore(cutoff), WithBatchSize(7))
	if err != nil {
		t.Fatalf("second ConsolidateLegacyPeriodic: %v", err)
	}
	if res2.DeletedLegacyRows != 0 || res2.CreatedPeriodicRows != 0 || res2.KeptPeriodicRows != 3 || res2.PrunedTerminalRows != 0 || res2.RetainedPeriodicRows != 3 {
		t.Fatalf("idempotent result = %+v", res2)
	}
	jobs, _ = s.ListPeriodicJobs(ctx)
	if len(jobs) != 3 {
		t.Fatalf("periodic rows after second pass = %d, want 3", len(jobs))
	}
	rec, _ := s.Get(ctx, "periodic:reconcile")
	if !rec.NextRunAt.Equal(earliestReconcile) {
		t.Fatalf("reconcile next_run_at changed on idempotent pass: %v", rec.NextRunAt)
	}
	// The constraint can now be applied safely.
	if err := s.EnsurePeriodicConstraint(ctx); err != nil {
		t.Fatalf("EnsurePeriodicConstraint after consolidation: %v", err)
	}
}

func TestConsolidateLegacyPeriodicAbortsOnRunningLegacyRow(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	types := []PeriodicType{{Type: "reconcile", Interval: fixedInterval(5 * time.Minute)}}
	rawInsertLegacyJob(t, s, "legacy_pending", "reconcile", "pending", formatTime(now), formatTime(now))
	rawInsertLegacyJob(t, s, "legacy_running", "reconcile", "running", formatTime(now), formatTime(now))

	if _, err := s.ConsolidateLegacyPeriodic(ctx, types, now); err == nil {
		t.Fatal("consolidation should abort while a legacy periodic row is running")
	} else if !strings.Contains(err.Error(), "running") || !strings.Contains(err.Error(), "stop old instances") {
		t.Fatalf("abort error should explain running old instance: %v", err)
	}
	// Nothing may be deleted or created when the migration aborts.
	if _, err := s.Get(ctx, "legacy_pending"); err != nil {
		t.Fatalf("pending legacy row was deleted despite abort: %v", err)
	}
	if _, err := s.Get(ctx, "legacy_running"); err != nil {
		t.Fatalf("running legacy row was deleted despite abort: %v", err)
	}
	if jobs, _ := s.ListPeriodicJobs(ctx); len(jobs) != 0 {
		t.Fatalf("canonical rows created despite abort: %+v", jobs)
	}

	// Once the old instance is stopped, consolidation succeeds.
	if _, err := s.db.ExecContext(ctx, "UPDATE scheduler_job SET status='failed' WHERE id=?", "legacy_running"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsolidateLegacyPeriodic(ctx, types, now); err != nil {
		t.Fatalf("consolidation after old instance stopped: %v", err)
	}
	job, err := s.Get(ctx, "periodic:reconcile")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusPending || job.Kind != KindPeriodic {
		t.Fatalf("canonical row = %+v", job)
	}

	// A running canonical row belongs to the new single-row model (for example
	// another same-version instance or a crashed process awaiting lease
	// recovery) and must not block a restart/migration.
	if _, err := s.db.ExecContext(ctx, "UPDATE scheduler_job SET status='running', attempt=1, run_token='tok', lease_until=? WHERE id=?", formatTime(now.Add(30*time.Second)), "periodic:reconcile"); err != nil {
		t.Fatal(err)
	}
	res, err := s.ConsolidateLegacyPeriodic(ctx, types, now)
	if err != nil {
		t.Fatalf("canonical running row should not abort consolidation: %v", err)
	}
	if res.KeptPeriodicRows != 1 || res.DeletedLegacyRows != 0 {
		t.Fatalf("unexpected result with canonical running row: %+v", res)
	}
	job, _ = s.Get(ctx, "periodic:reconcile")
	if job.Status != StatusRunning || job.RunToken != "tok" {
		t.Fatalf("consolidation modified canonical running row: %+v", job)
	}
}

func TestConsolidateLegacyPeriodicLargeCleanup(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2026, 2, 10, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-7 * 24 * time.Hour)
	types := []PeriodicType{{Type: "reconcile", Interval: fixedInterval(5 * time.Minute)}}
	const legacyRows = 2400
	const terminalRows = 1300
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ins, err := tx.PrepareContext(ctx, `INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < legacyRows; i++ {
		if _, err := ins.ExecContext(ctx, "legacy_big_"+itoa(i), "reconcile", "null", "pending", 0, "", formatTime(now.Add(time.Duration(i)*time.Second)), formatTime(now), formatTime(now)); err != nil {
			t.Fatalf("insert legacy %d: %v", i, err)
		}
	}
	for i := 0; i < terminalRows; i++ {
		status := "done"
		if i%2 == 1 {
			status = "failed"
		}
		if _, err := ins.ExecContext(ctx, "oneshot_big_"+itoa(i), "source_import", "null", status, 1, "", formatTime(now), formatTime(cutoff.Add(-time.Hour)), formatTime(cutoff.Add(-time.Hour))); err != nil {
			t.Fatalf("insert terminal %d: %v", i, err)
		}
	}
	if err := ins.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	res, err := s.ConsolidateLegacyPeriodic(ctx, types, now, WithTerminalBefore(cutoff), WithBatchSize(500))
	if err != nil {
		t.Fatalf("ConsolidateLegacyPeriodic large: %v", err)
	}
	if res.DeletedLegacyRows != legacyRows || res.PrunedTerminalRows != terminalRows || res.CreatedPeriodicRows != 1 {
		t.Fatalf("large cleanup result = %+v", res)
	}
	if res.Batches < 2 {
		t.Fatalf("expected batched deletes, got batches=%d", res.Batches)
	}
	var remaining int
	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM scheduler_job").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("remaining rows = %d, want 1 canonical periodic row", remaining)
	}
}

func itoa(i int) string {
	// small non-negative ints only
	if i == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[pos:])
}

func TestPeriodicSuccessUsesFreshInterval(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	var intervalNanos atomic.Int64
	intervalNanos.Store(int64(5 * time.Minute))
	ex := NewExecutor(s, Config{
		MaxAttempts:       2,
		BaseBackoff:       2 * time.Second,
		MaxBackoff:        10 * time.Second,
		StaleRunningAfter: 30 * time.Second,
		Now:               clock.Now,
	})
	var calls atomic.Int32
	ex.RegisterPeriodic(PeriodicSpec{
		Type:     "reconcile",
		Interval: func(context.Context) time.Duration { return time.Duration(intervalNanos.Load()) },
		Handler: func(ctx context.Context, payload json.RawMessage) error {
			calls.Add(1)
			return nil
		},
	})
	types := ex.PeriodicTypes()
	if len(types) != 1 || types[0].Type != "reconcile" {
		t.Fatalf("PeriodicTypes = %+v", types)
	}
	mustEnsurePeriodic(t, ctx, s, types, clock.Now())
	if n, err := s.ReschedulePendingByType(ctx, "reconcile", clock.Now()); err != nil || n != 1 {
		t.Fatalf("make due: n=%d err=%v", n, err)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("run 1: n=%d err=%v", n, err)
	}
	job, err := s.Get(ctx, "periodic:reconcile")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusPending || job.Attempt != 0 || job.LastError != "" || job.RunToken != "" || job.LeaseUntil != nil {
		t.Fatalf("periodic row after success = %+v", job)
	}
	if want := clock.Now().Add(5 * time.Minute); !job.NextRunAt.Equal(want) {
		t.Fatalf("next_run_at after success = %v, want %v", job.NextRunAt, want)
	}
	// The run history row records the successful attempt.
	runs, err := s.ListRecentRuns(ctx, "reconcile", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs after success = %+v err=%v", runs, err)
	}
	if runs[0].Status != RunStatusDone || runs[0].Attempt != 1 || runs[0].Kind != KindPeriodic {
		t.Fatalf("run after success = %+v", runs[0])
	}

	// Change the interval and advance exactly 5m: completion must read the new
	// interval (10m), not the one that was active when the row was scheduled.
	clock.Advance(5 * time.Minute)
	intervalNanos.Store(int64(10 * time.Minute))
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("run 2: n=%d err=%v", n, err)
	}
	job, _ = s.Get(ctx, "periodic:reconcile")
	if want := clock.Now().Add(10 * time.Minute); !job.NextRunAt.Equal(want) {
		t.Fatalf("next_run_at after interval change = %v, want %v", job.NextRunAt, want)
	}
	if calls.Load() != 2 {
		t.Fatalf("handler calls = %d, want 2", calls.Load())
	}
	if jobs, _ := s.ListPeriodicJobs(ctx); len(jobs) != 1 {
		t.Fatalf("periodic rows = %d, want 1", len(jobs))
	}
}

func TestPeriodicHotReloadOnlyChangesPendingAndCompletionUsesNewInterval(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	var intervalNanos atomic.Int64
	intervalNanos.Store(int64(5 * time.Minute))
	ex := NewExecutor(s, Config{
		MaxAttempts:       2,
		BaseBackoff:       time.Second,
		MaxBackoff:        time.Second,
		StaleRunningAfter: 30 * time.Second,
		Now:               clock.Now,
	})
	entered := make(chan struct{})
	release := make(chan struct{})
	ex.RegisterPeriodic(PeriodicSpec{
		Type:     "backup",
		Interval: func(context.Context) time.Duration { return time.Duration(intervalNanos.Load()) },
		Handler: func(ctx context.Context, payload json.RawMessage) error {
			close(entered)
			<-release
			return nil
		},
	})
	mustEnsurePeriodic(t, ctx, s, ex.PeriodicTypes(), clock.Now())
	if n, err := s.ReschedulePendingByType(ctx, "backup", clock.Now()); err != nil || n != 1 {
		t.Fatalf("make due: n=%d err=%v", n, err)
	}
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		_, runErr = ex.ProcessOnce(ctx)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not start")
	}
	running, _ := s.Get(ctx, "periodic:backup")
	if running.Status != StatusRunning || running.RunToken == "" || running.LeaseUntil == nil {
		t.Fatalf("expected running periodic job with token/lease: %+v", running)
	}
	if !running.NextRunAt.Equal(clock.Now()) {
		t.Fatalf("running next_run_at = %v, want original %v", running.NextRunAt, clock.Now())
	}
	if chains, err := s.CountPendingPeriodicChainsByType(ctx); err != nil || chains["backup"] != 0 {
		t.Fatalf("pending periodic chains while running = %+v err=%v, want backup=0", chains, err)
	}
	if chains, err := s.CountPendingChainsByType(ctx); err != nil || chains["backup"] != 0 {
		t.Fatalf("pending chains while running = %+v err=%v, want backup=0", chains, err)
	}

	// Config hot update while running: ReschedulePendingByType must not touch
	// the running row (0 rows affected), only pending rows.
	intervalNanos.Store(int64(10 * time.Minute))
	newPending := clock.Now().Add(30 * time.Minute)
	if n, err := s.ReschedulePendingByType(ctx, "backup", newPending); err != nil || n != 0 {
		t.Fatalf("reschedule while running: n=%d err=%v, want 0 rows", n, err)
	}
	stillRunning, _ := s.Get(ctx, "periodic:backup")
	if stillRunning.Status != StatusRunning || !stillRunning.NextRunAt.Equal(clock.Now()) {
		t.Fatalf("running row was modified by pending reschedule: %+v", stillRunning)
	}
	close(release)
	<-done
	if runErr != nil {
		t.Fatalf("ProcessOnce: %v", runErr)
	}
	job, _ := s.Get(ctx, "periodic:backup")
	if job.Status != StatusPending || job.Attempt != 0 {
		t.Fatalf("job after hot reloaded completion = %+v", job)
	}
	if want := clock.Now().Add(10 * time.Minute); !job.NextRunAt.Equal(want) {
		t.Fatalf("next_run_at after running completion = %v, want new interval %v", job.NextRunAt, want)
	}

	// Once pending, a config save reschedules the single row immediately.
	if n, err := s.ReschedulePendingByType(ctx, "backup", newPending); err != nil || n != 1 {
		t.Fatalf("reschedule pending: n=%d err=%v", n, err)
	}
	job, _ = s.Get(ctx, "periodic:backup")
	if !job.NextRunAt.Equal(newPending) {
		t.Fatalf("pending next_run_at = %v, want %v", job.NextRunAt, newPending)
	}
}

func TestPeriodicFailureBackoffThenKeepAlive(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	var handlerCalls atomic.Int32
	var failures []Job
	var failureErrs []error
	ex := NewExecutor(s, Config{
		MaxAttempts:       2,
		BaseBackoff:       2 * time.Second,
		MaxBackoff:        10 * time.Second,
		StaleRunningAfter: 30 * time.Second,
		Now:               clock.Now,
		OnPeriodicFailure: func(ctx context.Context, job Job, cause error) {
			failures = append(failures, job)
			failureErrs = append(failureErrs, cause)
		},
	})
	ex.RegisterPeriodic(PeriodicSpec{
		Type:     "reconcile",
		Interval: fixedInterval(5 * time.Minute),
		Handler: func(ctx context.Context, payload json.RawMessage) error {
			handlerCalls.Add(1)
			return errors.New("boom periodic")
		},
	})
	mustEnsurePeriodic(t, ctx, s, ex.PeriodicTypes(), clock.Now())
	clock.Advance(5 * time.Minute) // now due
	firstRunAt := clock.Now()

	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt 1: n=%d err=%v", n, err)
	}
	job, _ := s.Get(ctx, "periodic:reconcile")
	if job.Status != StatusPending || job.Attempt != 1 || job.LastError != "boom periodic" {
		t.Fatalf("after attempt 1: %+v", job)
	}
	if want := firstRunAt.Add(2 * time.Second); !job.NextRunAt.Equal(want) {
		t.Fatalf("backoff next_run_at = %v, want %v", job.NextRunAt, want)
	}
	if len(failures) != 0 {
		t.Fatalf("failure callback fired before exhaustion: %+v", failures)
	}
	if n, _ := ex.ProcessOnce(ctx); n != 0 {
		t.Fatalf("job ran before backoff elapsed: n=%d", n)
	}

	clock.Advance(2 * time.Second)
	secondRunAt := clock.Now()
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt 2: n=%d err=%v", n, err)
	}
	job, _ = s.Get(ctx, "periodic:reconcile")
	if job.Status != StatusPending || job.Attempt != 0 {
		t.Fatalf("exhausted periodic job must be pending with attempt reset: %+v", job)
	}
	if job.LastError != "boom periodic" {
		t.Fatalf("exhausted periodic last_error = %q, want retained", job.LastError)
	}
	if want := secondRunAt.Add(5 * time.Minute); !job.NextRunAt.Equal(want) {
		t.Fatalf("keepalive next_run_at = %v, want next cycle %v", job.NextRunAt, want)
	}
	if job.RunToken != "" || job.LeaseUntil != nil {
		t.Fatalf("keepalive did not clear token/lease: %+v", job)
	}
	if len(failures) != 1 || failureErrs[0] == nil || failureErrs[0].Error() != "boom periodic" {
		t.Fatalf("failure callback = %+v errs=%v, want 1", failures, failureErrs)
	}
	f := failures[0]
	if f.ID != "periodic:reconcile" || f.Type != "reconcile" || f.Kind != KindPeriodic || f.Status != StatusPending || f.Attempt != 0 || f.LastError != "boom periodic" || !f.NextRunAt.Equal(secondRunAt.Add(5*time.Minute)) {
		t.Fatalf("callback job state = %+v", f)
	}
	if n, _ := s.CountByStatus(ctx, StatusFailed); n != 0 {
		t.Fatalf("periodic job entered failed terminal state: %d", n)
	}
	if n, _ := s.CountByStatus(ctx, StatusPending); n != 1 {
		t.Fatalf("pending periodic rows = %d, want 1", n)
	}
	periodicFailures, err := s.ListPeriodicFailures(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(periodicFailures) != 1 || periodicFailures[0].ID != "periodic:reconcile" || periodicFailures[0].LastError != "boom periodic" {
		t.Fatalf("ListPeriodicFailures = %+v, want the kept-alive reconcile row", periodicFailures)
	}

	runs, err := s.ListRecentRuns(ctx, "reconcile", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("run rows after 2 attempts = %d, want 2", len(runs))
	}
	// Newest first: attempts 2 and 1, both failed with error.
	if runs[0].Attempt != 2 || runs[0].Status != RunStatusFailed || runs[0].Error != "boom periodic" || runs[1].Attempt != 1 || runs[1].Status != RunStatusFailed {
		t.Fatalf("run history = %+v", runs)
	}
	if runs[0].FinishedAt == nil || runs[1].FinishedAt == nil || runs[0].DurationMS < 0 || runs[1].DurationMS < 0 {
		t.Fatalf("failed run finish metadata missing: %+v", runs)
	}

	// The next cycle starts with a fresh retry budget (attempt 1 again).
	clock.Advance(5 * time.Minute)
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("next cycle attempt: n=%d err=%v", n, err)
	}
	job, _ = s.Get(ctx, "periodic:reconcile")
	if job.Attempt != 1 || job.Status != StatusPending {
		t.Fatalf("new cycle attempt state = %+v, want attempt=1 pending", job)
	}
	if handlerCalls.Load() != 3 {
		t.Fatalf("handler calls = %d, want 3", handlerCalls.Load())
	}
}

func TestPeriodicPanicAndOneshotPanicHandling(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	var callbackCount int
	var callbackJob Job
	ex := NewExecutor(s, Config{
		MaxAttempts:       1,
		BaseBackoff:       time.Second,
		MaxBackoff:        time.Second,
		StaleRunningAfter: 30 * time.Second,
		Now:               clock.Now,
		OnPeriodicFailure: func(ctx context.Context, job Job, cause error) {
			callbackCount++
			callbackJob = job
		},
	})
	ex.RegisterPeriodic(PeriodicSpec{
		Type:     "reconcile",
		Interval: fixedInterval(time.Minute),
		Handler: func(ctx context.Context, payload json.RawMessage) error {
			panic("periodic exploded")
		},
	})
	ex.Register("oneshot_panic", func(ctx context.Context, payload json.RawMessage) error {
		panic("oneshot exploded")
	})
	mustEnsurePeriodic(t, ctx, s, ex.PeriodicTypes(), clock.Now())
	if n, err := s.ReschedulePendingByType(ctx, "reconcile", clock.Now()); err != nil || n != 1 {
		t.Fatalf("make periodic due: n=%d err=%v", n, err)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("periodic panic ProcessOnce: n=%d err=%v", n, err)
	}
	job, _ := s.Get(ctx, "periodic:reconcile")
	if job.Status != StatusPending || job.Attempt != 0 {
		t.Fatalf("periodic panic row = %+v, want pending attempt=0", job)
	}
	if !strings.Contains(job.LastError, "panic") || !strings.Contains(job.LastError, "periodic exploded") {
		t.Fatalf("periodic panic last_error = %q", job.LastError)
	}
	if want := clock.Now().Add(time.Minute); !job.NextRunAt.Equal(want) {
		t.Fatalf("periodic panic next_run_at = %v, want %v", job.NextRunAt, want)
	}
	if callbackCount != 1 || callbackJob.ID != "periodic:reconcile" {
		t.Fatalf("periodic panic callback count=%d job=%+v", callbackCount, callbackJob)
	}
	runs, _ := s.ListRecentRuns(ctx, "reconcile", 10)
	if len(runs) != 1 || runs[0].Status != RunStatusFailed || !strings.Contains(runs[0].Error, "panic") {
		t.Fatalf("periodic panic run = %+v", runs)
	}

	// Oneshot panic is recovered and follows normal failure/exhaustion into the
	// terminal failed state.
	panicJob := &Job{Type: "oneshot_panic", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, panicJob); err != nil {
		t.Fatal(err)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("oneshot panic ProcessOnce: n=%d err=%v", n, err)
	}
	got, err := s.Get(ctx, panicJob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusFailed || got.Attempt != 1 || !strings.Contains(got.LastError, "oneshot exploded") {
		t.Fatalf("oneshot panic job = %+v", got)
	}
	runs, _ = s.ListRecentRuns(ctx, "oneshot_panic", 10)
	if len(runs) != 1 || runs[0].Status != RunStatusFailed || !strings.Contains(runs[0].Error, "panic") {
		t.Fatalf("oneshot panic run = %+v", runs)
	}
}

func TestPeriodicWithoutHandlerStaysAlive(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	var callbackCount int
	ex := NewExecutor(s, Config{
		MaxAttempts:       1,
		BaseBackoff:       time.Second,
		MaxBackoff:        time.Second,
		StaleRunningAfter: 30 * time.Second,
		Now:               clock.Now,
		OnPeriodicFailure: func(ctx context.Context, job Job, cause error) {
			callbackCount++
		},
	})
	// Simulate a periodic row created by a newer version (e.g. a future
	// lance_maintenance registration) while this executor has no handler.
	types := []PeriodicType{{Type: "lance_maintenance", Interval: fixedInterval(time.Hour)}}
	mustEnsurePeriodic(t, ctx, s, types, clock.Now())
	if n, err := s.ReschedulePendingByType(ctx, "lance_maintenance", clock.Now()); err != nil || n != 1 {
		t.Fatalf("make due: n=%d err=%v", n, err)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("unknown periodic ProcessOnce: n=%d err=%v", n, err)
	}
	job, _ := s.Get(ctx, "periodic:lance_maintenance")
	if job.Status != StatusPending || job.Attempt != 0 {
		t.Fatalf("unknown periodic left non-pending: %+v", job)
	}
	if !strings.Contains(job.LastError, "no handler registered") {
		t.Fatalf("unknown periodic last_error = %q", job.LastError)
	}
	if want := clock.Now().Add(time.Hour); !job.NextRunAt.Equal(want) {
		t.Fatalf("unknown periodic next_run_at = %v, want fallback interval %v", job.NextRunAt, want)
	}
	if callbackCount != 1 {
		t.Fatalf("unknown periodic callback count = %d, want 1", callbackCount)
	}
}

func TestExecutorHeartbeatPreventsStaleRequeue(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	const ttl = 900 * time.Millisecond
	ex := NewExecutor(s, Config{
		MaxAttempts:       1,
		BaseBackoff:       time.Second,
		MaxBackoff:        time.Second,
		StaleRunningAfter: ttl,
		Now:               time.Now,
	})
	entered := make(chan struct{})
	release := make(chan struct{})
	ex.RegisterPeriodic(PeriodicSpec{
		Type:     "reconcile",
		Interval: fixedInterval(time.Hour),
		Handler: func(ctx context.Context, payload json.RawMessage) error {
			close(entered)
			<-release
			return nil
		},
	})
	mustEnsurePeriodic(t, ctx, s, ex.PeriodicTypes(), time.Now())
	if n, err := s.ReschedulePendingByType(ctx, "reconcile", time.Now()); err != nil || n != 1 {
		t.Fatalf("make due: n=%d err=%v", n, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ex.ProcessOnce(ctx)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not start")
	}
	// Sleep past the original lease: only the heartbeat can keep it alive.
	time.Sleep(1150 * time.Millisecond)
	job, err := s.Get(ctx, "periodic:reconcile")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusRunning {
		t.Fatalf("job status while handler runs = %s", job.Status)
	}
	if job.LeaseUntil == nil || !job.LeaseUntil.After(time.Now()) {
		t.Fatalf("heartbeat did not extend lease: %v (now=%v)", job.LeaseUntil, time.Now())
	}
	n, err := s.RequeueStaleRunning(ctx, ttl, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("heartbeat-maintained job was requeued as stale: n=%d", n)
	}
	if job, _ = s.Get(ctx, "periodic:reconcile"); job.Status != StatusRunning {
		t.Fatalf("job no longer running after heartbeat check: %+v", job)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	job, _ = s.Get(ctx, "periodic:reconcile")
	if job.Status != StatusPending || job.Attempt != 0 {
		t.Fatalf("job after heartbeat run = %+v", job)
	}
	runs, _ := s.ListRecentRuns(ctx, "reconcile", 10)
	if len(runs) != 1 || runs[0].Status != RunStatusDone {
		t.Fatalf("heartbeat run history = %+v", runs)
	}
}

func TestLeaseExpiryRequeueAndStaleTokenRejected(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	job := &Job{Type: "source_import", NextRunAt: t0}
	if err := s.Enqueue(ctx, job); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := s.ClaimWithOptions(ctx, job.ID, t0, ClaimOptions{LeaseTTL: 30 * time.Second, RecordHistory: true})
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	token1 := claimed.RunToken
	if token1 == "" || claimed.LeaseUntil == nil || !claimed.LeaseUntil.Equal(t0.Add(30*time.Second)) || claimed.Attempt != 1 || claimed.Kind != KindOneshot {
		t.Fatalf("claim state = %+v", claimed)
	}
	runRows, err := s.ListRecentRuns(ctx, "source_import", 10)
	if err != nil || len(runRows) != 1 || runRows[0].Status != RunStatusRunning || runRows[0].ID != token1 || runRows[0].Attempt != 1 {
		t.Fatalf("running run row = %+v err=%v", runRows, err)
	}

	// Before lease expiry: not stale.
	if n, err := s.RequeueStaleRunning(ctx, 30*time.Second, t0.Add(29*time.Second)); err != nil || n != 0 {
		t.Fatalf("premature requeue: n=%d err=%v", n, err)
	}
	// Heartbeat extends the lease; the old deadline no longer reclaims it.
	if ok, err := s.RenewLease(ctx, job.ID, token1, t0.Add(60*time.Second), t0.Add(15*time.Second)); err != nil || !ok {
		t.Fatalf("renew lease: ok=%v err=%v", ok, err)
	}
	if n, err := s.RequeueStaleRunning(ctx, 30*time.Second, t0.Add(45*time.Second)); err != nil || n != 0 {
		t.Fatalf("requeued despite renewed lease: n=%d err=%v", n, err)
	}
	// At the renewed deadline the lease is expired and gets reclaimed.
	if n, err := s.RequeueStaleRunning(ctx, 30*time.Second, t0.Add(60*time.Second)); err != nil || n != 1 {
		t.Fatalf("requeue at expiry: n=%d err=%v", n, err)
	}
	requeued, _ := s.Get(ctx, job.ID)
	if requeued.Status != StatusPending || requeued.RunToken != "" || requeued.LeaseUntil != nil || requeued.Attempt != 1 || !requeued.NextRunAt.Equal(t0.Add(60*time.Second)) {
		t.Fatalf("requeued job = %+v", requeued)
	}
	if !strings.Contains(requeued.LastError, "requeued stale") {
		t.Fatalf("requeued last_error = %q", requeued.LastError)
	}
	runRows, _ = s.ListRecentRuns(ctx, "source_import", 10)
	if len(runRows) != 1 || runRows[0].Status != RunStatusFailed || runRows[0].FinishedAt == nil || runRows[0].DurationMS != 60000 || !strings.Contains(runRows[0].Error, "requeued stale") {
		t.Fatalf("stale run history = %+v", runRows)
	}

	// Another executor reclaims with a new token; late writes from token1 must
	// be rejected by the run_token+status CAS on every transition path.
	claim2At := t0.Add(60 * time.Second)
	claimed2, ok, err := s.ClaimWithOptions(ctx, job.ID, claim2At, ClaimOptions{LeaseTTL: 30 * time.Second, RecordHistory: true})
	if err != nil || !ok {
		t.Fatalf("second claim: ok=%v err=%v", ok, err)
	}
	token2 := claimed2.RunToken
	if token2 == "" || token2 == token1 || claimed2.Attempt != 2 || claimed2.LeaseUntil == nil || !claimed2.LeaseUntil.Equal(claim2At.Add(30*time.Second)) {
		t.Fatalf("second claim state = %+v", claimed2)
	}
	lateAt := claim2At.Add(time.Second)
	checks := []struct {
		name string
		fn   func() (bool, error)
	}{
		{"MarkDoneForRun", func() (bool, error) { return s.MarkDoneForRun(ctx, job.ID, token1, lateAt) }},
		{"MarkFailedForRun", func() (bool, error) { return s.MarkFailedForRun(ctx, job.ID, token1, "late fail", lateAt) }},
		{"RescheduleForRun", func() (bool, error) {
			return s.RescheduleForRun(ctx, job.ID, token1, lateAt.Add(time.Minute), "late retry", lateAt)
		}},
		{"RescheduleSoftForRun", func() (bool, error) {
			return s.RescheduleSoftForRun(ctx, job.ID, token1, lateAt.Add(time.Minute), "late soft", lateAt)
		}},
		{"CompletePeriodicForRun", func() (bool, error) {
			return s.CompletePeriodicForRun(ctx, job.ID, token1, lateAt.Add(time.Minute), lateAt)
		}},
		{"KeepPeriodicForRun", func() (bool, error) {
			return s.KeepPeriodicForRun(ctx, job.ID, token1, lateAt.Add(time.Minute), "late keep", lateAt)
		}},
		{"RenewLease", func() (bool, error) {
			return s.RenewLease(ctx, job.ID, token1, lateAt.Add(time.Minute), lateAt)
		}},
	}
	for _, c := range checks {
		if ok, err := c.fn(); err != nil || ok {
			t.Fatalf("late %s with stale token: ok=%v err=%v, want rejected", c.name, ok, err)
		}
	}
	still, _ := s.Get(ctx, job.ID)
	if still.Status != StatusRunning || still.RunToken != token2 || still.Attempt != 2 || !still.LeaseUntil.Equal(claim2At.Add(30*time.Second)) {
		t.Fatalf("job mutated by stale token writes: %+v", still)
	}
	// Current token still completes; run history records 15s duration.
	if ok, err := s.MarkDoneForRun(ctx, job.ID, token2, claim2At.Add(15*time.Second)); err != nil || !ok {
		t.Fatalf("mark done with current token: ok=%v err=%v", ok, err)
	}
	done, _ := s.Get(ctx, job.ID)
	if done.Status != StatusDone || done.Attempt != 2 || done.RunToken != "" || done.LeaseUntil != nil || done.LastError != "" {
		t.Fatalf("done job = %+v", done)
	}
	runRows, _ = s.ListRecentRuns(ctx, "source_import", 10)
	if len(runRows) != 2 {
		t.Fatalf("run rows = %d, want 2 (one per attempt)", len(runRows))
	}
	if runRows[0].ID != token2 || runRows[0].Status != RunStatusDone || runRows[0].Attempt != 2 || runRows[0].DurationMS != 15000 || runRows[0].Error != "" {
		t.Fatalf("latest run row = %+v", runRows[0])
	}
	if runRows[1].ID != token1 || runRows[1].Status != RunStatusFailed || runRows[1].Attempt != 1 {
		t.Fatalf("older run row = %+v", runRows[1])
	}

	// NULL lease (legacy running row) is reclaimed immediately regardless of
	// the olderThan argument.
	legacyJob := &Job{Type: "source_import", NextRunAt: t0}
	if err := s.Enqueue(ctx, legacyJob); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimWithOptions(ctx, legacyJob.ID, t0, ClaimOptions{LeaseTTL: time.Hour, RecordHistory: true}); err != nil || !ok {
		t.Fatalf("claim legacy simulation: ok=%v err=%v", ok, err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE scheduler_job SET lease_until=NULL WHERE id=?", legacyJob.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RequeueStaleRunning(ctx, 24*time.Hour, t0); err != nil || n != 1 {
		t.Fatalf("null-lease requeue: n=%d err=%v, want immediate 1", n, err)
	}
	legacyGot, _ := s.Get(ctx, legacyJob.ID)
	if legacyGot.Status != StatusPending || legacyGot.RunToken != "" || legacyGot.Attempt != 1 {
		t.Fatalf("null-lease requeued job = %+v", legacyGot)
	}
}

func TestTwoExecutorsRaceRunsPeriodicJobOnce(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)}
	newExec := func() *Executor {
		return NewExecutor(s, Config{
			MaxAttempts:       2,
			BaseBackoff:       time.Second,
			MaxBackoff:        time.Second,
			StaleRunningAfter: 30 * time.Second,
			Now:               clock.Now,
		})
	}
	var calls atomic.Int32
	register := func(ex *Executor) {
		ex.RegisterPeriodic(PeriodicSpec{
			Type:     "reconcile",
			Interval: fixedInterval(10 * time.Minute),
			Handler: func(ctx context.Context, payload json.RawMessage) error {
				calls.Add(1)
				time.Sleep(30 * time.Millisecond)
				return nil
			},
		})
	}
	ex1, ex2 := newExec(), newExec()
	register(ex1)
	register(ex2)
	mustEnsurePeriodic(t, ctx, s, ex1.PeriodicTypes(), clock.Now())
	if n, err := s.ReschedulePendingByType(ctx, "reconcile", clock.Now()); err != nil || n != 1 {
		t.Fatalf("make due: n=%d err=%v", n, err)
	}
	start := make(chan struct{})
	results := make(chan int, 2)
	errs := make(chan error, 2)
	for _, ex := range []*Executor{ex1, ex2} {
		go func(ex *Executor) {
			<-start
			n, err := ex.ProcessOnce(ctx)
			results <- n
			errs <- err
		}(ex)
	}
	close(start)
	totalRan := 0
	for i := 0; i < 2; i++ {
		totalRan += <-results
		if err := <-errs; err != nil {
			t.Fatalf("ProcessOnce: %v", err)
		}
	}
	if totalRan != 1 || calls.Load() != 1 {
		t.Fatalf("ran=%d calls=%d, want exactly one execution", totalRan, calls.Load())
	}
	job, _ := s.Get(ctx, "periodic:reconcile")
	if job.Status != StatusPending || job.Attempt != 0 || !job.NextRunAt.Equal(clock.Now().Add(10*time.Minute)) {
		t.Fatalf("periodic job after race = %+v", job)
	}
	runs, _ := s.ListRecentRuns(ctx, "reconcile", 10)
	if len(runs) != 1 || runs[0].Status != RunStatusDone {
		t.Fatalf("run rows after race = %+v", runs)
	}

	// Direct atomic Claim contention: only one of two concurrent claims wins.
	oneshot := &Job{Type: "distillation", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, oneshot); err != nil {
		t.Fatal(err)
	}
	type claimRes struct {
		ok  bool
		err error
	}
	claimCh := make(chan claimRes, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, ok, err := s.Claim(ctx, oneshot.ID, clock.Now())
			claimCh <- claimRes{ok: ok, err: err}
		}()
	}
	wins := 0
	for i := 0; i < 2; i++ {
		res := <-claimCh
		if res.err != nil {
			t.Fatalf("concurrent claim: %v", res.err)
		}
		if res.ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("concurrent claim winners = %d, want 1", wins)
	}
}
