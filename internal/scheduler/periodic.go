package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PeriodicSpec declares one periodic job type to the executor. Type is the
// job_type; Interval is read on every completion so configuration changes take
// effect without a restart; Handler executes one cycle.
type PeriodicSpec struct {
	Type     string
	Interval func(ctx context.Context) time.Duration
	Handler  HandlerFunc
}

// PeriodicType describes a periodic job type for schema helpers
// (ConsolidateLegacyPeriodic, EnsurePeriodic). Interval is read when a missing
// canonical row needs a next_run_at.
type PeriodicType struct {
	Type     string
	Interval func(ctx context.Context) time.Duration
}

const fallbackPeriodicInterval = time.Hour

func periodicIntervalFor(ctx context.Context, pt PeriodicType) time.Duration {
	if pt.Interval != nil {
		if d := pt.Interval(ctx); d > 0 {
			return d
		}
	}
	return fallbackPeriodicInterval
}

func normalizePeriodicTypes(periodicTypes []PeriodicType) []PeriodicType {
	seen := make(map[string]bool, len(periodicTypes))
	out := make([]PeriodicType, 0, len(periodicTypes))
	for _, pt := range periodicTypes {
		pt.Type = strings.TrimSpace(pt.Type)
		if pt.Type == "" || seen[pt.Type] {
			continue
		}
		seen[pt.Type] = true
		out = append(out, pt)
	}
	return out
}

// RegisterPeriodic registers a periodic job handler and its dynamic interval
// reader. It also makes the type part of the executor's periodic registry used
// by startup migration (ConsolidateLegacyPeriodic / EnsurePeriodic).
func (e *Executor) RegisterPeriodic(spec PeriodicSpec) {
	spec.Type = strings.TrimSpace(spec.Type)
	if spec.Type == "" {
		return
	}
	if spec.Interval == nil {
		spec.Interval = func(context.Context) time.Duration { return fallbackPeriodicInterval }
	}
	if spec.Handler != nil {
		e.handlers[spec.Type] = spec.Handler
	}
	if e.periodic == nil {
		e.periodic = map[string]PeriodicSpec{}
	}
	if _, exists := e.periodic[spec.Type]; !exists {
		e.periodicOrder = append(e.periodicOrder, spec.Type)
	}
	e.periodic[spec.Type] = spec
}

// PeriodicTypes returns the registered periodic types in registration order,
// suitable for passing to Store.ConsolidateLegacyPeriodic / EnsurePeriodic.
func (e *Executor) PeriodicTypes() []PeriodicType {
	out := make([]PeriodicType, 0, len(e.periodicOrder))
	for _, typ := range e.periodicOrder {
		spec := e.periodic[typ]
		out = append(out, PeriodicType{Type: spec.Type, Interval: spec.Interval})
	}
	return out
}

// periodicInterval reads the current interval for jobType. Unknown types (for
// example a periodic row left by a newer version while an old instance is
// running) fall back to one hour so the row is never marked terminal.
func (e *Executor) periodicInterval(ctx context.Context, jobType string) time.Duration {
	if e.periodic != nil {
		if spec, ok := e.periodic[jobType]; ok {
			if spec.Interval != nil {
				if d := spec.Interval(ctx); d > 0 {
					return d
				}
			}
		}
	}
	return fallbackPeriodicInterval
}

// ConsolidateResult reports what a legacy periodic consolidation pass changed.
// It feeds the scheduler_legacy_cleanup audit event.
type ConsolidateResult struct {
	PeriodicTypes        int   `json:"periodic_types"`
	DeletedLegacyRows    int64 `json:"deleted_legacy_rows"`
	CreatedPeriodicRows  int64 `json:"created_periodic_rows"`
	KeptPeriodicRows     int64 `json:"kept_periodic_rows"`
	RetainedPeriodicRows int64 `json:"retained_periodic_rows"`
	PrunedTerminalRows   int64 `json:"pruned_terminal_rows"`
	Batches              int   `json:"batches"`
}

