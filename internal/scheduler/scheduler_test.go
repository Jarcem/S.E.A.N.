package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	base, err := store.Open(context.Background(), config.Config{
		DBBackend:  "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "sched-test.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	s, err := NewStore(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type manualClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *manualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
}

func TestStoreEnqueueGetRoundtrip(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Now().UTC()
	j := &Job{Type: "import", Payload: json.RawMessage(`{"doc":"a"}`), NextRunAt: now}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}
	if j.ID == "" || j.Status != StatusPending || j.Attempt != 0 {
		t.Fatalf("enqueue did not finalize: %+v", j)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != "import" || got.Status != StatusPending || string(got.Payload) != `{"doc":"a"}` {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if !got.NextRunAt.Equal(now) {
		t.Fatalf("next_run_at = %v, want %v", got.NextRunAt, now)
	}
}

func TestStoreGetNotFound(t *testing.T) {
	s := testStore(t)
	if _, err := s.Get(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestStoreEnqueueValidation(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if err := s.Enqueue(ctx, &Job{}); err == nil {
		t.Fatal("want missing-type error")
	}
	if err := s.Enqueue(ctx, &Job{Type: "x", Payload: json.RawMessage(`{not json`)}); err == nil {
		t.Fatal("want invalid-payload error")
	}
}

func TestListRunnableFiltersByTimeAndStatus(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	base := time.Now().UTC()
	if err := s.Enqueue(ctx, &Job{Type: "a", NextRunAt: base.Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Enqueue(ctx, &Job{Type: "b", NextRunAt: base.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	done := &Job{Type: "c", NextRunAt: base.Add(-time.Second)}
	if err := s.Enqueue(ctx, done); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDone(ctx, done.ID); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.ListRunnable(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Type != "a" {
		t.Fatalf("want only job a runnable, got %+v", jobs)
	}
}

func TestClaimAndReschedule(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Now().UTC()
	j := &Job{Type: "t", NextRunAt: now}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := s.Claim(ctx, j.ID, now)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if claimed.Status != StatusRunning || claimed.Attempt != 1 {
		t.Fatalf("claim state: %+v", claimed)
	}
	if _, ok, err := s.Claim(ctx, j.ID, now); err != nil || ok {
		t.Fatalf("second claim should fail: ok=%v err=%v", ok, err)
	}
	next := now.Add(2 * time.Second)
	if ok, err := s.Reschedule(ctx, j.ID, next, "boom"); err != nil || !ok {
		t.Fatalf("reschedule: ok=%v err=%v", ok, err)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusPending || got.Attempt != 1 || got.LastError != "boom" {
		t.Fatalf("reschedule state: %+v", got)
	}
	if !got.NextRunAt.Equal(next) {
		t.Fatalf("reschedule next_run_at = %v, want %v", got.NextRunAt, next)
	}
}

func TestMarkFailedSetsTerminalState(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	j := &Job{Type: "t"}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkFailed(ctx, j.ID, "boom"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusFailed || got.LastError != "boom" || !got.Status.Terminal() {
		t.Fatalf("failed state: %+v", got)
	}
}

func TestBackoffDelay(t *testing.T) {
	c := Config{BaseBackoff: time.Second, MaxBackoff: time.Minute}.withDefaults()
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{1, time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{4, 8 * time.Second},
		{5, 16 * time.Second},
		{6, 32 * time.Second},
		{7, time.Minute},
		{100, time.Minute},
	}
	for _, tc := range cases {
		if got := c.delay(tc.attempt); got != tc.want {
			t.Errorf("delay(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
	if got := c.delay(0); got != time.Second {
		t.Errorf("delay(0) = %v, want 1s", got)
	}
}

func TestExecutorRetriesThenSucceeds(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	cfg := Config{
		MaxAttempts:  3,
		BaseBackoff:  time.Second,
		MaxBackoff:   10 * time.Second,
		ScanInterval: time.Second,
		Now:          clock.Now,
	}
	ex := NewExecutor(s, cfg)
	var calls int32
	ex.Register("import", func(ctx context.Context, p json.RawMessage) error {
		if atomic.AddInt32(&calls, 1) < 3 {
			return errors.New("transient")
		}
		return nil
	})
	j := &Job{Type: "import", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}

	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt1: ran=%d err=%v", n, err)
	}
	got, _ := s.Get(ctx, j.ID)
	if got.Status != StatusPending || got.Attempt != 1 || got.LastError != "transient" {
		t.Fatalf("after attempt1: %+v", got)
	}
	if !got.NextRunAt.Equal(clock.Now().Add(time.Second)) {
		t.Fatalf("backoff1 next_run_at = %v", got.NextRunAt)
	}

	clock.Advance(500 * time.Millisecond)
	if n, _ := ex.ProcessOnce(ctx); n != 0 {
		t.Fatalf("should not run yet, ran=%d", n)
	}

	clock.Advance(500 * time.Millisecond) // t0 + 1s
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt2: ran=%d err=%v", n, err)
	}
	got, _ = s.Get(ctx, j.ID)
	if got.Attempt != 2 {
		t.Fatalf("after attempt2 attempt=%d", got.Attempt)
	}
	if !got.NextRunAt.Equal(clock.Now().Add(2 * time.Second)) {
		t.Fatalf("backoff2 next_run_at = %v, want %v", got.NextRunAt, clock.Now().Add(2*time.Second))
	}

	clock.Advance(2 * time.Second) // t0 + 3s
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt3: ran=%d err=%v", n, err)
	}
	got, _ = s.Get(ctx, j.ID)
	if got.Status != StatusDone || got.Attempt != 3 {
		t.Fatalf("after attempt3: %+v", got)
	}
	if atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("handler calls = %d, want 3", calls)
	}
}

func TestExecutorExhaustsAttempts(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	cfg := Config{
		MaxAttempts:  2,
		BaseBackoff:  time.Second,
		MaxBackoff:   time.Second,
		ScanInterval: time.Second,
		Now:          clock.Now,
	}
	ex := NewExecutor(s, cfg)
	ex.Register("distill", func(ctx context.Context, p json.RawMessage) error {
		return errors.New("always fails")
	})
	j := &Job{Type: "distill", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}

	if n, _ := ex.ProcessOnce(ctx); n != 1 {
		t.Fatalf("attempt1 ran=%d", n)
	}
	clock.Advance(time.Second)
	if n, _ := ex.ProcessOnce(ctx); n != 1 {
		t.Fatalf("attempt2 ran=%d", n)
	}
	got, _ := s.Get(ctx, j.ID)
	if got.Status != StatusFailed || got.Attempt != 2 || got.LastError != "always fails" {
		t.Fatalf("terminal: %+v", got)
	}
	if jobs, _ := s.ListRunnable(ctx, clock.Now()); len(jobs) != 0 {
		t.Fatalf("failed job still runnable: %+v", jobs)
	}
}

func TestExecutorNoHandlerFailsImmediately(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	clock := &manualClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	ex := NewExecutor(s, Config{Now: clock.Now})
	j := &Job{Type: "unknown", NextRunAt: clock.Now()}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatal(err)
	}
	if n, err := ex.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("run: ran=%d err=%v", n, err)
	}
	got, _ := s.Get(ctx, j.ID)
	if got.Status != StatusFailed || got.Attempt != 1 || got.LastError == "" {
		t.Fatalf("no-handler terminal: %+v", got)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := testStore(t)
	ex := NewExecutor(s, Config{})
	if err := ex.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
}
