package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/backend"
)

// fakeMaintenanceBackend implements SearchBackend plus the optional
// ReplacingIndexer and MaintenanceBackend extensions.
type fakeMaintenanceBackend struct {
	mu            sync.Mutex
	stats         backend.VectorStats
	maintainCalls int
	statsCalls    int
	lastReq       backend.MaintenanceRequest
	failMaintain  error
	failStats     error

	autoComplete bool
	autoOK       bool
	autoErr      string
	autoAt       string
}

func newFakeMaintenanceBackend() *fakeMaintenanceBackend {
	return &fakeMaintenanceBackend{stats: backend.VectorStats{
		Version:  5,
		Rows:     10,
		Indices:  []string{"acl_policy_id_idx", "id_idx", "knowledge_id_idx", "text_idx"},
		FTSReady: true,
	}}
}

func (f *fakeMaintenanceBackend) Index(ctx context.Context, chunks []backend.IndexChunk) error {
	return nil
}

func (f *fakeMaintenanceBackend) IndexWithReplace(ctx context.Context, chunks []backend.IndexChunk, replaceKnowledgeIDs []string) (backend.IndexResult, error) {
	return backend.IndexResult{Indexed: len(chunks), Version: 1, ReplacedKnowledgeIDs: replaceKnowledgeIDs}, nil
}

func (f *fakeMaintenanceBackend) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	return nil, nil
}

func (f *fakeMaintenanceBackend) DeleteKnowledge(ctx context.Context, ids []string) error {
	return nil
}

func (f *fakeMaintenanceBackend) Health(ctx context.Context) error { return nil }

func (f *fakeMaintenanceBackend) Maintain(ctx context.Context, req backend.MaintenanceRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maintainCalls++
	f.lastReq = req
	if f.failMaintain != nil {
		return "", f.failMaintain
	}
	jobID := fmt.Sprintf("mnt-%d", f.maintainCalls)
	f.stats.MaintenanceJobID = jobID
	f.stats.MaintenanceJobStatus = "running"
	if f.autoComplete {
		at := f.autoAt
		if at == "" {
			at = fmt.Sprintf("2026-12-31T00:00:%02dZ", f.maintainCalls)
		}
		f.stats.LastMaintenance = backend.MaintenanceStatus{At: at, OK: f.autoOK, Error: f.autoErr}
		if f.autoOK {
			f.stats.MaintenanceJobStatus = "ok"
		} else {
			f.stats.MaintenanceJobStatus = "failed"
		}
		f.stats.Version++
	}
	return jobID, nil
}

func (f *fakeMaintenanceBackend) Stats(ctx context.Context) (backend.VectorStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statsCalls++
	if f.failStats != nil {
		return backend.VectorStats{}, f.failStats
	}
	st := f.stats
	st.Indices = append([]string(nil), f.stats.Indices...)
	return st, nil
}

func (f *fakeMaintenanceBackend) complete(at string, ok bool, errMsg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stats.LastMaintenance = backend.MaintenanceStatus{At: at, OK: ok, Error: errMsg}
	if ok {
		f.stats.MaintenanceJobStatus = "ok"
	} else {
		f.stats.MaintenanceJobStatus = "failed"
	}
	f.stats.Version++
}

// resetWorkerJob simulates a worker process restart: the process-local
// maintenance job is gone while the persisted Go-side record still points at
// the old job id.
func (f *fakeMaintenanceBackend) resetWorkerJob() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stats.MaintenanceJobID = ""
	f.stats.MaintenanceJobStatus = ""
	f.stats.MaintenanceJobStartedAt = ""
}

func (f *fakeMaintenanceBackend) snapshot() (int, int, backend.MaintenanceRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maintainCalls, f.statsCalls, f.lastReq
}

func readLanceStats(t *testing.T, s *Service) (LanceStats, bool) {
	t.Helper()
	rec, found, err := s.VectorMaintenanceStats(context.Background())
	if err != nil {
		t.Fatalf("VectorMaintenanceStats: %v", err)
	}
	return rec, found
}

