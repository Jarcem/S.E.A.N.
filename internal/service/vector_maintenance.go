package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/backend"
)

// Storage-governance vector maintenance (design §5.3.4 / §5.5.1).
//
// RunLanceMaintenance is the handler for the periodic `lance_maintenance` job.
// It asks the LanceDB worker to compact fragments and clean old versions via
// POST /maintain (immediately 202 + job_id), then polls GET /stats up to
// vector_maintenance_wait_seconds. The resulting snapshot is persisted in the
// `lance_stats` setting for monitoring/alerts/metrics:
//
//   - completed job: state=ok|failed, ok reflects last_maintenance.ok; a failed
//     job returns an error so the scheduler retries;
//   - wait limit reached while the worker is still running: state=running, the
//     handler returns nil (the next cycle first checks the in-flight job again
//     instead of starting a new one, so the scheduler is never blocked);
//   - maintenance RPC failure: state=failed and an error is returned.
//
// When the configured Search backend is nil (SEARCH_BACKEND=embedded) or does
// not implement backend.MaintenanceBackend, the handler is a no-op success.

const (
	lanceStatsSetting            = "lance_stats"
	lanceMaintenanceJobType      = "lance_maintenance"
	lanceMaintenanceStateOK      = "ok"
	lanceMaintenanceStateFailed  = "failed"
	lanceMaintenanceStateRunning = "running"

	defaultLanceMaintenanceWaitSeconds = 30
	minLanceMaintenanceWaitSeconds     = 5
	maxLanceMaintenanceWaitSeconds     = 600
)

// vectorMaintenancePollInterval is the delay between /stats polls while a
// maintenance job is in flight. It is a variable so tests can shorten it.
var vectorMaintenancePollInterval = time.Second

// LanceStats is the snapshot persisted in the `lance_stats` setting. It embeds
// the worker /stats fields plus job/observation metadata so metrics and alerts
// can read one setting without calling the worker.
type LanceStats struct {
	Version         int64                     `json:"version"`
	Rows            int64                     `json:"rows"`
	DeletedRows     int64                     `json:"deleted_rows"`
	Fragments       int64                     `json:"fragments"`
	SmallFragments  int64                     `json:"small_fragments"`
	TotalBytes      int64                     `json:"total_bytes"`
	Indices         []string                  `json:"indices"`
	FTSReady        bool                      `json:"fts_ready"`
	LastMaintenance backend.MaintenanceStatus `json:"last_maintenance"`
	JobID           string                    `json:"job_id,omitempty"`
	State           string                    `json:"state"`
	StartedAt       string                    `json:"started_at,omitempty"`
	FinishedAt      string                    `json:"finished_at,omitempty"`
	CheckedAt       string                    `json:"checked_at"`
	Error           string                    `json:"error,omitempty"`
	OK              bool                      `json:"ok"`
}

// EffectiveVectorMaintenanceInterval returns the cadence for the next
// `lance_maintenance` schedule. SEAN_VECTOR_MAINTENANCE_INTERVAL overrides the
// persisted operations config; otherwise vector_maintenance_interval_hours
// (default 1) applies.
func (s *Service) EffectiveVectorMaintenanceInterval(ctx context.Context) time.Duration {
	if d, ok := envDuration("SEAN_VECTOR_MAINTENANCE_INTERVAL"); ok {
		return d
	}
	if ops, err := s.LoadOperationsConfig(ctx); err == nil && ops.VectorMaintenanceIntervalHours > 0 {
		return time.Duration(ops.VectorMaintenanceIntervalHours) * time.Hour
	}
	return time.Hour
}

// RescheduleLanceMaintenance moves the pending `lance_maintenance` job to the
// next interval computed from current config/env. Callers that save
// OperationsConfig should invoke it so interval changes apply immediately.
func (s *Service) RescheduleLanceMaintenance(ctx context.Context) error {
	if s.Sched == nil {
		return nil
	}
	_, err := s.Sched.ReschedulePendingByType(ctx, lanceMaintenanceJobType, time.Now().UTC().Add(s.EffectiveVectorMaintenanceInterval(ctx)))
	return err
}

// VectorMaintenanceStats reads the persisted `lance_stats` snapshot. found is
// false when no maintenance snapshot has been written yet.
func (s *Service) VectorMaintenanceStats(ctx context.Context) (LanceStats, bool, error) {
	var zero LanceStats
	raw, ok, err := s.St.GetSetting(ctx, lanceStatsSetting)
	if err != nil {
		return zero, false, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return zero, false, nil
	}
	var out LanceStats
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return zero, false, fmt.Errorf("parse %s: %w", lanceStatsSetting, err)
	}
	if out.Indices == nil {
		out.Indices = []string{}
	}
	return out, true, nil
}

