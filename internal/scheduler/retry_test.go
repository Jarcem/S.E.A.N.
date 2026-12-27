package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestRescheduleSoftRefundsAttempt(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Now().UTC()
	j := &Job{Type: "t", NextRunAt: now}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := s.Claim(ctx, j.ID, now)
	if err != nil || !ok || claimed.Attempt != 1 {
		t.Fatalf("claim: ok=%v err=%v job=%+v", ok, err, claimed)
	}
	next := now.Add(5 * time.Second)
	if ok, err := s.RescheduleSoft(ctx, j.ID, next, "busy"); err != nil || !ok {
		t.Fatalf("reschedule soft: ok=%v err=%v", ok, err)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusPending || got.Attempt != 0 || got.LastError != "busy" {
		t.Fatalf("soft reschedule state: %+v", got)
	}
	if !got.NextRunAt.Equal(next) {
		t.Fatalf("soft reschedule next_run_at = %v, want %v", got.NextRunAt, next)
	}
	// A pending job is not rescheduled again (and its attempt never goes negative).
	if ok, err := s.RescheduleSoft(ctx, j.ID, next, "again"); err != nil || ok {
		t.Fatalf("second soft reschedule should be a no-op: ok=%v err=%v", ok, err)
	}
	got, _ = s.Get(ctx, j.ID)
	if got.Attempt != 0 {
		t.Fatalf("attempt = %d, want 0", got.Attempt)
	}
}

func TestExecutorSoftRetryDoesNotConsumeAttemptBudget(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	ex := NewExecutor(s, Config{
		MaxAttempts:  2,
		BaseBackoff:  time.Second,
		MaxBackoff:   time.Second,
		ScanInterval: time.Second,
		Now:          clock.Now,
	})
	var calls int32
	ex.Register("lease", func(ctx context.Context, p json.RawMessage) error {
		if atomic.AddInt32(&calls, 1) <= 4 {
			return SoftRetry(0, errors.New("lease busy"))
		}
		return nil
	})
	j := &Job{Type: "lease", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}

	// Four soft retries with MaxAttempts=2 must never fail the job or charge an
	// attempt: the default delay is BaseBackoff.
	for i := 0; i < 4; i++ {
		if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
			t.Fatalf("soft run %d: n=%d err=%v", i+1, n, err)
		}
		got, err := s.Get(ctx, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusPending || got.Attempt != 0 || got.LastError != "lease busy" {
			t.Fatalf("after soft run %d: %+v", i+1, got)
		}
		if !got.NextRunAt.Equal(clock.Now().Add(time.Second)) {
			t.Fatalf("after soft run %d: next_run_at=%v, want %v", i+1, got.NextRunAt, clock.Now().Add(time.Second))
		}
		clock.Advance(time.Second)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("successful run: n=%d err=%v", n, err)
	}
	got, _ := s.Get(ctx, j.ID)
	if got.Status != StatusDone || got.Attempt != 1 {
		t.Fatalf("after success: %+v, want done/attempt 1", got)
	}
	if atomic.LoadInt32(&calls) != 5 {
		t.Fatalf("handler calls = %d, want 5", calls)
	}
}

func TestExecutorSoftRetryHonorsExplicitDelay(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	ex := NewExecutor(s, Config{
		MaxAttempts:  1,
		BaseBackoff:  time.Second,
		MaxBackoff:   time.Second,
		ScanInterval: time.Second,
		Now:          clock.Now,
	})
	var calls int32
	ex.Register("later", func(ctx context.Context, p json.RawMessage) error {
		if atomic.AddInt32(&calls, 1) == 1 {
			return SoftRetry(7*time.Second, errors.New("wait for lease"))
		}
		return nil
	})
	j := &Job{Type: "later", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, j.ID)
	if got.Status != StatusPending || got.Attempt != 0 || !got.NextRunAt.Equal(clock.Now().Add(7*time.Second)) {
		t.Fatalf("explicit soft delay state: %+v", got)
	}
	clock.Advance(6 * time.Second)
	if n, _ := ex.ProcessOnce(ctx); n != 0 {
		t.Fatalf("job ran before explicit delay, ran=%d", n)
	}
	clock.Advance(time.Second)
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("job did not run after explicit delay: n=%d err=%v", n, err)
	}
	got, _ = s.Get(ctx, j.ID)
	if got.Status != StatusDone || got.Attempt != 1 {
		t.Fatalf("after delayed success: %+v, want done/attempt 1", got)
	}
}

func TestExecutorHonorsAdvertisedAttemptBudget(t *testing.T) {
	cases := []struct {
		name       string
		cfgMax     int
		budget     int
		wantFailed int
	}{
		{name: "budget above config", cfgMax: 2, budget: 4, wantFailed: 4},
		{name: "budget below config", cfgMax: 5, budget: 1, wantFailed: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s := testStore(t)
			clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
			ex := NewExecutor(s, Config{
				MaxAttempts:  tc.cfgMax,
				BaseBackoff:  time.Second,
				MaxBackoff:   time.Second,
				ScanInterval: time.Second,
				Now:          clock.Now,
			})
			var calls int32
			ex.Register("custom", func(ctx context.Context, p json.RawMessage) error {
				atomic.AddInt32(&calls, 1)
				return fmt.Errorf("attempt failed: %w", LimitAttempts(errors.New("always fails"), tc.budget))
			})
			j := &Job{Type: "custom", NextRunAt: clock.Now()}
			if err := s.Enqueue(ctx, j); err != nil {
				t.Fatal(err)
			}
			for attempt := 1; attempt <= tc.wantFailed; attempt++ {
				if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
					t.Fatalf("attempt %d: n=%d err=%v", attempt, n, err)
				}
				got, err := s.Get(ctx, j.ID)
				if err != nil {
					t.Fatal(err)
				}
				if attempt < tc.wantFailed {
					if got.Status != StatusPending || got.Attempt != attempt {
						t.Fatalf("after attempt %d: %+v, want pending/%d", attempt, got, attempt)
					}
				} else if got.Status != StatusFailed || got.Attempt != tc.wantFailed {
					t.Fatalf("after final attempt: %+v, want failed/%d", got, tc.wantFailed)
				}
				clock.Advance(time.Second)
			}
			if atomic.LoadInt32(&calls) != int32(tc.wantFailed) {
				t.Fatalf("handler calls = %d, want %d", calls, tc.wantFailed)
			}
			if jobs, _ := s.ListRunnable(ctx, clock.Now()); len(jobs) != 0 {
				t.Fatalf("terminal job still runnable: %+v", jobs)
			}
		})
	}
}

func TestSoftRetryWrappingAndLimitAttemptsNil(t *testing.T) {
	base := errors.New("busy")
	wrapped := fmt.Errorf("outer: %w", SoftRetry(time.Second, base))
	if !IsDeferred(wrapped) {
		t.Fatal("wrapped soft retry not detected")
	}
	if !errors.Is(wrapped, base) {
		t.Fatal("soft retry must unwrap to its cause")
	}
	if LimitAttempts(nil, 3) != nil {
		t.Fatal("LimitAttempts(nil) must stay nil")
	}
	if got := LimitAttempts(base, 0); got != base {
		t.Fatalf("non-positive limit must leave the error unchanged, got %v", got)
	}
}
