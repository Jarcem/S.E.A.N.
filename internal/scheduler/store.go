package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// ErrNotFound is returned by Get when no job has the requested ID.
var ErrNotFound = errors.New("scheduler: job not found")

const jobCols = "id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at"

// jobSchema is created lazily by NewStore so the scheduler package owns its
// own table without touching internal/store/schema.sql.
const jobSchema = `CREATE TABLE IF NOT EXISTS scheduler_job (
  id TEXT PRIMARY KEY,
  job_type TEXT NOT NULL,
  payload TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  attempt INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  next_run_at TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_scheduler_job_runnable ON scheduler_job(status, next_run_at);`

// Store persists jobs to the scheduler_job table. It reuses the shared
// *sql.DB and backend (sqlite or postgres) from the process store.
type Store struct {
	db      *sql.DB
	backend string
}

// NewStore wraps base and ensures the scheduler_job table exists. Timestamps
// are stored as UTC RFC3339Nano text to match the rest of SEAN's schema.
func NewStore(ctx context.Context, base *store.Store) (*Store, error) {
	if base == nil || base.DB == nil {
		return nil, errors.New("scheduler: nil store")
	}
	s := &Store{db: base.DB, backend: base.Backend}
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) ensureSchema(ctx context.Context) error {
	for _, stmt := range strings.Split(jobSchema, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("scheduler: migrate: %w", err)
		}
	}
	return nil
}

// rebind converts ? placeholders to PostgreSQL positional parameters.
func (s *Store) rebind(q string) string {
	if s.backend != "postgres" {
		return q
	}
	var b strings.Builder
	b.Grow(len(q) + 8)
	arg := 1
	for _, r := range q {
		if r == '?' {
			fmt.Fprintf(&b, "$%d", arg)
			arg++
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *Store) exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return s.db.ExecContext(ctx, s.rebind(q), args...)
}

func (s *Store) query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.db.QueryContext(ctx, s.rebind(q), args...)
}

func (s *Store) queryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return s.db.QueryRowContext(ctx, s.rebind(q), args...)
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTime(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }

func scanJob(sc interface{ Scan(dest ...any) error }) (Job, error) {
	var j Job
	var payload, status, lastErr, next, created, updated string
	if err := sc.Scan(&j.ID, &j.Type, &payload, &status, &j.Attempt, &lastErr, &next, &created, &updated); err != nil {
		return j, err
	}
	var err error
	if j.NextRunAt, err = parseTime(next); err != nil {
		return j, fmt.Errorf("scheduler: bad next_run_at %q: %w", next, err)
	}
	if j.CreatedAt, err = parseTime(created); err != nil {
		return j, fmt.Errorf("scheduler: bad created_at %q: %w", created, err)
	}
	if j.UpdatedAt, err = parseTime(updated); err != nil {
		return j, fmt.Errorf("scheduler: bad updated_at %q: %w", updated, err)
	}
	j.Payload = json.RawMessage(payload)
	j.Status = Status(status)
	j.LastError = lastErr
	return j, nil
}

// Enqueue finalizes j (ID, pending status, timestamps) and inserts it.
func (s *Store) Enqueue(ctx context.Context, j *Job) error {
	if j == nil {
		return errors.New("scheduler: nil job")
	}
	if j.Type == "" {
		return errors.New("scheduler: job type is required")
	}
	if len(j.Payload) == 0 {
		j.Payload = json.RawMessage("null")
	} else if !json.Valid(j.Payload) {
		return errors.New("scheduler: job payload is not valid JSON")
	}
	if j.ID == "" {
		j.ID = domain.NewID("job")
	}
	if j.Status == "" {
		j.Status = StatusPending
	}
	if j.Status != StatusPending {
		return fmt.Errorf("scheduler: enqueue requires status pending, got %q", j.Status)
	}
	now := time.Now().UTC()
	if j.NextRunAt.IsZero() {
		j.NextRunAt = now
	}
	if j.CreatedAt.IsZero() {
		j.CreatedAt = now
	}
	j.Attempt = 0
	j.LastError = ""
	j.UpdatedAt = now
	if _, err := s.exec(ctx, "INSERT INTO scheduler_job("+jobCols+") VALUES(?,?,?,?,?,?,?,?,?)",
		j.ID, j.Type, string(j.Payload), string(j.Status), j.Attempt, j.LastError,
		formatTime(j.NextRunAt), formatTime(j.CreatedAt), formatTime(j.UpdatedAt)); err != nil {
		return fmt.Errorf("scheduler: enqueue: %w", err)
	}
	return nil
}