func TestRunLanceMaintenanceNoopWithoutBackend(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	t.Setenv("SEAN_VECTOR_MAINTENANCE_INTERVAL", "")

	s, st, _ := testService(t)
	if err := s.RunLanceMaintenance(ctx); err != nil {
		t.Fatalf("nil Search must be a successful no-op, got %v", err)
	}
	if _, found := readLanceStats(t, s); found {
		t.Fatal("no-op must not write lance_stats")
	}

	// A plain SearchBackend that does not implement MaintenanceBackend is a no-op.
	s.Search = &governanceFakeBackend{}
	if err := s.RunLanceMaintenance(ctx); err != nil {
		t.Fatalf("backend without MaintenanceBackend must be a successful no-op, got %v", err)
	}
	if _, found := readLanceStats(t, s); found {
		t.Fatal("no-op must not write lance_stats")
	}

	// Nothing was scheduled or written in the store.
	raw, ok, err := st.GetSetting(ctx, lanceStatsSetting)
	if err != nil || ok || raw != "" {
		t.Fatalf("lance_stats setting = %q found=%t err=%v, want absent", raw, ok, err)
	}
}

func TestRunLanceMaintenanceSuccessRecordsStats(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	t.Setenv("SEAN_VECTOR_MAINTENANCE_INTERVAL", "")

	s, _, _ := testService(t)
	s.Cfg.WorkerMode = "external"
	// Persist a 2h retention window and a 5s wait limit.
	ops := DefaultOperationsConfig()
	ops.VectorVersionRetentionHours = 2
	ops.VectorMaintenanceWaitSeconds = 5
	ops.VectorMaintenanceIntervalHours = 3
	rawOps, err := json.Marshal(ops)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.St.SetSetting(ctx, operationsConfigSetting, string(rawOps)); err != nil {
		t.Fatal(err)
	}

	fake := newFakeMaintenanceBackend()
	fake.autoComplete = true
	fake.autoOK = true
	fake.autoAt = "2026-12-31T00:00:00Z"
	s.Search = fake

	if err := s.RunLanceMaintenance(ctx); err != nil {
		t.Fatalf("RunLanceMaintenance: %v", err)
	}
	calls, _, req := fake.snapshot()
	if calls != 1 {
		t.Fatalf("maintain calls = %d, want 1", calls)
	}
	wantReq := backend.MaintenanceRequest{CleanupOlderThanSeconds: 7200, DeleteUnverified: false, Compact: true}
	if req != wantReq {
		t.Fatalf("maintenance request = %+v, want %+v", req, wantReq)
	}

	rec, found := readLanceStats(t, s)
	if !found {
		t.Fatal("lance_stats setting was not written")
	}
	if rec.State != "ok" || !rec.OK || rec.JobID != "mnt-1" {
		t.Fatalf("record = %+v, want state=ok ok=true job=mnt-1", rec)
	}
	if rec.Rows != 10 || rec.Version != 6 || !rec.FTSReady || len(rec.Indices) != 4 {
		t.Fatalf("record stats not preserved: %+v", rec)
	}
	if !rec.LastMaintenance.OK || rec.LastMaintenance.At != "2026-12-31T00:00:00Z" {
		t.Fatalf("last_maintenance = %+v", rec.LastMaintenance)
	}
	if rec.StartedAt == "" || rec.FinishedAt == "" || rec.CheckedAt == "" {
		t.Fatalf("timestamps missing: %+v", rec)
	}
	if rec.Error != "" {
		t.Fatalf("unexpected error: %q", rec.Error)
	}

	// The setting is readable as JSON independently of the helper.
	raw, ok, err := s.St.GetSetting(ctx, lanceStatsSetting)
	if err != nil || !ok {
		t.Fatalf("GetSetting(lance_stats) ok=%t err=%v", ok, err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("lance_stats is not valid JSON: %v", err)
	}
	for _, key := range []string{"version", "rows", "deleted_rows", "fragments", "small_fragments", "total_bytes", "indices", "fts_ready", "last_maintenance", "state", "ok", "checked_at", "job_id"} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("lance_stats JSON missing %q: %s", key, raw)
		}
	}
}

