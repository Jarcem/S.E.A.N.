package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunHistoryRecordedToggledAtRuntimeAndRecentQueries(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)}
	var record atomic.Bool
	record.Store(true)
	ex := NewExecutor(s, Config{
		MaxAttempts:       2,
		BaseBackoff:       time.Second,
		MaxBackoff:        time.Second,
		StaleRunningAfter: 30 * time.Second,
		Now:               clock.Now,
		RunHistoryEnabled: func(context.Context) bool { return record.Load() },
	})
	ex.Register("ok_job", func(ctx context.Context, payload json.RawMessage) error {
		clock.Advance(2 * time.Second)
		return nil
	})
	ex.Register("fail_job", func(ctx context.Context, payload json.RawMessage) error {
		return errors.New("nope")
	})
	ex.Register("silent_off", func(ctx context.Context, payload json.RawMessage) error { return nil })
	ex.Register("silent_on", func(ctx context.Context, payload json.RawMessage) error { return nil })

	enqueueRun := func(typ string) *Job {
		t.Helper()
		j := &Job{Type: typ, NextRunAt: clock.Now()}
		if err := s.Enqueue(ctx, j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	runOnce := func() {
		t.Helper()
		if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
			t.Fatalf("ProcessOnce: n=%d err=%v", n, err)
		}
	}

	// Successful attempt: handler advances the clock 2s; duration_ms records 2000.
	okJob := enqueueRun("ok_job")
	runOnce()
	got, _ := s.Get(ctx, okJob.ID)
	if got.Status != StatusDone || got.Attempt != 1 || got.RunToken != "" || got.LeaseUntil != nil {
		t.Fatalf("ok job after run = %+v", got)
	}
	runs, err := s.ListRecentRuns(ctx, "ok_job", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ok runs = %+v err=%v", runs, err)
	}
	okRun := runs[0]
	if okRun.JobType != "ok_job" || okRun.Kind != KindOneshot || okRun.Status != RunStatusDone || okRun.Attempt != 1 || okRun.Error != "" || okRun.DurationMS != 2000 {
		t.Fatalf("ok run = %+v", okRun)
	}
	if !okRun.StartedAt.Equal(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)) || okRun.FinishedAt == nil || !okRun.FinishedAt.Equal(time.Date(2026, 5, 1, 0, 0, 2, 0, time.UTC)) {
		t.Fatalf("ok run timestamps = %+v finished=%v", okRun.StartedAt, okRun.FinishedAt)
	}

	// Retryable failure: one run row per attempt, both failed.
	clock.Advance(time.Second) // t0+3s
	enqueueRun("fail_job")
	runOnce()
	clock.Advance(time.Second) // t0+4s, retry backoff elapsed
	runOnce()
	failRuns, _ := s.ListRecentRuns(ctx, "fail_job", 10)
	if len(failRuns) != 2 {
		t.Fatalf("fail runs = %d, want 2 (one per attempt)", len(failRuns))
	}
	if failRuns[0].Attempt != 2 || failRuns[0].Status != RunStatusFailed || failRuns[0].Error != "nope" || failRuns[0].FinishedAt == nil {
		t.Fatalf("fail run attempt 2 = %+v", failRuns[0])
	}
	if failRuns[1].Attempt != 1 || failRuns[1].Status != RunStatusFailed || failRuns[1].Error != "nope" {
		t.Fatalf("fail run attempt 1 = %+v", failRuns[1])
	}
	// Disable history at runtime: the attempt runs and completes but adds no row.
	clock.Advance(time.Second) // t0+5s
	record.Store(false)
	collectBefore, _ := s.ListRecentRuns(ctx, "", 100)
	enqueueRun("silent_off")
	runOnce()
	collectAfter, _ := s.ListRecentRuns(ctx, "", 100)
	if len(collectAfter) != len(collectBefore) {
		t.Fatalf("run history written while disabled: before=%d after=%d", len(collectBefore), len(collectAfter))
	}

	// Re-enable at runtime: the next claim writes again.
	clock.Advance(time.Second) // t0+6s
	record.Store(true)
	enqueueRun("silent_on")
	runOnce()

	all, err := s.ListRecentRuns(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("all recent runs = %d, want 4", len(all))
	}
	wantType := []string{"silent_on", "fail_job", "fail_job", "ok_job"}
	for i, w := range wantType {
		if all[i].JobType != w {
			t.Fatalf("recent runs order[%d] = %s, want %s (all=%+v)", i, all[i].JobType, w, all)
		}
	}
	for i := 1; i < len(all); i++ {
		if all[i].StartedAt.After(all[i-1].StartedAt) {
			t.Fatalf("recent runs not ordered newest first: %+v", all)
		}
	}
	limited, _ := s.ListRecentRuns(ctx, "", 2)
	if len(limited) != 2 || limited[0].JobType != "silent_on" || limited[1].JobType != "fail_job" {
		t.Fatalf("limited recent runs = %+v", limited)
	}
	filtered, _ := s.ListRecentRuns(ctx, "fail_job", 10)
	if len(filtered) != 2 {
		t.Fatalf("filtered recent runs = %d, want 2", len(filtered))
	}
	missing, _ := s.ListRecentRuns(ctx, "does_not_exist", 10)
	if len(missing) != 0 {
		t.Fatalf("missing type runs = %+v", missing)
	}
	counts, err := s.CountRunsByTypeStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotCounts := map[string]int64{}
	for _, rc := range counts {
		gotCounts[rc.JobType+"/"+rc.Status] = rc.Count
	}
	if gotCounts["ok_job/done"] != 1 || gotCounts["fail_job/failed"] != 2 || gotCounts["silent_on/done"] != 1 || gotCounts["silent_off/running"] != 0 {
		t.Fatalf("run counts = %+v", gotCounts)
	}
	if _, ok := gotCounts["silent_off/running"]; ok {
		t.Fatalf("disabled history type unexpectedly present: %+v", gotCounts)
	}
}