func (s *Service) saveLanceStats(ctx context.Context, rec LanceStats) error {
	if rec.Indices == nil {
		rec.Indices = []string{}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	err = s.St.SetSetting(ctx, lanceStatsSetting, string(raw))
	if err != nil && ctx.Err() != nil {
		// The job's context was canceled (e.g. shutdown/timeout of a previous
		// cycle). Persist the observation with a short detached context so the
		// next process/cycle can still see the running job or failure.
		saveCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return s.St.SetSetting(saveCtx, lanceStatsSetting, string(raw))
	}
	return err
}

func (s *Service) lanceMaintenanceBackend() (backend.MaintenanceBackend, bool) {
	if s.Search == nil {
		return nil, false
	}
	mb, ok := s.Search.(backend.MaintenanceBackend)
	if !ok {
		return nil, false
	}
	return mb, true
}

// RunLanceMaintenance is the periodic `lance_maintenance` handler. See the
// package-level comment above for the completion/timeout/failure semantics.
func (s *Service) RunLanceMaintenance(ctx context.Context) error {
	mb, ok := s.lanceMaintenanceBackend()
	if !ok {
		return nil
	}
	ops, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		// Fall back to defaults rather than disabling maintenance on a corrupt
		// config; the config-save path validates new values.
		ops = DefaultOperationsConfig()
	}
	waitSeconds := clampLanceMaintenanceWaitSeconds(ops.VectorMaintenanceWaitSeconds)
	req := backend.MaintenanceRequest{
		CleanupOlderThanSeconds: s.vectorCleanupOlderThanSeconds(ops),
		DeleteUnverified:        s.vectorDeleteUnverified(),
		Compact:                 true,
	}
	return s.runLanceMaintenance(ctx, mb, req, time.Duration(waitSeconds)*time.Second, vectorMaintenancePollInterval)
}

func clampLanceMaintenanceWaitSeconds(seconds int) int {
	switch {
	case seconds <= 0:
		return defaultLanceMaintenanceWaitSeconds
	case seconds < minLanceMaintenanceWaitSeconds:
		return minLanceMaintenanceWaitSeconds
	case seconds > maxLanceMaintenanceWaitSeconds:
		return maxLanceMaintenanceWaitSeconds
	default:
		return seconds
	}
}

// vectorCleanupOlderThanSeconds resolves the version-retention window passed to
// the worker. SEAN_VECTOR_CLEANUP_OLDER_THAN accepts seconds or a Go duration
// (e.g. "3600", "1h", "30m") and may explicitly be 0 for an offline cleanup;
// otherwise vector_version_retention_hours (default 1) applies. Normal
// maintenance never sends 0 unless that override says so.
func (s *Service) vectorCleanupOlderThanSeconds(ops OperationsConfig) int {
	if raw, ok := os.LookupEnv("SEAN_VECTOR_CLEANUP_OLDER_THAN"); ok {
		if seconds, ok := parseLanceCleanupWindow(raw); ok {
			return seconds
		}
	}
	hours := ops.VectorVersionRetentionHours
	if hours <= 0 {
		hours = DefaultOperationsConfig().VectorVersionRetentionHours
	}
	if hours <= 0 {
		hours = 1
	}
	return hours * 3600
}

func parseLanceCleanupWindow(raw string) (int, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(text); err == nil {
		if n >= 0 {
			return n, true
		}
		return 0, false
	}
	if d, err := time.ParseDuration(text); err == nil && d >= 0 {
		return int(d / time.Second), true
	}
	return 0, false
}

// vectorDeleteUnverified defaults to true only for a single-writer embedded
// worker (SEAN_WORKER_MODE=embedded). External/multi-instance deployments
// default to false; SEAN_LANCE_DELETE_UNVERIFIED explicitly overrides either
// way (true enables, false disables).
func (s *Service) vectorDeleteUnverified() bool {
	if raw, ok := os.LookupEnv("SEAN_LANCE_DELETE_UNVERIFIED"); ok {
		if value, ok := parseLanceBool(raw); ok {
			return value
		}
	}
	return strings.EqualFold(strings.TrimSpace(s.Cfg.WorkerMode), "embedded")
}

func parseLanceBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

type lancePollOutcome int

const (
	lancePollCompleted lancePollOutcome = iota
	lancePollTimeout
	lancePollCanceled
)

