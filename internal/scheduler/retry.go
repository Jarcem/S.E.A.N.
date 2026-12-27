package scheduler

import (
	"errors"
	"fmt"
	"time"
)

// DeferredError marks a handler failure as a soft/deferred retry: the executor
// returns the job to pending without charging an attempt from its retry budget,
// and runs it again no earlier than After. A non-positive After asks the
// executor to use its configured BaseBackoff as the delay.
type DeferredError struct {
	After time.Duration
	Err   error
}

// Error implements error.
func (e *DeferredError) Error() string {
	if e == nil {
		return "scheduler: deferred retry"
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	if e.After > 0 {
		return fmt.Sprintf("scheduler: deferred retry after %s", e.After)
	}
	return "scheduler: deferred retry"
}

// Unwrap exposes the underlying cause for errors.Is/errors.As.
func (e *DeferredError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// RetryAfter reports the delay requested before the soft retry. It lets the
// executor recognize deferred retries through arbitrary error wrapping.
func (e *DeferredError) RetryAfter() time.Duration {
	if e == nil {
		return 0
	}
	return e.After
}

// SoftRetry wraps cause so the executor defers the next execution without
// consuming the job's attempt budget. A zero after uses the executor's
// configured BaseBackoff so callers can adopt their executor's retry cadence.
func SoftRetry(after time.Duration, cause error) error {
	if cause == nil {
		cause = errors.New("scheduler: deferred retry")
	}
	return &DeferredError{After: after, Err: cause}
}

type deferredRetryer interface {
	RetryAfter() time.Duration
}

func deferredFromError(err error) (time.Duration, bool) {
	var d deferredRetryer
	if errors.As(err, &d) {
		return d.RetryAfter(), true
	}
	return 0, false
}

// IsDeferred reports whether err asks the executor for a soft retry.
func IsDeferred(err error) bool {
	_, ok := deferredFromError(err)
	return ok
}

// AttemptBudget is implemented by handler errors that advertise how many total
// handler executions (including the one that just failed) the underlying work
// allows. When a handler returns such an error, the executor uses this limit
// instead of Config.MaxAttempts for that job.
type AttemptBudget interface {
	MaxAttempts() int
}

type attemptLimitError struct {
	err error
	max int
}

func (e *attemptLimitError) Error() string    { return e.err.Error() }
func (e *attemptLimitError) Unwrap() error    { return e.err }
func (e *attemptLimitError) MaxAttempts() int { return e.max }

// LimitAttempts annotates err with the total attempt budget for the work that
// produced it. The executor honors the advertised limit instead of
// Config.MaxAttempts. A non-positive limit leaves err unchanged.
func LimitAttempts(err error, maxAttempts int) error {
	if err == nil || maxAttempts <= 0 {
		return err
	}
	return &attemptLimitError{err: err, max: maxAttempts}
}
