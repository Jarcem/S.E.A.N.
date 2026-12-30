package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/scheduler"
)

// Storage-governance observability helpers (design §5.5). These read-only
// helpers are shared by /metrics, /api/admin/monitor and EvaluateAlerts so all
// three surfaces report the same values. Every helper is best-effort: missing
// tables/files/settings yield zero values instead of failing the caller, so an
// old database or a partial deployment can never break monitoring or scraping.

// DBSizeStats is the on-disk footprint of the primary database. For SQLite it
// includes the main file and the -wal/-shm sidecars plus the freelist size
// (freelist_count * page_size); PostgreSQL reports only its backend name.
type DBSizeStats struct {
	Backend       string `json:"backend"`
	Path          string `json:"path"`
	SizeBytes     int64  `json:"size_bytes"`
	WALBytes      int64  `json:"wal_bytes"`
	SHMBytes      int64  `json:"shm_bytes"`
	FreelistBytes int64  `json:"freelist_bytes"`
}

// BackupStats summarizes the managed backup archives (matched with the same
// rule as the pruner) and the retention policy read from OperationsConfig.
type BackupStats struct {
	Count         int    `json:"count"`
	TotalBytes    int64  `json:"total_bytes"`
	LastSuccessAt string `json:"last_success_at"`
	Keep          int    `json:"keep"`
	MaxTotalMB    int    `json:"max_total_mb"`
}

// IndexStorageStats reports the index reconciliation backlog for monitoring.
type IndexStorageStats struct {
	Dirty           int    `json:"dirty"`
	Stale           int    `json:"stale"`
	LastReconcileAt string `json:"last_reconcile_at"`
}

// DBFileStats reports SQLite database/sidecar sizes and freelist bytes. A
// non-SQLite backend (PostgreSQL) returns its backend name with empty path and
// zero sizes. Missing files are reported as 0.
func (s *Service) DBFileStats(ctx context.Context) DBSizeStats {
	if s == nil {
		return DBSizeStats{}
	}
	backend := ""
	if s.St != nil {
		backend = s.St.Backend
	}
	if backend == "" {
		backend = s.Cfg.DBBackend
	}
	if backend == "" {
		backend = "sqlite"
	}
	out := DBSizeStats{Backend: backend}
	if backend != "sqlite" {
		return out
	}
	path := strings.TrimSpace(s.Cfg.SQLitePath)
	if path == "" && strings.TrimSpace(s.Cfg.DataDir) != "" {
		path = filepath.Join(s.Cfg.DataDir, "sean.db")
	}
	out.Path = path
	out.SizeBytes = regularFileSize(path)
	out.WALBytes = regularFileSize(path + "-wal")
	out.SHMBytes = regularFileSize(path + "-shm")
	out.FreelistBytes = s.SQLiteFreelistStats(ctx)
	return out
}

// SQLiteFreelistStats returns freelist_count * page_size for a SQLite store
// (0 for PostgreSQL or on any error).
func (s *Service) SQLiteFreelistStats(ctx context.Context) int64 {
	if s == nil || s.St == nil || s.St.DB == nil || s.St.Backend != "sqlite" {
		return 0
	}
	var freelist, pageSize int64
	if err := s.St.DB.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelist); err != nil {
		return 0
	}
	if err := s.St.DB.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		return 0
	}
	if freelist <= 0 || pageSize <= 0 {
		return 0
	}
	return freelist * pageSize
}

func regularFileSize(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0
	}
	return info.Size()
}

