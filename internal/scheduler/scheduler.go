// Package scheduler provides a lightweight in-process job scheduler and
// retry executor for SEAN's import and distillation pipelines, plus a small
// workflow state machine. It persists every job transition to the
// scheduler_job table and does not depend on Python APScheduler.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime/debug"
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
// registered handler. Kind is "oneshot" for random-ID retryable work and
// "periodic" for singleton periodic rows (ID periodic:<type>). RunToken and
// LeaseUntil identify the single active execution of a running job.
type Job struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Payload    json.RawMessage `json:"payload"`
	Status     Status          `json:"status"`
	Attempt    int             `json:"attempt"`
	LastError  string          `json:"last_error,omitempty"`
	NextRunAt  time.Time       `json:"next_run_at"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
	Kind       string          `json:"kind,omitempty"`
	RunToken   string          `json:"run_token,omitempty"`
	LeaseUntil *time.Time      `json:"lease_until,omitempty"`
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
	// For periodic jobs MaxAttempts is the per-cycle retry budget: exhausting
	// it keeps the job alive until its next interval instead of failing.
	MaxAttempts int
	// BaseBackoff is the delay after the first failed attempt. It doubles on
	// each subsequent failure up to MaxBackoff. Default 1s.
	BaseBackoff time.Duration
	// MaxBackoff caps the exponential delay. Default 1m.
	MaxBackoff time.Duration
	// ScanInterval is how often the executor polls for runnable jobs. Default 1s.
	ScanInterval time.Duration
	// StaleRunningAfter is the lease TTL for a running job: Claim sets
	// lease_until = now + StaleRunningAfter and the executor renews the lease
	// every StaleRunningAfter/3 while the handler runs. Default 30s.
	StaleRunningAfter time.Duration
	// Now returns the current time; injectable for tests. Defaults to time.Now.
	Now func() time.Time
	// RunHistoryEnabled is read at every claim to decide whether scheduler_run
	// rows are recorded. Nil defaults to true.
	RunHistoryEnabled func(ctx context.Context) bool
	// OnPeriodicFailure is invoked after a periodic job exhausts its retry
	// budget for the current cycle and is kept alive until the next interval.
	// The callback receives the persisted final job state (pending, attempt
	// reset, last_error retained, next_run_at at the next cycle) and the cause.
	OnPeriodicFailure func(ctx context.Context, job Job, cause error)
}

// Executor scans for runnable jobs on an interval and drives them through
// their registered handlers with retry and exponential backoff.
type Executor struct {
	store    *Store
	cfg      Config
	handlers map[string]HandlerFunc
	periodic map[string]PeriodicSpec
	// periodicOrder keeps registration order for reproducible startup migration.
	periodicOrder []string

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
		periodic: map[string]PeriodicSpec{},
		Log:      log.New(io.Discard, "", 0),
	}
}

// Register associates a handler with a job type. Registering a nil handler is
// a no-op; a job whose type has no handler is marked failed without retry
// (oneshot) or kept alive for its next cycle (periodic).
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

func (e *Executor) claimOptions(ctx context.Context) ClaimOptions {
	record := true
	if e.cfg.RunHistoryEnabled != nil {
		record = e.cfg.RunHistoryEnabled(ctx)
	}
	return ClaimOptions{LeaseTTL: e.cfg.StaleRunningAfter, RecordHistory: record}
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
		// Lease arithmetic starts at claim time (not scan start): a slow batch
		// must not shorten the lease of a job claimed later in the scan.
		claimNow := e.now()
		claimed, ok, err := e.store.ClaimWithOptions(ctx, job.ID, claimNow, e.claimOptions(ctx))
		if err != nil {
			if !ok {
				return ran, err
			}
			// Claim succeeded but recording run history failed; the job is
			// already running, so execute it and surface the error via logs.
			e.logf("scheduler: claim %s: %v", job.ID, err)
		}
		if !ok {
			continue
		}
		e.runOne(ctx, claimed)
		ran++
	}
	return ran, nil
}

// invokeHandler runs the handler while a heartbeat renews the job's lease
// every StaleRunningAfter/3. Panics are recovered and converted into an error
// so both oneshot retries and periodic keepalive handle them uniformly.
func (e *Executor) invokeHandler(ctx context.Context, job Job, h HandlerFunc) (err error) {
	stop := make(chan struct{})
	var wg sync.WaitGroup
	if job.RunToken != "" && e.cfg.StaleRunningAfter > 0 {
		interval := e.cfg.StaleRunningAfter / 3
		if interval <= 0 {
			interval = time.Millisecond
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					now := e.now()
					ok, rerr := e.store.RenewLease(ctx, job.ID, job.RunToken, now.Add(e.cfg.StaleRunningAfter), now)
					if rerr != nil {
						e.logf("scheduler: heartbeat %s: %v", job.ID, rerr)
						continue
					}
					if !ok {
						// The attempt lost its lease (reclaimed or superseded);
						// stop renewing rather than fighting recovery.
						return
					}
				}
			}
		}()
	}
	defer func() {
		close(stop)
		wg.Wait()
	}()
	defer func() {
		if r := recover(); r != nil {
			e.logf("scheduler: panic in %s job %s: %v\n%s", job.Type, job.ID, r, debug.Stack())
			err = fmt.Errorf("scheduler: panic in job %s (%s): %v", job.ID, job.Type, r)
		}
	}()
	return h(ctx, job.Payload)
}

func (e *Executor) runOne(ctx context.Context, job Job) {
	periodic := job.Kind == KindPeriodic
	h, hasHandler := e.handlers[job.Type]
	var err error
	if !hasHandler {
		err = fmt.Errorf("scheduler: no handler registered for job type %s", job.Type)
	} else {
		err = e.invokeHandler(ctx, job, h)
	}
	now := e.now()

	if err == nil {
		if periodic {
			next := now.Add(e.periodicInterval(ctx, job.Type))
			ok, uerr := e.store.CompletePeriodicForRun(ctx, job.ID, job.RunToken, next, now)
			if uerr != nil {
				e.logf("scheduler: complete periodic %s: %v", job.ID, uerr)
			} else if !ok {
				// Reclaimed/replaced by another attempt: ignore the late write.
				e.logf("scheduler: periodic completion ignored for %s (stale run token)", job.ID)
				return
			}
			return
		}
		ok, uerr := e.store.MarkDoneForRun(ctx, job.ID, job.RunToken, now)
		if uerr != nil {
			e.logf("scheduler: mark done %s: %v", job.ID, uerr)
		} else if !ok {
			e.logf("scheduler: completion ignored for %s (stale run token)", job.ID)
			return
		}
		return
	}

	// A periodic row whose type has no handler must still never become
	// terminal: keep it alive until its next cycle.
	if periodic && !hasHandler {
		e.keepPeriodicAlive(ctx, job, err, now)
		return
	}
	if !hasHandler {
		// Oneshot jobs without a handler fail immediately, as before.
		ok, ferr := e.store.MarkFailedForRun(ctx, job.ID, job.RunToken, err.Error(), now)
		if ferr != nil {
			e.logf("scheduler: mark failed %s: %v", job.ID, ferr)
		} else if !ok {
			e.logf("scheduler: failure ignored for %s (stale run token)", job.ID)
			return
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
		next := now.Add(after)
		casOK, rerr := e.store.RescheduleSoftForRun(ctx, job.ID, job.RunToken, next, err.Error(), now)
		if rerr != nil {
			e.logf("scheduler: soft reschedule %s: %v", job.ID, rerr)
		} else if !casOK {
			e.logf("scheduler: soft reschedule ignored for %s (stale run token)", job.ID)
			return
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
	exhausted := job.Attempt >= maxAttempts

	if periodic {
		if exhausted {
			e.keepPeriodicAlive(ctx, job, err, now)
			return
		}
		next := now.Add(e.cfg.delay(job.Attempt))
		casOK, rerr := e.store.RescheduleForRun(ctx, job.ID, job.RunToken, next, err.Error(), now)
		if rerr != nil {
			e.logf("scheduler: reschedule periodic %s: %v", job.ID, rerr)
		} else if !casOK {
			e.logf("scheduler: periodic reschedule ignored for %s (stale run token)", job.ID)
			return
		}
		return
	}

	if exhausted {
		casOK, ferr := e.store.MarkFailedForRun(ctx, job.ID, job.RunToken, err.Error(), now)
		if ferr != nil {
			e.logf("scheduler: mark failed %s: %v", job.ID, ferr)
		} else if !casOK {
			e.logf("scheduler: failure ignored for %s (stale run token)", job.ID)
			return
		}
		return
	}
	next := now.Add(e.cfg.delay(job.Attempt))
	casOK, rerr := e.store.RescheduleForRun(ctx, job.ID, job.RunToken, next, err.Error(), now)
	if rerr != nil {
		e.logf("scheduler: reschedule %s: %v", job.ID, rerr)
	} else if !casOK {
		e.logf("scheduler: reschedule ignored for %s (stale run token)", job.ID)
		return
	}
}

// keepPeriodicAlive resets an exhausted periodic job to pending for its next
// cycle, retains last_error, records the failed run and invokes the audit/alert
// callback. The job row never enters done/failed.
func (e *Executor) keepPeriodicAlive(ctx context.Context, job Job, cause error, now time.Time) {
	next := now.Add(e.periodicInterval(ctx, job.Type))
	ok, kerr := e.store.KeepPeriodicForRun(ctx, job.ID, job.RunToken, next, cause.Error(), now)
	if kerr != nil {
		e.logf("scheduler: keep periodic %s alive: %v", job.ID, kerr)
		return
	}
	if !ok {
		e.logf("scheduler: periodic keepalive ignored for %s (stale run token)", job.ID)
		return
	}
	final := job
	final.Status = StatusPending
	final.Attempt = 0
	final.LastError = cause.Error()
	final.NextRunAt = next
	final.RunToken = ""
	final.LeaseUntil = nil
	final.UpdatedAt = now
	if e.cfg.OnPeriodicFailure != nil {
		e.cfg.OnPeriodicFailure(ctx, final, cause)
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
