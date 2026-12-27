// Package scheduler provides a lightweight in-process job scheduler and
// retry executor for SEAN's import and distillation pipelines, plus a small
// workflow state machine. It persists every job transition to the
// scheduler_job table and does not depend on Python APScheduler.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"sync"
	"time"
)

// Status is the lifecycle state of a scheduled job.
type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
)

// Valid reports whether s is one of the known job statuses.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusDone, StatusFailed:
		return true
	}
	return false
}

// Terminal reports whether s is a final status that will never be scanned again.
func (s Status) Terminal() bool { return s == StatusDone || s == StatusFailed }

// Job is a unit of scheduled work. Payload is the raw JSON handed to the
// registered handler.
type Job struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	Status    Status          `json:"status"`
	Attempt   int             `json:"attempt"`
	LastError string          `json:"last_error,omitempty"`
	NextRunAt time.Time       `json:"next_run_at"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// HandlerFunc executes one attempt of a job and returns an error to trigger
// backoff and retry.
type HandlerFunc func(ctx context.Context, payload json.RawMessage) error

// Config tunes the executor's retry and scan behaviour. A zero value is
// normalized to DefaultConfig in NewExecutor.
type Config struct {
	// MaxAttempts is the maximum number of handler executions before a job is
	// marked failed. Default 5. A handler error implementing AttemptBudget can
	// override this limit for that job (for example distillation retries).
	MaxAttempts int
	// BaseBackoff is the delay after the first failed attempt. It doubles on
	// each subsequent failure up to MaxBackoff. Default 1s.
	BaseBackoff time.Duration
	// MaxBackoff caps the exponential delay. Default 1m.
	MaxBackoff time.Duration
	// ScanInterval is how often the executor polls for runnable jobs. Default 1s.
	ScanInterval time.Duration
	// StaleRunningAfter is how long a job may remain running before it is
	// requeued as pending after an abrupt process exit. Default 30s.
	StaleRunningAfter time.Duration
	// Now returns the current time; injectable for tests. Defaults to time.Now.
	Now func() time.Time
}

// Executor scans for runnable jobs on an interval and drives them through
// their registered handlers with retry and exponential backoff.
type Executor struct {
	store    *Store
	cfg      Config
	handlers map[string]HandlerFunc

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Log receives executor diagnostics; nil disables logging.
	Log *log.Logger
}

// NewExecutor returns an executor backed by st with cfg normalized.
func NewExecutor(st *Store, cfg Config) *Executor {
	return &Executor{
		store:    st,
		cfg:      cfg.withDefaults(),
		handlers: map[string]HandlerFunc{},
		Log:      log.New(io.Discard, "", 0),
	}
}

// Register associates a handler with a job type. Registering a nil handler is
// a no-op; a job whose type has no handler is marked failed without retry.
func (e *Executor) Register(jobType string, h HandlerFunc) {
	if h == nil {
		return
	}
	e.handlers[jobType] = h
}

func (e *Executor) now() time.Time { return e.cfg.Now().UTC() }

func (e *Executor) logf(format string, args ...any) {
	if e.Log != nil {
		e.Log.Printf(format, args...)
	}
}

// ProcessOnce performs a single scan: it lists pending jobs whose next_run_at
// has arrived, atomically claims each, and runs its handler. It returns the
// number of jobs executed. Errors are non-fatal; Run logs and continues.
func (e *Executor) ProcessOnce(ctx context.Context) (int, error) {
	now := e.now()
	jobs, err := e.store.ListRunnable(ctx, now)
	if err != nil {
		return 0, err
	}
	ran := 0
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		claimed, ok, err := e.store.Claim(ctx, job.ID, now)
		if err != nil {
			return ran, err
		}
		if !ok {
			continue
		}
		e.runOne(ctx, claimed)
		ran++
	}
	return ran, nil
}

func (e *Executor) runOne(ctx context.Context, job Job) {
	h, ok := e.handlers[job.Type]
	if !ok {
		_ = e.store.MarkFailed(ctx, job.ID, "scheduler: no handler registered for job type "+job.Type)
		return
	}
	err := h(ctx, job.Payload)
	if err == nil {
		if derr := e.store.MarkDone(ctx, job.ID); derr != nil {
			e.logf("scheduler: mark done %s: %v", job.ID, derr)
		}
		return
	}
	// A deferred error asks for a soft retry: put the job back to pending after
	// the requested delay and refund the attempt charged by Claim, so waiting
	// for an external condition (for example a busy lease) never consumes the
	// job's retry budget or fails the job.
	if after, ok := deferredFromError(err); ok {
		if after <= 0 {
			after = e.cfg.BaseBackoff
		}
		next := e.now().Add(after)
		if _, rerr := e.store.RescheduleSoft(ctx, job.ID, next, err.Error()); rerr != nil {
			e.logf("scheduler: soft reschedule %s: %v", job.ID, rerr)
		}
		return
	}
	maxAttempts := e.cfg.MaxAttempts
	var budget AttemptBudget
	if errors.As(err, &budget) {
		if n := budget.MaxAttempts(); n > 0 {
			maxAttempts = n
		}
	}
	if job.Attempt >= maxAttempts {
		if ferr := e.store.MarkFailed(ctx, job.ID, err.Error()); ferr != nil {
			e.logf("scheduler: mark failed %s: %v", job.ID, ferr)
		}
		return
	}
	next := e.now().Add(e.cfg.delay(job.Attempt))
	if _, rerr := e.store.Reschedule(ctx, job.ID, next, err.Error()); rerr != nil {
		e.logf("scheduler: reschedule %s: %v", job.ID, rerr)
	}
}

// Run blocks, scanning every ScanInterval until ctx is cancelled. It returns
// ctx.Err() once cancelled.
func (e *Executor) Run(ctx context.Context) error {
	t := time.NewTicker(e.cfg.ScanInterval)
	defer t.Stop()
	for {
		if n, err := e.store.RequeueStaleRunning(ctx, e.cfg.StaleRunningAfter, e.now()); err != nil {
			e.logf("scheduler: requeue stale: %v", err)
		} else if n > 0 {
			e.logf("scheduler: requeued %d stale running job(s)", n)
		}
		if _, err := e.ProcessOnce(ctx); err != nil {
			e.logf("scheduler: scan: %v", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Start launches Run in a background goroutine. Stop cancels it and waits for
// it to return.
func (e *Executor) Start(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	e.cancel = cancel
	e.mu.Unlock()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		_ = e.Run(runCtx)
	}()
}

// Stop cancels a Start-ed executor and blocks until its loop exits.
func (e *Executor) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.wg.Wait()
}