// BackupStorageStats scans DataDir/backups for managed archives using the same
// filename rule and regular-file filter as the backup pruner, so ad-hoc files,
// pre-v* directories and upgrade anchors are never counted as backups.
func (s *Service) BackupStorageStats(ctx context.Context) BackupStats {
	out := BackupStats{Keep: DefaultOperationsConfig().BackupKeep}
	if s == nil {
		return out
	}
	ops, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		ops = DefaultOperationsConfig()
	}
	out.Keep = ops.BackupKeep
	if out.Keep < 1 {
		out.Keep = DefaultOperationsConfig().BackupKeep
	}
	out.MaxTotalMB = ops.BackupMaxTotalMB
	if out.MaxTotalMB < 0 {
		out.MaxTotalMB = 0
	}
	if s.St != nil {
		if raw, ok, err := s.St.GetSetting(ctx, "backup_last_success_at"); err == nil && ok {
			out.LastSuccessAt = strings.TrimSpace(raw)
		}
	}
	if strings.TrimSpace(s.Cfg.DataDir) == "" {
		return out
	}
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !backupFileNameRE.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out.Count++
		out.TotalBytes += info.Size()
	}
	return out
}

// IndexStorageStats reports the dirty/stale index backlog and the last
// reconcile timestamp. Query errors are treated as zero so monitoring remains
// available on an old schema.
func (s *Service) IndexStorageStats(ctx context.Context, now time.Time) IndexStorageStats {
	var out IndexStorageStats
	if s == nil || s.St == nil {
		return out
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if n, err := s.St.CountDirtyKnowledgeIndex(ctx); err == nil {
		out.Dirty = n
	}
	if n, err := s.St.CountStaleKnowledgeIndex(ctx, now.UTC().Format(time.RFC3339Nano)); err == nil {
		out.Stale = n
	}
	if raw, ok, err := s.St.GetSetting(ctx, IndexReconcileLastRunSettingKey); err == nil && ok {
		out.LastReconcileAt = strings.TrimSpace(raw)
	}
	return out
}

// RetentionDeletedTotals returns the cumulative per-table retention deletion
// counters. Every tracked table is present (0 when no deletions were recorded)
// and an unknown/corrupt stored value degrades to zeros.
func (s *Service) RetentionDeletedTotals(ctx context.Context) map[string]int64 {
	totals := make(map[string]int64, len(retentionDeletedTotalTables))
	for _, table := range retentionDeletedTotalTables {
		totals[table] = 0
	}
	if s == nil || s.St == nil {
		return totals
	}
	raw, ok, err := s.St.GetSetting(ctx, RetentionDeletedTotalsSetting)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return totals
	}
	var stored map[string]int64
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return totals
	}
	for table, n := range stored {
		if n < 0 {
			n = 0
		}
		totals[table] = n
	}
	return totals
}

// SchedulerPendingChains returns pending scheduler_job rows grouped by job type
// across all kinds. A missing table/Sched store yields an empty map and an
// error that callers may ignore.
func (s *Service) SchedulerPendingChains(ctx context.Context) (map[string]int, error) {
	if s == nil || s.St == nil {
		return map[string]int{}, nil
	}
	if s.Sched != nil {
		m, err := s.Sched.CountPendingChainsByType(ctx)
		if m == nil {
			m = map[string]int{}
		}
		return m, err
	}
	return s.rawSchedulerGroupCounts(ctx, "SELECT job_type, COUNT(*) FROM scheduler_job WHERE status='pending' GROUP BY job_type ORDER BY job_type")
}

// SchedulerPendingPeriodicChains returns per-type pending counts for periodic
// rows only (0 while the singleton row is running).
func (s *Service) SchedulerPendingPeriodicChains(ctx context.Context) (map[string]int, error) {
	if s == nil || s.St == nil {
		return map[string]int{}, nil
	}
	if s.Sched != nil {
		m, err := s.Sched.CountPendingPeriodicChainsByType(ctx)
		if m == nil {
			m = map[string]int{}
		}
		return m, err
	}
	return s.rawSchedulerGroupCounts(ctx, "SELECT job_type, SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END) FROM scheduler_job WHERE kind='periodic' GROUP BY job_type ORDER BY job_type")
}

