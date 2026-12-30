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

const (
	// KindOneshot marks a job that reaches a terminal done/failed state and is
	// eventually removed by retention.
	KindOneshot = "oneshot"
	// KindPeriodic marks a singleton periodic job (one row per job_type) that
	// only ever moves between pending and running.
	KindPeriodic = "periodic"
	// PeriodicIDPrefix prefixes the deterministic ID of a periodic job:
	// periodic:<job_type>.
	PeriodicIDPrefix = "periodic:"
	// DefaultLeaseTTL is the default scheduler_job lease duration used when no
	// executor-specific StaleRunningAfter is provided.
	DefaultLeaseTTL = 30 * time.Second
)

// PeriodicID returns the canonical ID of a periodic job row.
func PeriodicID(jobType string) string { return PeriodicIDPrefix + jobType }

const jobCols = "id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until"

const createJobTableSQL = `CREATE TABLE IF NOT EXISTS scheduler_job (
  id TEXT PRIMARY KEY,
  job_type TEXT NOT NULL,
  payload TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  attempt INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  next_run_at TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'oneshot',
  run_token TEXT NOT NULL DEFAULT '',
  lease_until TEXT
)`

// Store persists jobs to the scheduler_job table and per-attempt run history
// to scheduler_run. It reuses the shared *sql.DB and backend (sqlite or
// postgres) from the process store.
type Store struct {
	db       *sql.DB
	backend  string
	leaseTTL time.Duration
}

// NewStore wraps base and ensures the scheduler-owned tables and columns
// exist. It deliberately creates only tables, additive columns and ordinary
// indexes: the partial unique index over periodic jobs is deferred to
// EnsurePeriodicConstraint so legacy duplicate chains can be consolidated
// first (see ConsolidateLegacyPeriodic).
func NewStore(ctx context.Context, base *store.Store) (*Store, error) {
	if base == nil || base.DB == nil {
		return nil, errors.New("scheduler: nil store")
	}
	backend := base.Backend
	if backend == "" {
		backend = "sqlite"
	}
	s := &Store{db: base.DB, backend: backend, leaseTTL: DefaultLeaseTTL}
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) ensureSchema(ctx context.Context) error {
	// Tables first: scheduler_job (fresh creation carries every column) and
	// scheduler_run (per-attempt run history).
	for _, stmt := range []string{
		createJobTableSQL,
		createRunTableSQL,
		createRunTypeStartedIndexSQL,
		createRunStartedIndexSQL,
	} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("scheduler: migrate: %w", err)
		}
	}
	// Older databases were created before kind/run_token/lease_until existed.
	for _, col := range []struct{ name, def string }{
		{"kind", "TEXT NOT NULL DEFAULT 'oneshot'"},
		{"run_token", "TEXT NOT NULL DEFAULT ''"},
		{"lease_until", "TEXT"},
	} {
		if err := s.ensureColumn(ctx, "scheduler_job", col.name, col.def); err != nil {
			return err
		}
	}
	// Ordinary indexes only. The partial unique index is created separately by
	// EnsurePeriodicConstraint after legacy chains have been consolidated.
	for _, stmt := range []string{
		"CREATE INDEX IF NOT EXISTS idx_scheduler_job_runnable ON scheduler_job(status, next_run_at)",
		"CREATE INDEX IF NOT EXISTS idx_scheduler_job_type_status ON scheduler_job(job_type, status)",
		"CREATE INDEX IF NOT EXISTS idx_scheduler_job_status_updated ON scheduler_job(status, updated_at)",
	} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("scheduler: migrate: %w", err)
		}
	}
	return nil
}