func TestRunLanceMaintenanceDeleteUnverifiedDefaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name       string
		workerMode string
		env        string
		want       bool
	}{
		{name: "embedded default true", workerMode: "embedded", env: "", want: true},
		{name: "external default false", workerMode: "external", env: "", want: false},
		{name: "unset mode default false", workerMode: "", env: "", want: false},
		{name: "external explicit enable", workerMode: "external", env: "true", want: true},
		{name: "embedded explicit disable", workerMode: "embedded", env: "false", want: false},
		{name: "invalid env falls back to default", workerMode: "embedded", env: "maybe", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", tc.env)
			t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
			s, _, _ := testService(t)
			s.Cfg.WorkerMode = tc.workerMode
			fake := newFakeMaintenanceBackend()
			fake.autoComplete = true
			fake.autoOK = true
			s.Search = fake
			if err := s.RunLanceMaintenance(ctx); err != nil {
				t.Fatalf("RunLanceMaintenance: %v", err)
			}
			_, _, req := fake.snapshot()
			if req.DeleteUnverified != tc.want {
				t.Fatalf("delete_unverified = %t, want %t (mode=%q env=%q)", req.DeleteUnverified, tc.want, tc.workerMode, tc.env)
			}
			if req.CleanupOlderThanSeconds != 3600 || !req.Compact {
				t.Fatalf("request defaults = %+v, want cleanup=3600 compact=true", req)
			}
		})
	}
}

func TestVectorCleanupOlderThanEnvOverrides(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_MAINTENANCE_INTERVAL", "")
	s, _, _ := testService(t)

	// Default window from operations config (1h).
	fake := newFakeMaintenanceBackend()
	fake.autoComplete = true
	fake.autoOK = true
	s.Search = fake
	if err := s.RunLanceMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, req := fake.snapshot(); req.CleanupOlderThanSeconds != 3600 {
		t.Fatalf("default cleanup = %d, want 3600", req.CleanupOlderThanSeconds)
	}

	// Hours from operations config.
	ops := DefaultOperationsConfig()
	ops.VectorVersionRetentionHours = 4
	rawOps, _ := json.Marshal(ops)
	if err := s.St.SetSetting(ctx, operationsConfigSetting, string(rawOps)); err != nil {
		t.Fatal(err)
	}
	fake2 := newFakeMaintenanceBackend()
	fake2.autoComplete = true
	fake2.autoOK = true
	s.Search = fake2
	if err := s.RunLanceMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, req := fake2.snapshot(); req.CleanupOlderThanSeconds != 4*3600 {
		t.Fatalf("config cleanup = %d, want %d", req.CleanupOlderThanSeconds, 4*3600)
	}

	// Environment override accepts seconds, Go durations and explicit 0.
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{raw: "600", want: 600},
		{raw: "10m", want: 600},
		{raw: "2h", want: 7200},
		{raw: "0", want: 0},
		{raw: "0s", want: 0},
	} {
		t.Run("env="+tc.raw, func(t *testing.T) {
			t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", tc.raw)
			fake := newFakeMaintenanceBackend()
			fake.autoComplete = true
			fake.autoOK = true
			s.Search = fake
			if err := s.RunLanceMaintenance(ctx); err != nil {
				t.Fatal(err)
			}
			if _, _, req := fake.snapshot(); req.CleanupOlderThanSeconds != tc.want {
				t.Fatalf("cleanup = %d, want %d (env=%q)", req.CleanupOlderThanSeconds, tc.want, tc.raw)
			}
		})
	}

	// Invalid values fall back to config rather than disabling retention.
	for _, raw := range []string{"", "-5", "garbage"} {
		t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", raw)
		if got := s.vectorCleanupOlderThanSeconds(ops); got != 4*3600 {
			t.Fatalf("cleanup(%q) = %d, want %d", raw, got, 4*3600)
		}
	}
}