// SchedulerPeriodicJobs lists every periodic job row. A missing table yields
// an empty list.
func (s *Service) SchedulerPeriodicJobs(ctx context.Context) ([]scheduler.Job, error) {
	if s == nil || s.St == nil {
		return []scheduler.Job{}, nil
	}
	if s.Sched != nil {
		jobs, err := s.Sched.ListPeriodicJobs(ctx)
		if jobs == nil {
			jobs = []scheduler.Job{}
		}
		return jobs, err
	}
	jobs, err := s.rawSchedulerJobs(ctx, "kind='periodic'", "job_type, id")
	if jobs == nil {
		jobs = []scheduler.Job{}
	}
	return jobs, err
}

// SchedulerPeriodicFailures lists periodic jobs carrying a non-empty
// last_error (typically kept alive after exhausting a cycle's retry budget).
func (s *Service) SchedulerPeriodicFailures(ctx context.Context) ([]scheduler.Job, error) {
	if s == nil || s.St == nil {
		return []scheduler.Job{}, nil
	}
	if s.Sched != nil {
		jobs, err := s.Sched.ListPeriodicFailures(ctx)
		if jobs == nil {
			jobs = []scheduler.Job{}
		}
		return jobs, err
	}
	jobs, err := s.rawSchedulerJobs(ctx, "kind='periodic' AND last_error <> ''", "job_type, id")
	if jobs == nil {
		jobs = []scheduler.Job{}
	}
	return jobs, err
}

// SchedulerRecentRuns returns recent scheduler_run history (newest first).
func (s *Service) SchedulerRecentRuns(ctx context.Context, limit int) ([]scheduler.Run, error) {
	if s == nil || s.St == nil {
		return []scheduler.Run{}, nil
	}
	if s.Sched != nil {
		runs, err := s.Sched.ListRecentRuns(ctx, "", limit)
		if runs == nil {
			runs = []scheduler.Run{}
		}
		return runs, err
	}
	runs, err := s.rawSchedulerRuns(ctx, limit)
	if runs == nil {
		runs = []scheduler.Run{}
	}
	return runs, err
}

// SchedulerTerminalRows counts terminal (done/failed) scheduler_job rows.
func (s *Service) SchedulerTerminalRows(ctx context.Context) (int64, error) {
	if s == nil || s.St == nil {
		return 0, nil
	}
	if s.Sched != nil {
		return s.Sched.CountTerminalJobs(ctx)
	}
	var n int64
	err := s.St.DB.QueryRowContext(ctx, rebindServiceQuery(s.St.Backend, "SELECT COUNT(*) FROM scheduler_job WHERE status IN ('done','failed')")).Scan(&n)
	return n, err
}

// SchedulerTerminalBefore counts terminal scheduler_job rows whose updated_at
// is older than cutoff (RFC3339Nano string).
func (s *Service) SchedulerTerminalBefore(ctx context.Context, cutoff string) (int64, error) {
	if s == nil || s.St == nil {
		return 0, nil
	}
	if s.Sched != nil {
		return s.Sched.CountTerminalBefore(ctx, cutoff)
	}
	var n int64
	err := s.St.DB.QueryRowContext(ctx, rebindServiceQuery(s.St.Backend, "SELECT COUNT(*) FROM scheduler_job WHERE status IN ('done','failed') AND updated_at < ?"), cutoff).Scan(&n)
	return n, err
}