// hasColumn reports whether table already has column using the backend's
// catalog (SQLite PRAGMA table_info, PostgreSQL information_schema.columns).
func (s *Store) hasColumn(ctx context.Context, table, column string) (bool, error) {
	if s.backend == "postgres" {
		var n int
		err := s.queryRow(ctx, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = ? AND column_name = ?", table, column).Scan(&n)
		return n > 0, err
	}
	rows, err := s.query(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ensureColumn adds a missing column to an existing table.
func (s *Store) ensureColumn(ctx context.Context, table, column, definition string) error {
	ok, err := s.hasColumn(ctx, table, column)
	if err != nil {
		return fmt.Errorf("scheduler: inspect %s.%s: %w", table, column, err)
	}
	if ok {
		return nil
	}
	if _, err := s.exec(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+definition); err != nil {
		return fmt.Errorf("scheduler: add column %s.%s: %w", table, column, err)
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

// leaseArg converts an optional lease time to a database argument.
func leaseArg(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return formatTime(*t)
}

func scanJob(sc interface{ Scan(dest ...any) error }) (Job, error) {
	var j Job
	var payload, status, lastErr, next, created, updated, kind, runToken string
	var lease sql.NullString
	if err := sc.Scan(&j.ID, &j.Type, &payload, &status, &j.Attempt, &lastErr, &next, &created, &updated, &kind, &runToken, &lease); err != nil {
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
	if lease.Valid && lease.String != "" {
		t, perr := parseTime(lease.String)
		if perr != nil {
			return j, fmt.Errorf("scheduler: bad lease_until %q: %w", lease.String, perr)
		}
		j.LeaseUntil = &t
	}
	if kind == "" {
		kind = KindOneshot
	}
	j.Payload = json.RawMessage(payload)
	j.Status = Status(status)
	j.LastError = lastErr
	j.Kind = kind
	j.RunToken = runToken
	return j, nil
}

func validKind(kind string) bool {
	return kind == KindOneshot || kind == KindPeriodic
}

// Enqueue finalizes j (ID, kind, pending status, timestamps) and inserts it.
// Oneshot jobs receive a random ID; periodic jobs use the fixed periodic:<type>
// ID. Periodic rows are normally created by EnsurePeriodic, but Enqueue accepts
// an explicit canonical periodic job for tests and tooling.
func (s *Store) Enqueue(ctx context.Context, j *Job) error {
	if j == nil {
		return errors.New("scheduler: nil job")
	}
	if strings.TrimSpace(j.Type) == "" {
		return errors.New("scheduler: job type is required")
	}
	if j.Kind == "" {
		if strings.HasPrefix(j.ID, PeriodicIDPrefix) {
			j.Kind = KindPeriodic
		} else {
			j.Kind = KindOneshot
		}
	}
	if !validKind(j.Kind) {
		return fmt.Errorf("scheduler: invalid job kind %q", j.Kind)
	}
	if j.Kind == KindPeriodic {
		if j.ID == "" {
			j.ID = PeriodicID(j.Type)
		}
		if j.ID != PeriodicID(j.Type) {
			return fmt.Errorf("scheduler: periodic job id must be %q", PeriodicID(j.Type))
		}
	} else if j.ID == "" {
		j.ID = domain.NewID("job")
	}
	if len(j.Payload) == 0 {
		j.Payload = json.RawMessage("null")
	} else if !json.Valid(j.Payload) {
		return errors.New("scheduler: job payload is not valid JSON")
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
	j.RunToken = ""
	j.LeaseUntil = nil
	j.UpdatedAt = now
	if _, err := s.exec(ctx, "INSERT INTO scheduler_job("+jobCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		j.ID, j.Type, string(j.Payload), string(j.Status), j.Attempt, j.LastError,
		formatTime(j.NextRunAt), formatTime(j.CreatedAt), formatTime(j.UpdatedAt),
		j.Kind, j.RunToken, leaseArg(j.LeaseUntil)); err != nil {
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
	if j.Kind == "" {
		j.Kind = KindOneshot
	}
	if !validKind(j.Kind) {
		return fmt.Errorf("scheduler: invalid job kind %q", j.Kind)
	}
	if len(j.Payload) == 0 {
		j.Payload = json.RawMessage("null")
	} else if !json.Valid(j.Payload) {
		return errors.New("scheduler: job payload is not valid JSON")
	}
	if j.UpdatedAt.IsZero() {
		j.UpdatedAt = time.Now().UTC()
	}
	if _, err := s.exec(ctx, "UPDATE scheduler_job SET job_type=?,payload=?,status=?,attempt=?,last_error=?,next_run_at=?,updated_at=?,kind=?,run_token=?,lease_until=? WHERE id=?",
		j.Type, string(j.Payload), string(j.Status), j.Attempt, j.LastError,
		formatTime(j.NextRunAt), formatTime(j.UpdatedAt), j.Kind, j.RunToken, leaseArg(j.LeaseUntil), j.ID); err != nil {
		return fmt.Errorf("scheduler: update: %w", err)
	}
	return nil
}

// MarkDone transitions a job to the terminal done status and clears its error.
// It is the legacy id-only transition kept for compatibility; the executor uses
// MarkDoneForRun which also requires the current run_token and running status.
func (s *Store) MarkDone(ctx context.Context, id string) error {
	if _, err := s.exec(ctx, "UPDATE scheduler_job SET status='done', last_error='', run_token='', lease_until=NULL, updated_at=? WHERE id=?",
		formatTime(time.Now().UTC()), id); err != nil {
		return fmt.Errorf("scheduler: mark done: %w", err)
	}
	return nil
}

// MarkFailed transitions a job to the terminal failed status with lastErr.
// Legacy id-only variant; the executor uses MarkFailedForRun.
func (s *Store) MarkFailed(ctx context.Context, id, lastErr string) error {
	if _, err := s.exec(ctx, "UPDATE scheduler_job SET status='failed', last_error=?, run_token='', lease_until=NULL, updated_at=? WHERE id=?",
		lastErr, formatTime(time.Now().UTC()), id); err != nil {
		return fmt.Errorf("scheduler: mark failed: %w", err)
	}
	return nil
}

// MarkDoneForRun completes a running attempt only when it still owns the
// current run_token. A late write from a superseded attempt returns ok=false
// and changes nothing.
func (s *Store) MarkDoneForRun(ctx context.Context, id, runToken string, now time.Time) (bool, error) {
	ok, err := s.transitionWithRun(ctx,
		"UPDATE scheduler_job SET status='done', last_error='', run_token='', lease_until=NULL, updated_at=? WHERE id=? AND run_token=? AND status='running'",
		[]any{formatTime(now), id, runToken}, runToken, RunStatusDone, "", now)
	if err != nil {
		return false, fmt.Errorf("scheduler: mark done: %w", err)
	}
	return ok, nil
}

// MarkFailedForRun fails a running attempt only when it still owns the current
// run_token.
func (s *Store) MarkFailedForRun(ctx context.Context, id, runToken, lastErr string, now time.Time) (bool, error) {
	ok, err := s.transitionWithRun(ctx,
		"UPDATE scheduler_job SET status='failed', last_error=?, run_token='', lease_until=NULL, updated_at=? WHERE id=? AND run_token=? AND status='running'",
		[]any{lastErr, formatTime(now), id, runToken}, runToken, RunStatusFailed, lastErr, now)
	if err != nil {
		return false, fmt.Errorf("scheduler: mark failed: %w", err)
	}
	return ok, nil
}

// RequeueStaleRunning returns jobs whose lease expired (or which have no lease,
// for example rows written by an older version) back to pending with an
// immediate next_run_at. It returns the number of jobs requeued. olderThan is
// retained for API compatibility: lease duration is encoded in lease_until at
// Claim time (StaleRunningAfter), and a missing lease is reclaimed immediately.
//
// The previous running attempt's scheduler_run row (if any) is marked failed so
// recent-run monitoring never shows a permanently stuck attempt.
func (s *Store) RequeueStaleRunning(ctx context.Context, olderThan time.Duration, now time.Time) (int, error) {
	_ = olderThan
	now = now.UTC()
	const staleErr = "scheduler: requeued stale running job"
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, s.rebind("SELECT id, run_token FROM scheduler_job WHERE status='running' AND (lease_until IS NULL OR lease_until <= ?)"), formatTime(now))
	if err != nil {
		return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
	}
	type staleJob struct{ id, token string }
	var candidates []staleJob
	for rows.Next() {
		var c staleJob
		if err := rows.Scan(&c.id, &c.token); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
	}
	_ = rows.Close()
	if len(candidates) == 0 {
		return 0, nil
	}
	n := 0
	for _, c := range candidates {
		res, err := tx.ExecContext(ctx, s.rebind("UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, updated_at=?, run_token='', lease_until=NULL WHERE id=? AND status='running' AND (lease_until IS NULL OR lease_until <= ?)"),
			staleErr, formatTime(now), formatTime(now), c.id, formatTime(now))
		if err != nil {
			return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
		}
		if affected == 0 {
			continue
		}
		n++
		if c.token != "" {
			if _, err := s.finishRunTx(ctx, tx, c.token, RunStatusFailed, staleErr, now); err != nil {
				return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("scheduler: requeue stale running: %w", err)
	}
	return n, nil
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

// ClaimOptions controls one atomic claim.
type ClaimOptions struct {
	// LeaseTTL is added to now to compute lease_until. Non-positive falls back
	// to the store's default (30s).
	LeaseTTL time.Duration
	// RecordHistory inserts a running scheduler_run row for the attempt.
	RecordHistory bool
}

// Claim atomically moves a pending job to running, generates a fresh run_token,
// sets lease_until = now + store lease TTL, increments attempt and records a
// scheduler_run row, returning the refreshed job. ok is false when the job is
// no longer pending.
func (s *Store) Claim(ctx context.Context, id string, now time.Time) (Job, bool, error) {
	return s.ClaimWithOptions(ctx, id, now, ClaimOptions{LeaseTTL: s.leaseTTL, RecordHistory: true})
}

// ClaimWithOptions is Claim with an explicit lease TTL and run-history toggle.
func (s *Store) ClaimWithOptions(ctx context.Context, id string, now time.Time, opts ClaimOptions) (Job, bool, error) {
	now = now.UTC()
	ttl := opts.LeaseTTL
	if ttl <= 0 {
		ttl = s.leaseTTL
	}
	if ttl <= 0 {
		ttl = DefaultLeaseTTL
	}
	token := domain.NewID("run")
	leaseUntil := formatTime(now.Add(ttl))
	res, err := s.exec(ctx, "UPDATE scheduler_job SET status='running', attempt=attempt+1, run_token=?, lease_until=?, updated_at=? WHERE id=? AND status='pending'",
		token, leaseUntil, formatTime(now), id)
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
	if err != nil {
		return j, true, err
	}
	if opts.RecordHistory {
		if err := s.insertRun(ctx, j, now); err != nil {
			return j, true, err
		}
	}
	return j, true, nil
}

// CountByStatus returns the number of jobs in one status (used for queue metrics).
func (s *Store) CountByStatus(ctx context.Context, status Status) (int64, error) {
	var n int64
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM scheduler_job WHERE status = ?", string(status)).Scan(&n)
	return n, err
}

// ReschedulePendingByType moves every pending job of jobType to nextRunAt.
// Periodic jobs are a single pending row; configuration changes (for example
// backup_interval_hours or alert_eval_seconds) call this so a newly saved
// interval applies without waiting for the old schedule or a process restart.
// Running/done/failed rows are never touched.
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
// lastErr. ok is false when the job is not running. Legacy id-only variant;
// the executor uses RescheduleForRun with the run token.
func (s *Store) Reschedule(ctx context.Context, id string, nextRunAt time.Time, lastErr string) (bool, error) {
	res, err := s.exec(ctx, "UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, run_token='', lease_until=NULL, updated_at=? WHERE id=? AND status='running'",
		lastErr, formatTime(nextRunAt), formatTime(time.Now().UTC()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RescheduleForRun returns a running attempt to pending with a new next_run_at
// and lastErr, only when it still owns the current run_token.
func (s *Store) RescheduleForRun(ctx context.Context, id, runToken string, nextRunAt time.Time, lastErr string, now time.Time) (bool, error) {
	ok, err := s.transitionWithRun(ctx,
		"UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, run_token='', lease_until=NULL, updated_at=? WHERE id=? AND run_token=? AND status='running'",
		[]any{lastErr, formatTime(nextRunAt), formatTime(now), id, runToken}, runToken, RunStatusFailed, lastErr, now)
	if err != nil {
		return false, err
	}
	return ok, nil
}

// RescheduleSoft returns a running job to pending with a new next_run_at, and
// refunds the attempt charged when the job was claimed. Legacy id-only variant.
func (s *Store) RescheduleSoft(ctx context.Context, id string, nextRunAt time.Time, lastErr string) (bool, error) {
	res, err := s.exec(ctx, "UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, run_token='', lease_until=NULL, updated_at=?, attempt=CASE WHEN attempt > 0 THEN attempt - 1 ELSE 0 END WHERE id=? AND status='running'",
		lastErr, formatTime(nextRunAt), formatTime(time.Now().UTC()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RescheduleSoftForRun is the run-token-scoped variant of RescheduleSoft.
func (s *Store) RescheduleSoftForRun(ctx context.Context, id, runToken string, nextRunAt time.Time, lastErr string, now time.Time) (bool, error) {
	ok, err := s.transitionWithRun(ctx,
		"UPDATE scheduler_job SET status='pending', last_error=?, next_run_at=?, run_token='', lease_until=NULL, updated_at=?, attempt=CASE WHEN attempt > 0 THEN attempt - 1 ELSE 0 END WHERE id=? AND run_token=? AND status='running'",
		[]any{lastErr, formatTime(nextRunAt), formatTime(now), id, runToken}, runToken, RunStatusFailed, lastErr, now)
	if err != nil {
		return false, err
	}
	return ok, nil
}

// RenewLease extends the lease of a running attempt that still owns runToken.
// A superseded attempt therefore cannot keep a job alive after recovery.
func (s *Store) RenewLease(ctx context.Context, id, runToken string, leaseUntil, now time.Time) (bool, error) {
	if runToken == "" {
		return false, nil
	}
	res, err := s.exec(ctx, "UPDATE scheduler_job SET lease_until=?, updated_at=? WHERE id=? AND run_token=? AND status='running'",
		formatTime(leaseUntil), formatTime(now), id, runToken)
	if err != nil {
		return false, fmt.Errorf("scheduler: renew lease: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// CompletePeriodicForRun completes a successful periodic attempt on the same
// row: back to pending with attempt and last_error reset and next_run_at set to
// the supplied next cycle. The update is guarded by the attempt's run_token.
func (s *Store) CompletePeriodicForRun(ctx context.Context, id, runToken string, nextRunAt, now time.Time) (bool, error) {
	ok, err := s.transitionWithRun(ctx,
		"UPDATE scheduler_job SET status='pending', attempt=0, last_error='', next_run_at=?, run_token='', lease_until=NULL, updated_at=? WHERE id=? AND run_token=? AND status='running' AND kind='periodic'",
		[]any{formatTime(nextRunAt), formatTime(now), id, runToken}, runToken, RunStatusDone, "", now)
	if err != nil {
		return false, fmt.Errorf("scheduler: complete periodic: %w", err)
	}
	return ok, nil
}

// KeepPeriodicForRun keeps an exhausted periodic job alive: it returns to
// pending with attempt reset, last_error retained and next_run_at at the next
// cycle instead of entering a terminal failed state.
func (s *Store) KeepPeriodicForRun(ctx context.Context, id, runToken string, nextRunAt time.Time, lastErr string, now time.Time) (bool, error) {
	ok, err := s.transitionWithRun(ctx,
		"UPDATE scheduler_job SET status='pending', attempt=0, last_error=?, next_run_at=?, run_token='', lease_until=NULL, updated_at=? WHERE id=? AND run_token=? AND status='running' AND kind='periodic'",
		[]any{lastErr, formatTime(nextRunAt), formatTime(now), id, runToken}, runToken, RunStatusFailed, lastErr, now)
	if err != nil {
		return false, fmt.Errorf("scheduler: keep periodic alive: %w", err)
	}
	return ok, nil
}

// transitionWithRun applies a run_token-guarded job transition and, only when
// the CAS succeeded, closes the matching scheduler_run row in the same
// transaction. Stale-token writes therefore leave both job and run untouched.
func (s *Store) transitionWithRun(ctx context.Context, q string, args []any, runToken, runStatus, runErr string, now time.Time) (bool, error) {
	if runToken == "" {
		return false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.rebind(q), args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	if runStatus != "" {
		if _, err := s.finishRunTx(ctx, tx, runToken, runStatus, runErr, now); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