func (s *Service) runLanceMaintenance(ctx context.Context, mb backend.MaintenanceBackend, req backend.MaintenanceRequest, wait, poll time.Duration) error {
	if wait <= 0 {
		wait = defaultLanceMaintenanceWaitSeconds * time.Second
	}
	if poll <= 0 {
		poll = time.Second
	}
	nowFn := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }

	// A previous cycle may have hit the wait limit and returned while the
	// worker job was still running: observe that job first instead of starting
	// another one. Only resume when the worker still reports that exact job:
	// after a worker restart the process-local job is gone (or a different job
	// is running), so a stale persisted job id must not be polled until the
	// wait limit or reported as failed; fall through and start/join a fresh
	// single-flight maintenance job instead.
	prev, found, _ := s.VectorMaintenanceStats(ctx)
	if found && prev.State == lanceMaintenanceStateRunning && prev.JobID != "" {
		current, currentErr := mb.Stats(ctx)
		if currentErr != nil || current.MaintenanceJobID != prev.JobID {
			// The worker restarted or lost/changed the job. Proceeding to the
			// normal start path below calls Stats again for the real baseline
			// and starts (or joins) a fresh maintenance job.
		} else {
			fallback := vectorStatsFromRecord(prev)
			outcome, stats, pollErr := pollLanceMaintenance(ctx, mb, prev.LastMaintenance, fallback, wait, poll)
			switch outcome {
			case lancePollCompleted:
				rec := lanceStatsRecord(stats, prev.JobID, prev.StartedAt)
				ok := stats.LastMaintenance.OK && stats.Error == ""
				rec.OK = ok
				rec.State = lanceMaintenanceStateFailed
				if ok {
					rec.State = lanceMaintenanceStateOK
				}
				rec.FinishedAt = nowFn()
				rec.Error = firstNonEmpty(stats.LastMaintenance.Error, stats.Error)
				if rec.StartedAt == "" {
					rec.StartedAt = rec.FinishedAt
				}
				if !ok || rec.Error != "" {
					rec.OK = false
					rec.State = lanceMaintenanceStateFailed
				}
				if err := s.saveLanceStats(ctx, rec); err != nil {
					return fmt.Errorf("lance maintenance: save stats for job %s: %w", prev.JobID, err)
				}
				if !rec.OK {
					return fmt.Errorf("lance maintenance job %s failed: %s", prev.JobID, rec.Error)
				}
				return nil
			case lancePollCanceled:
				rec := lanceStatsRecord(stats, prev.JobID, prev.StartedAt)
				rec.State = lanceMaintenanceStateRunning
				rec.OK = false
				rec.CheckedAt = nowFn()
				if pollErr != nil {
					rec.Error = pollErr.Error()
				}
				_ = s.saveLanceStats(ctx, rec)
				return pollErr
			default:
				rec := lanceStatsRecord(stats, prev.JobID, prev.StartedAt)
				rec.State = lanceMaintenanceStateRunning
				rec.OK = false
				rec.CheckedAt = nowFn()
				if pollErr != nil {
					rec.Error = pollErr.Error()
				}
				if err := s.saveLanceStats(ctx, rec); err != nil {
					return fmt.Errorf("lance maintenance: save running stats for job %s: %w", prev.JobID, err)
				}
				return nil
			}
		}
	}

	startedAt := nowFn()
	before, err := mb.Stats(ctx)
	if err != nil {
		rec := LanceStats{
			State:      lanceMaintenanceStateFailed,
			OK:         false,
			StartedAt:  startedAt,
			FinishedAt: nowFn(),
			CheckedAt:  nowFn(),
			Indices:    []string{},
			Error:      fmt.Sprintf("stats before maintenance: %v", err),
		}
		rec = mergeLanceStatsFallback(prev, found, rec)
		_ = s.saveLanceStats(ctx, rec)
		return fmt.Errorf("lance maintenance: stats before start: %w", err)
	}
	baseline := before.LastMaintenance

	jobID, err := mb.Maintain(ctx, req)
	if err != nil {
		rec := lanceStatsRecord(before, "", startedAt)
		rec.State = lanceMaintenanceStateFailed
		rec.OK = false
		rec.FinishedAt = nowFn()
		rec.CheckedAt = rec.FinishedAt
		rec.Error = fmt.Sprintf("start maintenance: %v", err)
		_ = s.saveLanceStats(ctx, rec)
		return fmt.Errorf("lance maintenance: start job: %w", err)
	}

	outcome, stats, pollErr := pollLanceMaintenance(ctx, mb, baseline, before, wait, poll)
	switch outcome {
	case lancePollCompleted:
		rec := lanceStatsRecord(stats, jobID, startedAt)
		rec.OK = stats.LastMaintenance.OK && stats.Error == ""
		rec.State = lanceMaintenanceStateFailed
		if rec.OK {
			rec.State = lanceMaintenanceStateOK
		}
		rec.FinishedAt = nowFn()
		rec.Error = firstNonEmpty(stats.LastMaintenance.Error, stats.Error)
		if rec.Error != "" {
			rec.OK = false
			rec.State = lanceMaintenanceStateFailed
		}
		if err := s.saveLanceStats(ctx, rec); err != nil {
			return fmt.Errorf("lance maintenance: save stats for job %s: %w", jobID, err)
		}
		if !rec.OK {
			return fmt.Errorf("lance maintenance job %s failed: %s", jobID, rec.Error)
		}
		return nil
	case lancePollCanceled:
		rec := lanceStatsRecord(stats, jobID, startedAt)
		rec.State = lanceMaintenanceStateRunning
		rec.OK = false
		rec.CheckedAt = nowFn()
		if pollErr != nil {
			rec.Error = pollErr.Error()
		}
		_ = s.saveLanceStats(ctx, rec)
		return pollErr
	default:
		// Wait limit reached while the worker is still running: keep the job id
		// and return nil so the scheduler is not blocked; the next cycle checks
		// this job again (and can alert from state=running).
		rec := lanceStatsRecord(stats, jobID, startedAt)
		rec.State = lanceMaintenanceStateRunning
		rec.OK = false
		rec.CheckedAt = nowFn()
		if pollErr != nil {
			rec.Error = pollErr.Error()
		}
		if err := s.saveLanceStats(ctx, rec); err != nil {
			return fmt.Errorf("lance maintenance: save running stats for job %s: %w", jobID, err)
		}
		return nil
	}
}