func TestEffectiveVectorMaintenanceInterval(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_VECTOR_MAINTENANCE_INTERVAL", "")
	s, _, _ := testService(t)

	if got := s.EffectiveVectorMaintenanceInterval(ctx); got != time.Hour {
		t.Fatalf("default interval = %v, want 1h", got)
	}
	ops := DefaultOperationsConfig()
	ops.VectorMaintenanceIntervalHours = 3
	rawOps, _ := json.Marshal(ops)
	if err := s.St.SetSetting(ctx, operationsConfigSetting, string(rawOps)); err != nil {
		t.Fatal(err)
	}
	if got := s.EffectiveVectorMaintenanceInterval(ctx); got != 3*time.Hour {
		t.Fatalf("config interval = %v, want 3h", got)
	}
	t.Setenv("SEAN_VECTOR_MAINTENANCE_INTERVAL", "15m")
	if got := s.EffectiveVectorMaintenanceInterval(ctx); got != 15*time.Minute {
		t.Fatalf("env interval = %v, want 15m", got)
	}
	t.Setenv("SEAN_VECTOR_MAINTENANCE_INTERVAL", "not-a-duration")
	if got := s.EffectiveVectorMaintenanceInterval(ctx); got != 3*time.Hour {
		t.Fatalf("invalid env interval = %v, want config 3h", got)
	}
	if err := s.RescheduleLanceMaintenance(ctx); err != nil {
		t.Fatalf("RescheduleLanceMaintenance with nil Sched: %v", err)
	}
}

func TestRunLanceMaintenanceFailedJobReturnsError(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend()
	fake.autoComplete = true
	fake.autoOK = false
	fake.autoErr = "disk full while compacting"
	s.Search = fake

	err := s.RunLanceMaintenance(ctx)
	if err == nil || !strings.Contains(err.Error(), "disk full while compacting") {
		t.Fatalf("error = %v, want failure containing worker error", err)
	}
	rec, found := readLanceStats(t, s)
	if !found {
		t.Fatal("failed maintenance must still record lance_stats")
	}
	if rec.State != "failed" || rec.OK {
		t.Fatalf("state=%q ok=%t, want failed/false", rec.State, rec.OK)
	}
	if !strings.Contains(rec.Error, "disk full while compacting") || !strings.Contains(rec.LastMaintenance.Error, "disk full while compacting") {
		t.Fatalf("record error = %q last = %+v", rec.Error, rec.LastMaintenance)
	}
	if rec.JobID != "mnt-1" || rec.Rows != 10 {
		t.Fatalf("record = %+v", rec)
	}
}

func TestRunLanceMaintenanceStartFailureReturnsErrorAndRecords(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend()
	fake.failMaintain = errors.New("worker unreachable")
	s.Search = fake

	err := s.RunLanceMaintenance(ctx)
	if err == nil || !strings.Contains(err.Error(), "worker unreachable") {
		t.Fatalf("error = %v, want start failure", err)
	}
	rec, found := readLanceStats(t, s)
	if !found {
		t.Fatal("start failure must record lance_stats")
	}
	if rec.State != "failed" || rec.OK {
		t.Fatalf("state=%q ok=%t", rec.State, rec.OK)
	}
	if !strings.Contains(rec.Error, "worker unreachable") {
		t.Fatalf("record error = %q", rec.Error)
	}
	if rec.Rows != 10 || rec.Version != 5 || !rec.FTSReady {
		t.Fatalf("baseline stats should be preserved: %+v", rec)
	}
}