func TestExecutorDefaultRunHistoryEnabled(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)}
	ex := NewExecutor(s, Config{Now: clock.Now})
	ex.Register("t", func(ctx context.Context, payload json.RawMessage) error { return nil })
	j := &Job{Type: "t", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("ProcessOnce: n=%d err=%v", n, err)
	}
	runs, err := s.ListRecentRuns(ctx, "t", 10)
	if err != nil || len(runs) != 1 || runs[0].Status != RunStatusDone {
		t.Fatalf("default history runs = %+v err=%v", runs, err)
	}
}

func TestPruneTerminalAndRunsByAge(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{t: t0}
	ex := NewExecutor(s, Config{
		MaxAttempts:       1,
		BaseBackoff:       time.Second,
		MaxBackoff:        time.Second,
		StaleRunningAfter: 30 * time.Second,
		Now:               clock.Now,
	})
	ex.Register("ok_job", func(ctx context.Context, payload json.RawMessage) error { return nil })
	ex.Register("fail_job", func(ctx context.Context, payload json.RawMessage) error { return errors.New("bad") })

	oldDone := &Job{Type: "ok_job", NextRunAt: clock.Now()}
	oldFail := &Job{Type: "fail_job", NextRunAt: clock.Now()}
	oldPending := &Job{Type: "source_import", NextRunAt: clock.Now().Add(30 * 24 * time.Hour)}
	for _, j := range []*Job{oldDone, oldFail, oldPending} {
		if err := s.Enqueue(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 2 {
		t.Fatalf("old runs: n=%d err=%v", n, err)
	}
	if n, err := s.EnsurePeriodic(ctx, []PeriodicType{{Type: "reconcile", Interval: fixedInterval(30 * 24 * time.Hour)}}, clock.Now()); err != nil || n.Created != 1 {
		t.Fatalf("ensure periodic: %+v err=%v", n, err)
	}
	// Pin terminal/pending updated_at to t0 so their age is deterministic even
	// though Enqueue stamped real wall-clock time.
	for _, id := range []string{oldDone.ID, oldFail.ID, oldPending.ID} {
		if _, err := s.db.ExecContext(ctx, "UPDATE scheduler_job SET updated_at=? WHERE id=?", formatTime(t0), id); err != nil {
			t.Fatal(err)
		}
	}

	// Move 10 days ahead and execute a recent terminal job.
	clock.Advance(10 * 24 * time.Hour)
	recentDone := &Job{Type: "ok_job", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, recentDone); err != nil {
		t.Fatal(err)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("recent run: n=%d err=%v", n, err)
	}
	now := clock.Now()
	cutoff := now.Add(-7 * 24 * time.Hour)

	// CountTerminalJobs counts all terminal rows; periodic rows are never terminal.
	terminal, err := s.CountTerminalJobs(ctx)
	if err != nil || terminal != 3 {
		t.Fatalf("CountTerminalJobs = %d err=%v, want 3", terminal, err)
	}
	terminalOld, err := s.CountTerminalBefore(ctx, formatTime(cutoff))
	if err != nil || terminalOld != 2 {
		t.Fatalf("CountTerminalBefore = %d err=%v, want 2", terminalOld, err)
	}

	// Grouped monitoring counts: pending chunks include both oneshot pending
	// rows and the pending periodic row; periodic-only view includes only the
	// periodic type.
	oldPending2 := &Job{Type: "source_import", NextRunAt: clock.Now().Add(time.Hour)}
	if err := s.Enqueue(ctx, oldPending2); err != nil {
		t.Fatal(err)
	}
	chains, err := s.CountPendingChainsByType(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if chains["source_import"] != 2 || chains["reconcile"] != 1 {
		t.Fatalf("CountPendingChainsByType = %+v, want source_import=2 reconcile=1", chains)
	}
	periodicChains, err := s.CountPendingPeriodicChainsByType(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if periodicChains["reconcile"] != 1 || periodicChains["source_import"] != 0 {
		t.Fatalf("CountPendingPeriodicChainsByType = %+v", periodicChains)
	}
	if _, exists := periodicChains["source_import"]; exists {
		t.Fatalf("periodic-only counts include oneshot type: %+v", periodicChains)
	}
	jobCounts, err := s.CountJobsByTypeStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotJobCounts := map[string]int64{}
	for _, jc := range jobCounts {
		gotJobCounts[jc.JobType+"/"+string(jc.Status)] = jc.Count
	}
	if gotJobCounts["ok_job/done"] != 2 || gotJobCounts["fail_job/failed"] != 1 || gotJobCounts["source_import/pending"] != 2 || gotJobCounts["reconcile/pending"] != 1 {
		t.Fatalf("CountJobsByTypeStatus = %+v", gotJobCounts)
	}
	// Remove the extra pending job so the remaining assertions are simple.
	if _, err := s.db.ExecContext(ctx, "DELETE FROM scheduler_job WHERE id=?", oldPending2.ID); err != nil {
		t.Fatal(err)
	}

	deletedJobs, err := s.PruneTerminalBefore(ctx, cutoff)
	if err != nil || deletedJobs != 2 {
		t.Fatalf("PruneTerminalBefore = %d err=%v, want 2", deletedJobs, err)
	}
	if _, err := s.Get(ctx, oldDone.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old done job survived prune: %v", err)
	}
	if _, err := s.Get(ctx, oldFail.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old failed job survived prune: %v", err)
	}
	if _, err := s.Get(ctx, recentDone.ID); err != nil {
		t.Fatalf("recent done job pruned: %v", err)
	}
	if _, err := s.Get(ctx, oldPending.ID); err != nil {
		t.Fatalf("old pending oneshot job pruned: %v", err)
	}
	if _, err := s.Get(ctx, "periodic:reconcile"); err != nil {
		t.Fatalf("periodic job pruned: %v", err)
	}
	if n, _ := s.CountTerminalJobs(ctx); n != 1 {
		t.Fatalf("terminal jobs after prune = %d, want 1", n)
	}
	if n, _ := s.CountTerminalBefore(ctx, formatTime(cutoff)); n != 0 {
		t.Fatalf("old terminal before cutoff after prune = %d, want 0", n)
	}

	deletedRuns, err := s.PruneRunsBefore(ctx, cutoff)
	if err != nil || deletedRuns != 2 {
		t.Fatalf("PruneRunsBefore = %d err=%v, want 2", deletedRuns, err)
	}
	runs, _ := s.ListRecentRuns(ctx, "", 10)
	if len(runs) != 1 || runs[0].JobType != "ok_job" || runs[0].Attempt != 1 {
		t.Fatalf("runs after prune = %+v, want only recent ok run", runs)
	}
	// Idempotent second pass deletes nothing.
	if n, err := s.PruneTerminalBefore(ctx, cutoff); err != nil || n != 0 {
		t.Fatalf("second PruneTerminalBefore = %d err=%v", n, err)
	}
	if n, err := s.PruneRunsBefore(ctx, cutoff); err != nil || n != 0 {
		t.Fatalf("second PruneRunsBefore = %d err=%v", n, err)
	}
}