type consolidateOptions struct {
	terminalBefore    time.Time
	terminalBeforeSet bool
	batchSize         int
}

// ConsolidateOption customizes ConsolidateLegacyPeriodic.
type ConsolidateOption func(*consolidateOptions)

// WithTerminalBefore prunes oneshot terminal jobs whose updated_at is before
// cutoff. Passing the zero time disables terminal pruning for the pass.
func WithTerminalBefore(cutoff time.Time) ConsolidateOption {
	return func(o *consolidateOptions) {
		o.terminalBefore = cutoff
		o.terminalBeforeSet = true
	}
}

// WithBatchSize overrides the default 5000-row deletion batch size.
func WithBatchSize(n int) ConsolidateOption {
	return func(o *consolidateOptions) {
		if n > 0 {
			o.batchSize = n
		}
	}
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func typeArgs(periodicTypes []PeriodicType) []any {
	args := make([]any, len(periodicTypes))
	for i, pt := range periodicTypes {
		args[i] = pt.Type
	}
	return args
}

// ConsolidateLegacyPeriodic merges legacy duplicate periodic chains into the
// single-row model and cleans terminal oneshot history beyond retention.
//
// The migration is idempotent and deletes in batches. It must run while no old
// instance is still running: if a legacy (non canonical-ID) running row exists
// for any periodic type, it aborts without changing anything and asks the
// operator to stop old instances first. Existing canonical rows are preserved
// (their next_run_at is never overwritten). Missing canonical rows are created
// with the earliest legacy pending next_run_at for that type, or now+interval
// when no legacy pending row exists.
func (s *Store) ConsolidateLegacyPeriodic(ctx context.Context, periodicTypes []PeriodicType, now time.Time, opts ...ConsolidateOption) (ConsolidateResult, error) {
	optsCfg := consolidateOptions{batchSize: 5000}
	for _, opt := range opts {
		if opt != nil {
			opt(&optsCfg)
		}
	}
	periodicTypes = normalizePeriodicTypes(periodicTypes)
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	if !optsCfg.terminalBeforeSet {
		optsCfg.terminalBefore = now.Add(-7 * 24 * time.Hour)
	} else {
		optsCfg.terminalBefore = optsCfg.terminalBefore.UTC()
	}
	res := ConsolidateResult{PeriodicTypes: len(periodicTypes)}

	if len(periodicTypes) > 0 {
		ph := placeholders(len(periodicTypes))
		args := typeArgs(periodicTypes)

		// 0) Refuse to touch legacy running rows: an old instance may still be
		// executing that chain. A canonical row that is running (same-version
		// multi-instance or a crashed process) is not a legacy row and is kept
		// for normal lease recovery.
		rows, err := s.query(ctx, "SELECT id, job_type FROM scheduler_job WHERE job_type IN ("+ph+") AND status='running' AND id <> ('periodic:' || job_type) ORDER BY job_type, id LIMIT 20", args...)
		if err != nil {
			return res, fmt.Errorf("scheduler: consolidate legacy periodic: inspect running rows: %w", err)
		}
		var running []string
		for rows.Next() {
			var id, typ string
			if err := rows.Scan(&id, &typ); err != nil {
				_ = rows.Close()
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: inspect running rows: %w", err)
			}
			running = append(running, typ+":"+id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return res, fmt.Errorf("scheduler: consolidate legacy periodic: inspect running rows: %w", err)
		}
		_ = rows.Close()
		if len(running) > 0 {
			return res, fmt.Errorf("scheduler: legacy periodic job(s) still running (%s); stop old instances before consolidating", strings.Join(running, ", "))
		}

		// 1) Record the earliest pending next_run_at per periodic type before
		// deleting legacy rows; a missing canonical row inherits it.
		earliest := map[string]time.Time{}
		erows, err := s.query(ctx, "SELECT job_type, MIN(next_run_at) FROM scheduler_job WHERE job_type IN ("+ph+") AND status='pending' GROUP BY job_type", args...)
		if err != nil {
			return res, fmt.Errorf("scheduler: consolidate legacy periodic: earliest pending: %w", err)
		}
		for erows.Next() {
			var typ, next string
			if err := erows.Scan(&typ, &next); err != nil {
				_ = erows.Close()
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: earliest pending: %w", err)
			}
			t, perr := parseTime(next)
			if perr != nil {
				_ = erows.Close()
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: bad next_run_at %q: %w", next, perr)
			}
			earliest[typ] = t
		}
		if err := erows.Err(); err != nil {
			_ = erows.Close()
			return res, fmt.Errorf("scheduler: consolidate legacy periodic: earliest pending: %w", err)
		}
		_ = erows.Close()

		// 2) Delete every old periodic row that is not the canonical row, in
		// batches. Legacy rows may be pending or historical done/failed rows.
		legacyWhere := "job_type IN (" + ph + ") AND id <> ('periodic:' || job_type)"
		for {
			ids, err := s.selectJobIDs(ctx, legacyWhere, args, optsCfg.batchSize)
			if err != nil {
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: list rows: %w", err)
			}
			if len(ids) == 0 {
				break
			}
			n, err := s.deleteJobIDs(ctx, ids)
			if err != nil {
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: delete rows: %w", err)
			}
			res.DeletedLegacyRows += n
			res.Batches++
		}

		// 3) Create missing canonical rows; preserve existing ones untouched
		// (notably their next_run_at).
		for _, pt := range periodicTypes {
			id := PeriodicID(pt.Type)
			_, gerr := s.Get(ctx, id)
			switch {
			case gerr == nil:
				if _, uerr := s.exec(ctx, "UPDATE scheduler_job SET kind='periodic' WHERE id=? AND kind<>'periodic'", id); uerr != nil {
					return res, fmt.Errorf("scheduler: consolidate legacy periodic: normalize %s: %w", id, uerr)
				}
				res.KeptPeriodicRows++
				continue
			case !errors.Is(gerr, ErrNotFound):
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: get %s: %w", id, gerr)
			}
			next, ok := earliest[pt.Type]
			if !ok || next.IsZero() {
				next = now.Add(periodicIntervalFor(ctx, pt))
			}
			er, ierr := s.exec(ctx, "INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING",
				id, pt.Type, "null", string(StatusPending), 0, "", formatTime(next), formatTime(now), formatTime(now), KindPeriodic, "", nil)
			if ierr != nil {
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: create %s: %w", id, ierr)
			}
			n, _ := er.RowsAffected()
			if n > 0 {
				res.CreatedPeriodicRows++
			} else {
				res.KeptPeriodicRows++
			}
		}
	}

	// 4) Prune oneshot terminal history beyond the retention cutoff, batched.
	if !optsCfg.terminalBefore.IsZero() {
		where := "kind='oneshot' AND status IN ('done','failed') AND updated_at < ?"
		args := []any{formatTime(optsCfg.terminalBefore)}
		for {
			ids, err := s.selectJobIDs(ctx, where, args, optsCfg.batchSize)
			if err != nil {
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: list terminal rows: %w", err)
			}
			if len(ids) == 0 {
				break
			}
			n, err := s.deleteJobIDs(ctx, ids)
			if err != nil {
				return res, fmt.Errorf("scheduler: consolidate legacy periodic: delete terminal rows: %w", err)
			}
			res.PrunedTerminalRows += n
			res.Batches++
		}
	}

	res.RetainedPeriodicRows = res.CreatedPeriodicRows + res.KeptPeriodicRows
	return res, nil
}

// EnsurePeriodicResult reports how many canonical periodic rows a pass created
// versus found already present.
type EnsurePeriodicResult struct {
	Created  int `json:"created"`
	Existing int `json:"existing"`
}

// EnsurePeriodic creates missing canonical periodic rows for the registered
// types. It is idempotent and never overwrites an existing row's next_run_at
// (or any other field) beyond normalizing kind to periodic.
func (s *Store) EnsurePeriodic(ctx context.Context, periodicTypes []PeriodicType, now time.Time) (EnsurePeriodicResult, error) {
	var res EnsurePeriodicResult
	periodicTypes = normalizePeriodicTypes(periodicTypes)
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	for _, pt := range periodicTypes {
		id := PeriodicID(pt.Type)
		_, gerr := s.Get(ctx, id)
		switch {
		case gerr == nil:
			if _, uerr := s.exec(ctx, "UPDATE scheduler_job SET kind='periodic' WHERE id=? AND kind<>'periodic'", id); uerr != nil {
				return res, fmt.Errorf("scheduler: ensure periodic %s: %w", id, uerr)
			}
			res.Existing++
			continue
		case !errors.Is(gerr, ErrNotFound):
			return res, fmt.Errorf("scheduler: ensure periodic %s: %w", id, gerr)
		}
		next := now.Add(periodicIntervalFor(ctx, pt))
		er, ierr := s.exec(ctx, "INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING",
			id, pt.Type, "null", string(StatusPending), 0, "", formatTime(next), formatTime(now), formatTime(now), KindPeriodic, "", nil)
		if ierr != nil {
			return res, fmt.Errorf("scheduler: ensure periodic %s: %w", id, ierr)
		}
		n, _ := er.RowsAffected()
		if n > 0 {
			res.Created++
		} else {
			res.Existing++
		}
	}
	return res, nil
}

// EnsurePeriodicConstraint creates the defensive partial unique index that
// allows at most one pending/running row per periodic job_type. It must run
// after legacy chains have been consolidated.
func (s *Store) EnsurePeriodicConstraint(ctx context.Context) error {
	const stmt = "CREATE UNIQUE INDEX IF NOT EXISTS uq_scheduler_periodic_pending ON scheduler_job(job_type) WHERE kind = 'periodic' AND status IN ('pending','running')"
	if _, err := s.db.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("scheduler: ensure periodic constraint: %w", err)
	}
	return nil
}

// PruneTerminalBefore deletes terminal oneshot jobs whose updated_at is older
// than cutoff and returns the number removed. Periodic rows are never touched.
func (s *Store) PruneTerminalBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	if cutoff.IsZero() {
		return 0, errors.New("scheduler: prune terminal cutoff is required")
	}
	res, err := s.exec(ctx, "DELETE FROM scheduler_job WHERE kind='oneshot' AND status IN ('done','failed') AND updated_at < ?", formatTime(cutoff))
	if err != nil {
		return 0, fmt.Errorf("scheduler: prune terminal jobs: %w", err)
	}
	n, err := res.RowsAffected()
	return n, err
}