// Get returns the job with the given ID or ErrNotFound.
func (s *Store) Get(ctx context.Context, id string) (Job, error) {
	j, err := scanJob(s.queryRow(ctx, "SELECT "+jobCols+" FROM scheduler_job WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

// Update overwrites a job's mutable columns by ID.
func (s *Store) Update(ctx context.Context, j Job) error {
	if j.ID == "" {
		return errors.New("scheduler: update requires job id")
	}
	if !j.Status.Valid() {
		return fmt.Errorf("scheduler: invalid status %q", j.Status)
	}
	if len(j.Payload) == 0 {
		j.Payload = json.RawMessage("null")
	} else if !json.Valid(j.Payload) {
		return errors.New("scheduler: job payload is not valid JSON")
	}
	if j.UpdatedAt.IsZero() {
		j.UpdatedAt = time.Now().UTC()
	}
	if _, err := s.exec(ctx, "UPDATE scheduler_job SET job_type=?,payload=?,status=?,attempt=?,last_error=?,next_run_at=?,updated_at=? WHERE id=?",
		j.Type, string(j.Payload), string(j.Status), j.Attempt, j.LastError,
		formatTime(j.NextRunAt), formatTime(j.UpdatedAt), j.ID); err != nil {
		return fmt.Errorf("scheduler: update: %w", err)
	}
	return nil
}

// MarkDone transitions a job to the terminal done status and clears its error.
func (s *Store) MarkDone(ctx context.Context, id string) error {
	if _, err := s.exec(ctx, "UPDATE scheduler_job SET status='done', last_error='', updated_at=? WHERE id=?",
		formatTime(time.Now().UTC()), id); err != nil {
		return fmt.Errorf("scheduler: mark done: %w", err)
	}
	return nil
}

// MarkFailed transitions a job to the terminal failed status with lastErr.
func (s *Store) MarkFailed(ctx context.Context, id, lastErr string) error {
	if _, err := s.exec(ctx, "UPDATE scheduler_job SET status='failed', last_error=?, updated_at=? WHERE id=?",
		lastErr, formatTime(time.Now().UTC()), id); err != nil {
		return fmt.Errorf("scheduler: mark failed: %w", err)
	}
	return nil
}

// RequeueStaleRunning returns jobs stuck in running for longer than olderThan
// back to pending with an immediate next_run_at, so a job abandoned by an
// abrupt process exit can be retried. It returns the number requeued.
func (s *Store) RequeueStaleRunning(ctx context.Context, olderThan time.Duration, now time.Time) (int, error) {
	cutoff := now.Add(-olderThan)
	res, err := s.exec(ctx, "UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, updated_at=? WHERE status='running' AND updated_at <= ?",
		"scheduler: requeued stale running job", formatTime(now), formatTime(now), formatTime(cutoff))
	if err != nil {
		return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// ListRunnable returns pending jobs whose next_run_at is at or before now,
// ordered by next_run_at then id.
func (s *Store) ListRunnable(ctx context.Context, now time.Time) ([]Job, error) {
	rows, err := s.query(ctx, "SELECT "+jobCols+" FROM scheduler_job WHERE status = 'pending' ORDER BY next_run_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		if !j.NextRunAt.After(now) {
			out = append(out, j)
		}
	}
	return out, rows.Err()
}

// Claim atomically moves a pending job to running and increments attempt,
// returning the refreshed job. ok is false when the job is no longer pending.
func (s *Store) Claim(ctx context.Context, id string, now time.Time) (Job, bool, error) {
	res, err := s.exec(ctx, "UPDATE scheduler_job SET status='running', attempt=attempt+1, updated_at=? WHERE id=? AND status='pending'",
		formatTime(now), id)
	if err != nil {
		return Job{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Job{}, false, err
	}
	if n == 0 {
		return Job{}, false, nil
	}
	j, err := s.Get(ctx, id)
	return j, true, err
}

// CountByStatus returns the number of jobs in one status (used for queue metrics).
func (s *Store) CountByStatus(ctx context.Context, status Status) (int64, error) {
	var n int64
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM scheduler_job WHERE status = ?", string(status)).Scan(&n)
	return n, err
}

// ReschedulePendingByType moves every pending job of jobType to nextRunAt.
// Long-running periodic jobs are kept as a single pending row; configuration
// changes (for example backup_interval_hours or alert_eval_seconds) call this
// so a newly saved interval applies without waiting for the old schedule or a
// process restart. Running/done/failed rows are never touched.
func (s *Store) ReschedulePendingByType(ctx context.Context, jobType string, nextRunAt time.Time) (int, error) {
	if strings.TrimSpace(jobType) == "" {
		return 0, errors.New("scheduler: job type is required")
	}
	if nextRunAt.IsZero() {
		return 0, errors.New("scheduler: nextRunAt is required")
	}
	now := time.Now().UTC()
	res, err := s.exec(ctx, "UPDATE scheduler_job SET next_run_at=?, updated_at=? WHERE job_type=? AND status='pending'",
		formatTime(nextRunAt), formatTime(now), jobType)
	if err != nil {
		return 0, fmt.Errorf("scheduler: reschedule %s: %w", jobType, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("scheduler: reschedule %s rows: %w", jobType, err)
	}
	return int(n), nil
}

// Reschedule returns a running job to pending with a new next_run_at and
// lastErr. ok is false when the job is not running.
func (s *Store) Reschedule(ctx context.Context, id string, nextRunAt time.Time, lastErr string) (bool, error) {
	res, err := s.exec(ctx, "UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, updated_at=? WHERE id=? AND status='running'",
		lastErr, formatTime(nextRunAt), formatTime(time.Now().UTC()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RescheduleSoft returns a running job to pending with a new next_run_at, and
// refunds the attempt charged when the job was claimed. It backs deferred
// retries that wait for an external condition and must not consume the job's
// retry budget.
func (s *Store) RescheduleSoft(ctx context.Context, id string, nextRunAt time.Time, lastErr string) (bool, error) {
	res, err := s.exec(ctx, "UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, updated_at=?, attempt=CASE WHEN attempt > 0 THEN attempt - 1 ELSE 0 END WHERE id=? AND status='running'",
		lastErr, formatTime(nextRunAt), formatTime(time.Now().UTC()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