func TestRunLanceMaintenanceStatsFailureBeforeStart(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend()
	fake.failStats = errors.New("stats endpoint down")
	s.Search = fake

	err := s.RunLanceMaintenance(ctx)
	if err == nil || !strings.Contains(err.Error(), "stats endpoint down") {
		t.Fatalf("error = %v, want stats failure", err)
	}
	calls, _, _ := fake.snapshot()
	if calls != 0 {
		t.Fatalf("maintain calls = %d, want 0 when baseline stats failed", calls)
	}
	rec, found := readLanceStats(t, s)
	if !found || rec.State != "failed" || !strings.Contains(rec.Error, "stats endpoint down") {
		t.Fatalf("record = %+v found=%t", rec, found)
	}
}

func TestRunLanceMaintenanceTimeoutRecordsRunningThenNextCycleCompletes(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend() // does not auto-complete: job stays running
	s.Search = fake
	req := backend.MaintenanceRequest{CleanupOlderThanSeconds: 3600, Compact: true}

	if err := s.runLanceMaintenance(ctx, fake, req, 80*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("timed-out cycle must return nil, got %v", err)
	}
	calls, _, _ := fake.snapshot()
	if calls != 1 {
		t.Fatalf("maintain calls = %d, want 1", calls)
	}
	rec, found := readLanceStats(t, s)
	if !found {
		t.Fatal("timeout must record lance_stats")
	}
	if rec.State != "running" || rec.OK || rec.JobID != "mnt-1" {
		t.Fatalf("timeout record = %+v, want state=running job=mnt-1", rec)
	}
	if rec.StartedAt == "" || rec.CheckedAt == "" {
		t.Fatalf("timeout record timestamps missing: %+v", rec)
	}

	// The job completes after the wait limit; the next cycle observes the
	// existing job instead of starting a second one and records completion.
	fake.complete("2026-12-31T02:00:00Z", true, "")
	if err := s.runLanceMaintenance(ctx, fake, req, 80*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("next cycle after completion: %v", err)
	}
	calls, _, _ = fake.snapshot()
	if calls != 1 {
		t.Fatalf("maintain calls after next cycle = %d, want 1 (must not start a second job)", calls)
	}
	rec, _ = readLanceStats(t, s)
	if rec.State != "ok" || !rec.OK || rec.JobID != "mnt-1" {
		t.Fatalf("completion record = %+v, want state=ok job=mnt-1", rec)
	}
	if !rec.LastMaintenance.OK || rec.LastMaintenance.At != "2026-12-31T02:00:00Z" {
		t.Fatalf("last maintenance = %+v", rec.LastMaintenance)
	}
	if rec.FinishedAt == "" {
		t.Fatalf("finished_at missing: %+v", rec)
	}
	if rec.Rows != 10 || rec.Version != 6 {
		t.Fatalf("completion stats = %+v", rec)
	}
}

func TestRunLanceMaintenanceTimeoutNextCycleFailureReturnsError(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend()
	s.Search = fake
	req := backend.MaintenanceRequest{CleanupOlderThanSeconds: 3600, Compact: true}

	if err := s.runLanceMaintenance(ctx, fake, req, 60*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("timeout cycle: %v", err)
	}
	fake.complete("2026-12-31T02:00:00Z", false, "optimize failed")
	err := s.runLanceMaintenance(ctx, fake, req, 80*time.Millisecond, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "optimize failed") {
		t.Fatalf("error = %v, want job failure from previous cycle", err)
	}
	rec, _ := readLanceStats(t, s)
	if rec.State != "failed" || rec.OK || !strings.Contains(rec.Error, "optimize failed") {
		t.Fatalf("record = %+v", rec)
	}
	calls, _, _ := fake.snapshot()
	if calls != 1 {
		t.Fatalf("maintain calls = %d, want 1", calls)
	}
}