func (s *Store) selectJobIDs(ctx context.Context, where string, args []any, limit int) ([]string, error) {
	q := "SELECT id FROM scheduler_job WHERE " + where + " ORDER BY id LIMIT ?"
	qargs := append(append([]any{}, args...), limit)
	rows, err := s.query(ctx, q, qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// deleteJobIDs deletes ids in bounded chunks so large migrations never exceed
// a backend's bind-parameter limit.
func (s *Store) deleteJobIDs(ctx context.Context, ids []string) (int64, error) {
	const chunk = 500
	var total int64
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]
		args := make([]any, len(part))
		for i, id := range part {
			args[i] = id
		}
		res, err := s.exec(ctx, "DELETE FROM scheduler_job WHERE id IN ("+placeholders(len(part))+")", args...)
		if err != nil {
			return total, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// ListPeriodicJobs returns every periodic job row ordered by job_type.
func (s *Store) ListPeriodicJobs(ctx context.Context) ([]Job, error) {
	rows, err := s.query(ctx, "SELECT "+jobCols+" FROM scheduler_job WHERE kind='periodic' ORDER BY job_type, id")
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
		out = append(out, j)
	}
	return out, rows.Err()
}

// ListPeriodicFailures returns periodic jobs carrying a non-empty last_error
// (typically kept alive after exhausting their retry budget for a cycle).
func (s *Store) ListPeriodicFailures(ctx context.Context) ([]Job, error) {
	rows, err := s.query(ctx, "SELECT "+jobCols+" FROM scheduler_job WHERE kind='periodic' AND last_error <> '' ORDER BY job_type, id")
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
		out = append(out, j)
	}
	return out, rows.Err()
}

// CountPendingChainsByType returns the number of pending rows grouped by
// job_type across all job kinds (oneshot and periodic). Periodic types should
// never exceed 1; alert rules should filter to periodic job types (or use
// CountPendingPeriodicChainsByType).
func (s *Store) CountPendingChainsByType(ctx context.Context) (map[string]int, error) {
	rows, err := s.query(ctx, "SELECT job_type, COUNT(*) FROM scheduler_job WHERE status='pending' GROUP BY job_type ORDER BY job_type")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var jobType string
		var n int64
		if err := rows.Scan(&jobType, &n); err != nil {
			return nil, err
		}
		out[jobType] = int(n)
	}
	return out, rows.Err()
}

