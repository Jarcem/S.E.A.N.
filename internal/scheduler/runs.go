package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Run history status values stored in scheduler_run.status.
const (
	RunStatusRunning = "running"
	RunStatusDone    = "done"
	RunStatusFailed  = "failed"
)

// Run is one scheduler_run row: metadata for a single attempt (no payload or
// handler result). FinishedAt is nil while the attempt is running.
type Run struct {
	ID         string     `json:"id"`
	JobType    string     `json:"job_type"`
	Kind       string     `json:"kind"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Status     string     `json:"status"`
	Attempt    int        `json:"attempt"`
	Error      string     `json:"error,omitempty"`
	DurationMS int64      `json:"duration_ms"`
}

const runCols = "id,job_type,kind,started_at,finished_at,status,attempt,error,duration_ms"

const createRunTableSQL = `CREATE TABLE IF NOT EXISTS scheduler_run (
  id TEXT PRIMARY KEY,
  job_type TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'oneshot',
  started_at TEXT NOT NULL,
  finished_at TEXT,
  status TEXT NOT NULL DEFAULT 'running',
  attempt INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0
)`

const createRunTypeStartedIndexSQL = "CREATE INDEX IF NOT EXISTS idx_scheduler_run_type_started ON scheduler_run(job_type, started_at)"
const createRunStartedIndexSQL = "CREATE INDEX IF NOT EXISTS idx_scheduler_run_started ON scheduler_run(started_at)"

func scanRun(sc interface{ Scan(dest ...any) error }) (Run, error) {
	var r Run
	var started, status, errStr string
	var finished sql.NullString
	if err := sc.Scan(&r.ID, &r.JobType, &r.Kind, &started, &finished, &status, &r.Attempt, &errStr, &r.DurationMS); err != nil {
		return r, err
	}
	var err error
	if r.StartedAt, err = parseTime(started); err != nil {
		return r, fmt.Errorf("scheduler: bad run started_at %q: %w", started, err)
	}
	if finished.Valid && finished.String != "" {
		t, perr := parseTime(finished.String)
		if perr != nil {
			return r, fmt.Errorf("scheduler: bad run finished_at %q: %w", finished.String, perr)
		}
		r.FinishedAt = &t
	}
	r.Status = status
	r.Error = errStr
	if r.Kind == "" {
		r.Kind = KindOneshot
	}
	return r, nil
}

// insertRun records a running attempt. The run ID is the job's run_token, so
// completion can update the exact attempt that was claimed.
func (s *Store) insertRun(ctx context.Context, j Job, startedAt time.Time) error {
	kind := j.Kind
	if kind == "" {
		kind = KindOneshot
	}
	if _, err := s.exec(ctx, "INSERT INTO scheduler_run(id,job_type,kind,started_at,status,attempt) VALUES(?,?,?,?,?,?)",
		j.RunToken, j.Type, kind, formatTime(startedAt), RunStatusRunning, j.Attempt); err != nil {
		return fmt.Errorf("scheduler: insert run: %w", err)
	}
	return nil
}

// FinishRun updates a scheduler_run row to done/failed with finished_at,
// error and duration_ms. It returns ok=false when no run row exists (for
// example run history was disabled when the attempt was claimed). finishRunTx
// lets the stale-recovery transaction reuse the same logic.
func (s *Store) FinishRun(ctx context.Context, runID, status, errMsg string, finishedAt time.Time) (bool, error) {
	if runID == "" {
		return false, nil
	}
	if status != RunStatusDone && status != RunStatusFailed {
		return false, fmt.Errorf("scheduler: invalid run status %q", status)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	ok, err := s.finishRunTx(ctx, tx, runID, status, errMsg, finishedAt)
	if err != nil || !ok {
		return ok, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) finishRunTx(ctx context.Context, tx *sql.Tx, runID, status, errMsg string, finishedAt time.Time) (bool, error) {
	if runID == "" {
		return false, nil
	}
	var startedStr string
	err := tx.QueryRowContext(ctx, s.rebind("SELECT started_at FROM scheduler_run WHERE id=?"), runID).Scan(&startedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	started, err := parseTime(startedStr)
	if err != nil {
		return false, fmt.Errorf("scheduler: bad run started_at %q: %w", startedStr, err)
	}
	finished := finishedAt.UTC()
	duration := finished.Sub(started).Milliseconds()
	if duration < 0 {
		duration = 0
	}
	res, err := tx.ExecContext(ctx, s.rebind("UPDATE scheduler_run SET status=?, finished_at=?, error=?, duration_ms=? WHERE id=?"),
		status, formatTime(finished), errMsg, duration, runID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListRecentRuns returns run history ordered newest first, optionally filtered
// by jobType. A blank jobType returns all types. limit defaults to 50 and is
// capped at 500.
func (s *Store) ListRecentRuns(ctx context.Context, jobType string, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	query := "SELECT " + runCols + " FROM scheduler_run"
	args := []any{}
	if strings.TrimSpace(jobType) != "" {
		query += " WHERE job_type = ?"
		args = append(args, jobType)
	}
	query += " ORDER BY started_at DESC, id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunCount is one grouped scheduler_run count for monitoring.
type RunCount struct {
	JobType string `json:"job_type"`
	Status  string `json:"status"`
	Count   int64  `json:"count"`
}

// CountRunsByTypeStatus groups scheduler_run rows by job type and status.
func (s *Store) CountRunsByTypeStatus(ctx context.Context) ([]RunCount, error) {
	rows, err := s.query(ctx, "SELECT job_type, status, COUNT(*) FROM scheduler_run GROUP BY job_type, status ORDER BY job_type, status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunCount{}
	for rows.Next() {
		var rc RunCount
		if err := rows.Scan(&rc.JobType, &rc.Status, &rc.Count); err != nil {
			return nil, err
		}
		out = append(out, rc)
	}
	return out, rows.Err()
}

// PruneRunsBefore deletes scheduler_run rows started before cutoff and returns
// the number removed.
func (s *Store) PruneRunsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.exec(ctx, "DELETE FROM scheduler_run WHERE started_at < ?", formatTime(cutoff))
	if err != nil {
		return 0, fmt.Errorf("scheduler: prune runs: %w", err)
	}
	n, err := res.RowsAffected()
	return n, err
}