// SchedulerJobsByTypeStatus groups scheduler_job rows by job type and status.
func (s *Service) SchedulerJobsByTypeStatus(ctx context.Context) ([]scheduler.JobCount, error) {
	if s == nil || s.St == nil {
		return nil, nil
	}
	if s.Sched != nil {
		return s.Sched.CountJobsByTypeStatus(ctx)
	}
	rows, err := s.St.DB.QueryContext(ctx, rebindServiceQuery(s.St.Backend, "SELECT job_type, status, COUNT(*) FROM scheduler_job GROUP BY job_type, status ORDER BY job_type, status"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []scheduler.JobCount{}
	for rows.Next() {
		var jc scheduler.JobCount
		var status string
		if err := rows.Scan(&jc.JobType, &status, &jc.Count); err != nil {
			return nil, err
		}
		jc.Status = scheduler.Status(status)
		out = append(out, jc)
	}
	return out, rows.Err()
}

// SchedulerRunsByTypeStatus groups scheduler_run rows by job type and status.
func (s *Service) SchedulerRunsByTypeStatus(ctx context.Context) ([]scheduler.RunCount, error) {
	if s == nil || s.St == nil {
		return nil, nil
	}
	if s.Sched != nil {
		return s.Sched.CountRunsByTypeStatus(ctx)
	}
	rows, err := s.St.DB.QueryContext(ctx, rebindServiceQuery(s.St.Backend, "SELECT job_type, status, COUNT(*) FROM scheduler_run GROUP BY job_type, status ORDER BY job_type, status"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []scheduler.RunCount{}
	for rows.Next() {
		var rc scheduler.RunCount
		if err := rows.Scan(&rc.JobType, &rc.Status, &rc.Count); err != nil {
			return nil, err
		}
		out = append(out, rc)
	}
	return out, rows.Err()
}

func (s *Service) rawSchedulerGroupCounts(ctx context.Context, query string) (map[string]int, error) {
	out := map[string]int{}
	rows, err := s.St.DB.QueryContext(ctx, rebindServiceQuery(s.St.Backend, query))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var jobType string
		var n int64
		if err := rows.Scan(&jobType, &n); err != nil {
			return out, err
		}
		out[jobType] = int(n)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// rawSchedulerJobs is the read-only fallback used when no scheduler.Store is
// attached (for example API-only tests or tools) but the scheduler tables
// already exist in the shared database.
func (s *Service) rawSchedulerJobs(ctx context.Context, where, orderBy string) ([]scheduler.Job, error) {
	query := "SELECT id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until FROM scheduler_job"
	if where != "" {
		query += " WHERE " + where
	}
	if orderBy != "" {
		query += " ORDER BY " + orderBy
	}
	rows, err := s.St.DB.QueryContext(ctx, rebindServiceQuery(s.St.Backend, query))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []scheduler.Job{}
	for rows.Next() {
		var (
			j                                    scheduler.Job
			payload, status, lastErr             string
			nextRun, created, updated, kind, tok string
			lease                                sql.NullString
		)
		if err := rows.Scan(&j.ID, &j.Type, &payload, &status, &j.Attempt, &lastErr,
			&nextRun, &created, &updated, &kind, &tok, &lease); err != nil {
			return nil, err
		}
		j.Payload = json.RawMessage(payload)
		j.Status = scheduler.Status(status)
		j.LastError = lastErr
		j.NextRunAt = parseSchedulerTime(nextRun)
		j.CreatedAt = parseSchedulerTime(created)
		j.UpdatedAt = parseSchedulerTime(updated)
		j.Kind = kind
		j.RunToken = tok
		if lease.Valid && strings.TrimSpace(lease.String) != "" {
			t := parseSchedulerTime(lease.String)
			if !t.IsZero() {
				j.LeaseUntil = &t
			}
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Service) rawSchedulerRuns(ctx context.Context, limit int) ([]scheduler.Run, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.St.DB.QueryContext(ctx,
		rebindServiceQuery(s.St.Backend, "SELECT id,job_type,kind,started_at,finished_at,status,attempt,error,duration_ms FROM scheduler_run ORDER BY started_at DESC, id DESC LIMIT ?"),
		limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []scheduler.Run{}
	for rows.Next() {
		var (
			r                       scheduler.Run
			started, status, errStr string
			finished                sql.NullString
		)
		if err := rows.Scan(&r.ID, &r.JobType, &r.Kind, &started, &finished, &status, &r.Attempt, &errStr, &r.DurationMS); err != nil {
			return nil, err
		}
		r.StartedAt = parseSchedulerTime(started)
		if finished.Valid && strings.TrimSpace(finished.String) != "" {
			t := parseSchedulerTime(finished.String)
			if !t.IsZero() {
				r.FinishedAt = &t
			}
		}
		r.Status = status
		r.Error = errStr
		if r.Kind == "" {
			r.Kind = scheduler.KindOneshot
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func parseSchedulerTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return t
}