// CountPendingPeriodicChainsByType returns, for every periodic job type
// present in the table, the number of pending rows (0 while the row is
// running). With the singleton model a periodic type should never exceed 1.
func (s *Store) CountPendingPeriodicChainsByType(ctx context.Context) (map[string]int, error) {
	rows, err := s.query(ctx, "SELECT job_type, SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END) FROM scheduler_job WHERE kind='periodic' GROUP BY job_type ORDER BY job_type")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var jobType string
		var n int64
		if err := rows.Scan(&jobType, &n); err != nil {
			return nil, err
		}
		out[jobType] = int(n)
	}
	return out, rows.Err()
}

// CountTerminalJobs returns the number of terminal (done/failed) scheduler_job
// rows across all kinds. Periodic jobs never enter a terminal state, so in
// practice this counts oneshot history (including any legacy periodic rows not
// yet consolidated).
func (s *Store) CountTerminalJobs(ctx context.Context) (int64, error) {
	var n int64
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM scheduler_job WHERE status IN ('done','failed')").Scan(&n)
	return n, err
}

// CountTerminalBefore returns the number of terminal (done/failed) jobs whose
// updated_at is older than cutoff (an RFC3339 / RFC3339Nano timestamp string).
// It is used by alerts to detect terminal rows that outlived retention.
func (s *Store) CountTerminalBefore(ctx context.Context, cutoff string) (int64, error) {
	if strings.TrimSpace(cutoff) == "" {
		return 0, errors.New("scheduler: cutoff is required")
	}
	var n int64
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM scheduler_job WHERE status IN ('done','failed') AND updated_at < ?", cutoff).Scan(&n)
	return n, err
}

// JobCount is one grouped scheduler_job count for monitoring.
type JobCount struct {
	JobType string `json:"job_type"`
	Status  Status `json:"status"`
	Count   int64  `json:"count"`
}

// CountJobsByTypeStatus groups scheduler_job rows by job type and status.
func (s *Store) CountJobsByTypeStatus(ctx context.Context) ([]JobCount, error) {
	rows, err := s.query(ctx, "SELECT job_type, status, COUNT(*) FROM scheduler_job GROUP BY job_type, status ORDER BY job_type, status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []JobCount{}
	for rows.Next() {
		var jc JobCount
		var status string
		if err := rows.Scan(&jc.JobType, &status, &jc.Count); err != nil {
			return nil, err
		}
		jc.Status = Status(status)
		out = append(out, jc)
	}
	return out, rows.Err()
}