func TestRunLanceMaintenanceTimeoutStillRunningNextCycleStaysRunning(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend()
	s.Search = fake
	req := backend.MaintenanceRequest{CleanupOlderThanSeconds: 3600, Compact: true}

	if err := s.runLanceMaintenance(ctx, fake, req, 50*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("first timeout cycle: %v", err)
	}
	first, _ := readLanceStats(t, s)
	if err := s.runLanceMaintenance(ctx, fake, req, 50*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("second timeout cycle must also return nil, got %v", err)
	}
	second, _ := readLanceStats(t, s)
	calls, _, _ := fake.snapshot()
	if calls != 1 {
		t.Fatalf("maintain calls = %d, want 1 (still observing the first job)", calls)
	}
	if second.State != "running" || second.JobID != "mnt-1" || second.OK {
		t.Fatalf("second record = %+v", second)
	}
	if second.CheckedAt == "" || first.CheckedAt == "" {
		t.Fatalf("checked_at missing: first=%+v second=%+v", first, second)
	}
}

// TestRunLanceMaintenanceStartsFreshJobAfterWorkerRestart guards the stale
// job-id case: the Go side persisted running/job mnt-1, then the worker process
// restarted so its process-local job is gone. The next cycle must start a new
// single-flight job instead of polling the vanished id or reporting failed.
func TestRunLanceMaintenanceStartsFreshJobAfterWorkerRestart(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend()
	s.Search = fake
	req := backend.MaintenanceRequest{CleanupOlderThanSeconds: 3600, Compact: true}

	if err := s.runLanceMaintenance(ctx, fake, req, 60*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("first timeout cycle: %v", err)
	}
	first, found := readLanceStats(t, s)
	if !found || first.State != "running" || first.JobID != "mnt-1" {
		t.Fatalf("first record = %+v found=%t", first, found)
	}

	// Worker restarted: its current job is empty, while last_maintenance keeps
	// the old baseline (so polling alone could not distinguish the restart).
	fake.resetWorkerJob()
	fake.autoComplete = true
	fake.autoOK = true
	fake.autoAt = "2026-12-31T03:00:00Z"

	if err := s.runLanceMaintenance(ctx, fake, req, 200*time.Millisecond, 10*time.Millisecond); err != nil {
		t.Fatalf("cycle after worker restart: %v", err)
	}
	calls, _, _ := fake.snapshot()
	if calls != 2 {
		t.Fatalf("maintain calls = %d, want 2 (fresh job after worker restart)", calls)
	}
	rec, found := readLanceStats(t, s)
	if !found || rec.State != "ok" || !rec.OK || rec.JobID != "mnt-2" {
		t.Fatalf("record after restart = %+v found=%t", rec, found)
	}
	if rec.LastMaintenance.At != "2026-12-31T03:00:00Z" || !rec.LastMaintenance.OK {
		t.Fatalf("last_maintenance after restart = %+v", rec.LastMaintenance)
	}
}

func TestRunLanceMaintenanceCancelledContextRecordsRunning(t *testing.T) {
	t.Setenv("SEAN_LANCE_DELETE_UNVERIFIED", "")
	t.Setenv("SEAN_VECTOR_CLEANUP_OLDER_THAN", "")
	s, _, _ := testService(t)
	fake := newFakeMaintenanceBackend()
	s.Search = fake
	req := backend.MaintenanceRequest{CleanupOlderThanSeconds: 3600, Compact: true}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	err := s.runLanceMaintenance(ctx, fake, req, 2*time.Second, 10*time.Millisecond)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	rec, found, readErr := s.VectorMaintenanceStats(context.Background())
	if readErr != nil || !found {
		t.Fatalf("record found=%t err=%v", found, readErr)
	}
	if rec.State != "running" || rec.JobID != "mnt-1" {
		t.Fatalf("cancelled record = %+v", rec)
	}
}

func TestVectorMaintenanceStatsMissingAndCorrupt(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	if _, found, err := s.VectorMaintenanceStats(ctx); err != nil || found {
		t.Fatalf("missing setting: found=%t err=%v", found, err)
	}
	if err := s.St.SetSetting(ctx, lanceStatsSetting, "{not-json"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.VectorMaintenanceStats(ctx); err == nil {
		t.Fatal("corrupt lance_stats should return an error")
	}
}