// pollLanceMaintenance polls Stats until last_maintenance.at changes from the
// baseline (a run finished), the wait limit elapses, or ctx is canceled. The
// returned stats are the last successfully fetched snapshot, or fallback when
// every Stats call failed.
func pollLanceMaintenance(ctx context.Context, mb backend.MaintenanceBackend, baseline backend.MaintenanceStatus, fallback backend.VectorStats, wait, poll time.Duration) (lancePollOutcome, backend.VectorStats, error) {
	last := fallback
	var lastErr error
	deadline := time.Now().Add(wait)
	for {
		stats, err := mb.Stats(ctx)
		if err != nil {
			lastErr = err
		} else {
			last = stats
			lastErr = nil
			if stats.LastMaintenance.At != baseline.At {
				return lancePollCompleted, stats, nil
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return lancePollTimeout, last, lastErr
		}
		sleep := poll
		if sleep > remaining {
			sleep = remaining
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return lancePollCanceled, last, ctx.Err()
		case <-timer.C:
		}
	}
}

func lanceStatsRecord(st backend.VectorStats, jobID, startedAt string) LanceStats {
	indices := append([]string(nil), st.Indices...)
	if indices == nil {
		indices = []string{}
	}
	return LanceStats{
		Version:         st.Version,
		Rows:            st.Rows,
		DeletedRows:     st.DeletedRows,
		Fragments:       st.Fragments,
		SmallFragments:  st.SmallFragments,
		TotalBytes:      st.TotalBytes,
		Indices:         indices,
		FTSReady:        st.FTSReady,
		LastMaintenance: st.LastMaintenance,
		JobID:           jobID,
		StartedAt:       startedAt,
		CheckedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func vectorStatsFromRecord(rec LanceStats) backend.VectorStats {
	return backend.VectorStats{
		Version:         rec.Version,
		Rows:            rec.Rows,
		DeletedRows:     rec.DeletedRows,
		Fragments:       rec.Fragments,
		SmallFragments:  rec.SmallFragments,
		TotalBytes:      rec.TotalBytes,
		Indices:         append([]string(nil), rec.Indices...),
		FTSReady:        rec.FTSReady,
		LastMaintenance: rec.LastMaintenance,
		Error:           rec.Error,
	}
}

// mergeLanceStatsFallback keeps the most recent known table numbers when a
// failure happens before the worker could return fresh stats.
func mergeLanceStatsFallback(prev LanceStats, found bool, rec LanceStats) LanceStats {
	if !found {
		return rec
	}
	rec.Version = prev.Version
	rec.Rows = prev.Rows
	rec.DeletedRows = prev.DeletedRows
	rec.Fragments = prev.Fragments
	rec.SmallFragments = prev.SmallFragments
	rec.TotalBytes = prev.TotalBytes
	rec.Indices = append([]string(nil), prev.Indices...)
	rec.FTSReady = prev.FTSReady
	rec.LastMaintenance = prev.LastMaintenance
	rec.JobID = prev.JobID
	return rec
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
