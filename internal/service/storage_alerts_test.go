package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/store"
)

// --- shared test helpers -----------------------------------------------------

func alertTestBackupOK(t *testing.T, s *Service) {
	t.Helper()
	if err := s.St.SetSetting(context.Background(), "backup_last_success_at", domain.Now()); err != nil {
		t.Fatalf("set backup_last_success_at: %v", err)
	}
}

func alertRules(events []AlertEvent) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Rule)
	}
	return out
}

func requireAlert(t *testing.T, events []AlertEvent, rule, severity string, substrs ...string) AlertEvent {
	t.Helper()
	for _, e := range events {
		if e.Rule != rule {
			continue
		}
		if e.Severity != severity {
			t.Fatalf("%s severity = %q, want %q (event: %+v)", rule, e.Severity, severity, e)
		}
		for _, sub := range substrs {
			if !strings.Contains(e.Message, sub) {
				t.Fatalf("%s message %q missing %q", rule, e.Message, sub)
			}
		}
		return e
	}
	t.Fatalf("missing alert %q in %+v", rule, events)
	return AlertEvent{}
}

func requireNoAlert(t *testing.T, events []AlertEvent, rule string) {
	t.Helper()
	for _, e := range events {
		if e.Rule == rule {
			t.Fatalf("unexpected alert %q: %+v", rule, e)
		}
	}
}

func attachTestScheduler(t *testing.T, s *Service) *scheduler.Store {
	t.Helper()
	sched, err := scheduler.NewStore(context.Background(), s.St)
	if err != nil {
		t.Fatalf("new scheduler store: %v", err)
	}
	s.AttachScheduler(sched)
	return sched
}

func enqueueTestPeriodic(t *testing.T, sched *scheduler.Store, jobType string, now time.Time) {
	t.Helper()
	j := &scheduler.Job{
		ID:        scheduler.PeriodicID(jobType),
		Type:      jobType,
		Kind:      scheduler.KindPeriodic,
		Status:    scheduler.StatusPending,
		NextRunAt: now.Add(time.Hour),
	}
	if err := sched.Enqueue(context.Background(), j); err != nil {
		t.Fatalf("enqueue periodic %s: %v", jobType, err)
	}
}

func enqueueTestOneshot(t *testing.T, sched *scheduler.Store, jobType string, now time.Time) string {
	t.Helper()
	j := &scheduler.Job{Type: jobType, Status: scheduler.StatusPending, NextRunAt: now}
	if err := sched.Enqueue(context.Background(), j); err != nil {
		t.Fatalf("enqueue oneshot %s: %v", jobType, err)
	}
	return j.ID
}

func insertRawPeriodicJob(t *testing.T, st *store.Store, id, jobType string, now time.Time) {
	t.Helper()
	q := `INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`
	ts := now.UTC().Format(time.RFC3339Nano)
	if _, err := st.DB.ExecContext(context.Background(), q, id, jobType, "null", "pending", 0, "", ts, ts, ts, "periodic", "", nil); err != nil {
		t.Fatalf("insert raw periodic job %s: %v", id, err)
	}
}

func markTerminalJob(t *testing.T, st *store.Store, id, status string, updatedAt time.Time) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), "UPDATE scheduler_job SET status=?, updated_at=? WHERE id=?",
		status, updatedAt.UTC().Format(time.RFC3339Nano), id); err != nil {
		t.Fatalf("mark job %s terminal: %v", id, err)
	}
}

func saveAlertTestOps(t *testing.T, s *Service, mutate func(*OperationsConfig)) OperationsConfig {
	t.Helper()
	ops := DefaultOperationsConfig()
	if mutate != nil {
		mutate(&ops)
	}
	saved, err := s.SaveOperationsConfig(context.Background(), ops, "test")
	if err != nil {
		t.Fatalf("save operations config: %v", err)
	}
	return saved
}

func writeTestBackupFile(t *testing.T, s *Service, name string, size int64) string {
	t.Helper()
	dir := filepath.Join(s.Cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir backups: %v", err)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create backup placeholder: %v", err)
	}
	if size > 0 {
		if err := f.Truncate(size); err != nil {
			_ = f.Close()
			t.Fatalf("truncate backup placeholder: %v", err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close backup placeholder: %v", err)
	}
	return path
}

func setLanceStatsForTest(t *testing.T, s *Service, rec LanceStats) {
	t.Helper()
	if rec.Indices == nil {
		rec.Indices = []string{}
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.St.SetSetting(context.Background(), lanceStatsSetting, string(b)); err != nil {
		t.Fatalf("set lance_stats: %v", err)
	}
}

func setIndexMetaForTest(t *testing.T, s *Service, model string, dim int) {
	t.Helper()
	meta := IndexMeta{
		EmbeddingModel: model,
		EmbeddingDim:   dim,
		SchemaVersion:  IndexMetaSchemaVersion,
		BuiltAt:        "2026-12-30T00:00:00Z",
		LastRebuildAt:  "2026-12-30T00:00:00Z",
	}
	b, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.St.SetSetting(context.Background(), IndexMetaSettingKey, string(b)); err != nil {
		t.Fatalf("set index_meta: %v", err)
	}
}

func setEmbeddingStateForTest(t *testing.T, s *Service, status string, required bool, lastErr, progressJSON string) {
	t.Helper()
	if status == "" {
		status = EmbeddingStatusOK
	}
	flag := "false"
	if required {
		flag = "true"
	}
	for k, v := range map[string]string{
		EmbeddingStatusSettingKey:           status,
		EmbeddingRebuildRequiredSettingKey:  flag,
		EmbeddingRebuildLastErrorSettingKey: lastErr,
		EmbeddingRebuildProgressSettingKey:  progressJSON,
		EmbeddingStatusUpdatedAtSettingKey:  domain.Now(),
	} {
		if err := s.St.SetSetting(context.Background(), k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
}

func seedStaleIndexStates(t *testing.T, st *store.Store, n int) {
	t.Helper()
	ctx := context.Background()
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	now := domain.Now()
	for i := 0; i < n; i++ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO knowledge_index_state(knowledge_id,dirty,revision,indexed_fingerprint,embedding_model,embedding_dim,indexed_at,last_error,attempts,next_retry_at,updated_at)
VALUES(?,0,1,?,'probe-model',32,?,'',0,NULL,?)`,
			fmt.Sprintf("kn_missing_%d", i), "fingerprint", now, now); err != nil {
			t.Fatalf("insert stale state %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// --- baseline / legacy behavior ---------------------------------------------

func TestStorageAlertsBaselineAndLegacyBehavior(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	// Fresh testService (embedded search, no scheduler rows, fresh DB) must not
	// produce any of the new storage alerts.
	events, err := s.EvaluateAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Rule != "backup_stale" || events[0].Severity != "P1" {
		t.Fatalf("fresh testService events = %+v, want only backup_stale/P1", events)
	}
	if _, err := s.RunScheduledBackup(ctx); err != nil {
		t.Fatal(err)
	}
	events, err = s.EvaluateAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("after backup events = %+v, want none", events)
	}

	// Existing backup_stale boundary is unchanged: 25h is fine, 27h is stale.
	for _, tc := range []struct {
		age  time.Duration
		want bool
	}{
		{25 * time.Hour, false},
		{27 * time.Hour, true},
	} {
		if err := st.SetSetting(ctx, "backup_last_success_at", time.Now().UTC().Add(-tc.age).Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
		events, _ = s.EvaluateAlerts(ctx)
		if tc.want {
			requireAlert(t, events, "backup_stale", "P1", "26 hours")
		} else {
			requireNoAlert(t, events, "backup_stale")
		}
	}
}

// --- scheduler rules ---------------------------------------------------------

func TestAlertSchedulerPeriodicFailed(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	alertTestBackupOK(t, s)
	sched := attachTestScheduler(t, s)
	now := time.Now().UTC()
	enqueueTestPeriodic(t, sched, "backup", now)
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET last_error=?, attempt=? WHERE id=?",
		"disk full while writing backup", 3, scheduler.PeriodicID("backup")); err != nil {
		t.Fatal(err)
	}

	events, err := s.EvaluateAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	requireAlert(t, events, "scheduler_periodic_failed", "P1", "backup", "disk full while writing backup")

	// Long errors are truncated in the alert message.
	longErr := strings.Repeat("x", 800)
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET last_error=? WHERE id=?", longErr, scheduler.PeriodicID("backup")); err != nil {
		t.Fatal(err)
	}
	events, _ = s.EvaluateAlerts(ctx)
	ev := requireAlert(t, events, "scheduler_periodic_failed", "P1", "backup")
	if strings.Contains(ev.Message, longErr) {
		t.Fatalf("long periodic error was not truncated: %s", ev.Message)
	}
	if !strings.Contains(ev.Message, "…") {
		t.Fatalf("truncated periodic error missing ellipsis: %s", ev.Message)
	}

	// Clearing last_error clears the alert.
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET last_error='' WHERE id=?", scheduler.PeriodicID("backup")); err != nil {
		t.Fatal(err)
	}
	events, _ = s.EvaluateAlerts(ctx)
	requireNoAlert(t, events, "scheduler_periodic_failed")
	for _, rule := range []string{"scheduler_duplicate_chains", "scheduler_job_history", "index_reconcile_backlog", "backup_total_exceeded", "embedding_rebuild_required", "embedding_rebuild_failed"} {
		requireNoAlert(t, events, rule)
	}
}

func TestAlertSchedulerDuplicateChains(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	alertTestBackupOK(t, s)
	sched := attachTestScheduler(t, s)
	now := time.Now().UTC()
	enqueueTestPeriodic(t, sched, "backup", now)
	enqueueTestPeriodic(t, sched, "alert_eval", now)
	insertRawPeriodicJob(t, st, "periodic:backup:legacy", "backup", now)

	events, err := s.EvaluateAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ev := requireAlert(t, events, "scheduler_duplicate_chains", "P1", "backup=2")
	if strings.Contains(ev.Message, "alert_eval") {
		t.Fatalf("non-duplicated type included in message: %s", ev.Message)
	}

	// Removing the duplicate chain clears the alert.
	if _, err := st.DB.ExecContext(ctx, "DELETE FROM scheduler_job WHERE id=?", "periodic:backup:legacy"); err != nil {
		t.Fatal(err)
	}
	events, _ = s.EvaluateAlerts(ctx)
	requireNoAlert(t, events, "scheduler_duplicate_chains")
}

func TestAlertSchedulerJobHistory(t *testing.T) {
	ctx := context.Background()

	t.Run("terminal row older than retention", func(t *testing.T) {
		s, st, _ := testService(t)
		alertTestBackupOK(t, s)
		saveAlertTestOps(t, s, func(o *OperationsConfig) { o.SchedulerRetentionDays = 1 })
		sched := attachTestScheduler(t, s)
		now := time.Now().UTC()
		id := enqueueTestOneshot(t, sched, "distill", now)
		markTerminalJob(t, st, id, "done", now.Add(-48*time.Hour))

		events, _ := s.EvaluateAlerts(ctx)
		requireAlert(t, events, "scheduler_job_history", "P2", "1", "50000", "scheduler_retention_days=1")

		markTerminalJob(t, st, id, "done", now)
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "scheduler_job_history")
	})

	t.Run("terminal row count above threshold", func(t *testing.T) {
		s, st, _ := testService(t)
		alertTestBackupOK(t, s)
		attachTestScheduler(t, s)
		now := time.Now().UTC()
		ts := now.Format(time.RFC3339Nano)
		tx, err := st.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		for i := 0; i < schedulerJobHistoryThreshold+1; i++ {
			if _, err := stmt.ExecContext(ctx, fmt.Sprintf("job_bulk_%d", i), "distill", "null", "done", 0, "", ts, ts, ts, "oneshot", "", nil); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				t.Fatalf("insert bulk terminal job %d: %v", i, err)
			}
		}
		_ = stmt.Close()
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		events, _ := s.EvaluateAlerts(ctx)
		requireAlert(t, events, "scheduler_job_history", "P2", fmt.Sprintf("%d", schedulerJobHistoryThreshold+1), fmt.Sprintf("threshold %d", schedulerJobHistoryThreshold))

		if _, err := st.DB.ExecContext(ctx, "DELETE FROM scheduler_job"); err != nil {
			t.Fatal(err)
		}
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "scheduler_job_history")
	})
}

// --- index reconcile / vector maintenance -----------------------------------

func TestAlertIndexReconcileBacklog(t *testing.T) {
	ctx := context.Background()

	t.Run("stale last reconcile run", func(t *testing.T) {
		s, st, _ := testService(t)
		alertTestBackupOK(t, s)
		old := time.Now().UTC().Add(-3 * s.EffectiveReconcileInterval(ctx))
		oldStr := old.Format(time.RFC3339Nano)
		if err := st.SetSetting(ctx, IndexReconcileLastRunSettingKey, oldStr); err != nil {
			t.Fatal(err)
		}
		events, _ := s.EvaluateAlerts(ctx)
		requireAlert(t, events, "index_reconcile_backlog", "P2", oldStr, "dirty=0", "stale=0")

		if err := st.SetSetting(ctx, IndexReconcileLastRunSettingKey, domain.Now()); err != nil {
			t.Fatal(err)
		}
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "index_reconcile_backlog")
	})

	t.Run("dirty and stale backlog", func(t *testing.T) {
		s, st, _ := testService(t)
		alertTestBackupOK(t, s)
		if err := st.SetSetting(ctx, IndexReconcileLastRunSettingKey, domain.Now()); err != nil {
			t.Fatal(err)
		}
		seedStaleIndexStates(t, st, indexReconcileBacklogThreshold+1)

		events, _ := s.EvaluateAlerts(ctx)
		requireAlert(t, events, "index_reconcile_backlog", "P2", fmt.Sprintf("total=%d", indexReconcileBacklogThreshold+1), fmt.Sprintf("threshold %d", indexReconcileBacklogThreshold))

		if _, err := st.DB.ExecContext(ctx, "DELETE FROM knowledge_index_state"); err != nil {
			t.Fatal(err)
		}
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "index_reconcile_backlog")
	})
}

func TestAlertVectorMaintenanceStale(t *testing.T) {
	ctx := context.Background()

	t.Run("embedded backend never alerts", func(t *testing.T) {
		s, _, _ := testService(t)
		alertTestBackupOK(t, s)
		setLanceStatsForTest(t, s, LanceStats{
			State: "failed", Error: "worker unavailable", Indices: []string{},
			LastMaintenance: backend.MaintenanceStatus{At: time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339Nano), OK: false, Error: "boom"},
		})
		events, _ := s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "vector_maintenance_stale")
	})

	t.Run("lancedb maintenance signals", func(t *testing.T) {
		s, _, _ := testService(t)
		alertTestBackupOK(t, s)
		s.Cfg.SearchBackend = "lancedb"
		s.Search = backend.NewBridgeSearch("http://127.0.0.1:1")
		now := time.Now().UTC()
		freshAt := now.Format(time.RFC3339Nano)

		// No snapshot recorded yet: skip instead of alerting every evaluation.
		events, _ := s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "vector_maintenance_stale")

		// Fresh successful maintenance: no alert.
		setLanceStatsForTest(t, s, LanceStats{
			Indices: []string{"fts"}, State: "ok", OK: true,
			LastMaintenance: backend.MaintenanceStatus{At: freshAt, OK: true},
		})
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "vector_maintenance_stale")

		// Last success older than 2x the effective maintenance interval.
		oldAt := now.Add(-3 * s.EffectiveVectorMaintenanceInterval(ctx)).Format(time.RFC3339Nano)
		setLanceStatsForTest(t, s, LanceStats{
			Indices: []string{"fts"}, State: "ok", OK: true,
			LastMaintenance: backend.MaintenanceStatus{At: oldAt, OK: true},
		})
		events, _ = s.EvaluateAlerts(ctx)
		requireAlert(t, events, "vector_maintenance_stale", "P2", oldAt, "older than 2x interval")

		// Clearing staleness clears the alert.
		setLanceStatsForTest(t, s, LanceStats{
			Indices: []string{"fts"}, State: "ok", OK: true,
			LastMaintenance: backend.MaintenanceStatus{At: freshAt, OK: true},
		})
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "vector_maintenance_stale")

		// Failed job state with a fresh last-success time still alerts.
		setLanceStatsForTest(t, s, LanceStats{
			Indices: []string{}, State: "failed",
			LastMaintenance: backend.MaintenanceStatus{At: freshAt, OK: true},
		})
		events, _ = s.EvaluateAlerts(ctx)
		requireAlert(t, events, "vector_maintenance_stale", "P2", "state=failed")

		// Top-level snapshot error.
		setLanceStatsForTest(t, s, LanceStats{
			Indices: []string{}, State: "ok", Error: "stats rpc down",
			LastMaintenance: backend.MaintenanceStatus{At: freshAt, OK: true},
		})
		events, _ = s.EvaluateAlerts(ctx)
		requireAlert(t, events, "vector_maintenance_stale", "P2", "stats rpc down")

		// last_maintenance.error.
		setLanceStatsForTest(t, s, LanceStats{
			Indices: []string{}, State: "ok",
			LastMaintenance: backend.MaintenanceStatus{At: freshAt, OK: false, Error: "compact failed"},
		})
		events, _ = s.EvaluateAlerts(ctx)
		requireAlert(t, events, "vector_maintenance_stale", "P2", "compact failed")

		// Clear everything.
		setLanceStatsForTest(t, s, LanceStats{
			Indices: []string{"fts"}, State: "ok", OK: true,
			LastMaintenance: backend.MaintenanceStatus{At: freshAt, OK: true},
		})
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "vector_maintenance_stale")
	})
}

// --- backup rules ------------------------------------------------------------

func TestAlertBackupTotalExceeded(t *testing.T) {
	ctx := context.Background()

	t.Run("count above keep", func(t *testing.T) {
		s, _, _ := testService(t)
		alertTestBackupOK(t, s)
		saveAlertTestOps(t, s, func(o *OperationsConfig) {
			o.BackupKeep = 2
			o.BackupMaxTotalMB = 0
		})
		writeTestBackupFile(t, s, "sean-20261231T000001Z.db.gz", 100)
		writeTestBackupFile(t, s, "sean-20261231T000002Z.db.gz", 200)
		writeTestBackupFile(t, s, "sean-20261231T000003Z.db.gz", 300)
		// Unmanaged files are never counted.
		writeTestBackupFile(t, s, "notes.db", 999)
		writeTestBackupFile(t, s, "pre-v3.db", 999)

		events, _ := s.EvaluateAlerts(ctx)
		requireAlert(t, events, "backup_total_exceeded", "P2", "count=3", "keep=2", "total_bytes=600", "max_total_mb=0")

		if err := os.Remove(filepath.Join(s.Cfg.DataDir, "backups", "sean-20261231T000001Z.db.gz")); err != nil {
			t.Fatal(err)
		}
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "backup_total_exceeded")
	})

	t.Run("total size above cap", func(t *testing.T) {
		s, _, _ := testService(t)
		alertTestBackupOK(t, s)
		saveAlertTestOps(t, s, func(o *OperationsConfig) {
			o.BackupKeep = 7
			o.BackupMaxTotalMB = 64
		})
		size := int64(65 * 1024 * 1024)
		writeTestBackupFile(t, s, "sean-20261231T000001Z.db", size)

		events, _ := s.EvaluateAlerts(ctx)
		requireAlert(t, events, "backup_total_exceeded", "P2", "count=1", "keep=7", fmt.Sprintf("total_bytes=%d", size), "max_total_mb=64", "cap_bytes=67108864")

		if err := os.Remove(filepath.Join(s.Cfg.DataDir, "backups", "sean-20261231T000001Z.db")); err != nil {
			t.Fatal(err)
		}
		events, _ = s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "backup_total_exceeded")
	})

	t.Run("unlimited cap", func(t *testing.T) {
		s, _, _ := testService(t)
		alertTestBackupOK(t, s)
		saveAlertTestOps(t, s, func(o *OperationsConfig) {
			o.BackupKeep = 7
			o.BackupMaxTotalMB = 0
		})
		writeTestBackupFile(t, s, "sean-20261231T000001Z.db.gz", 70*1024*1024)
		events, _ := s.EvaluateAlerts(ctx)
		requireNoAlert(t, events, "backup_total_exceeded")
	})
}

func TestSQLiteFreelistHighThreshold(t *testing.T) {
	cases := []struct {
		name      string
		freelist  int64
		dbBytes   int64
		wantAlert bool
	}{
		{"zero freelist", 0, 200 << 20, false},
		{"exactly 64MB", 64 << 20, 100 << 20, false},
		{"over 64MB but under 25 percent", 70 << 20, 400 << 20, false},
		{"over 64MB and over 25 percent", 80 << 20, 200 << 20, true},
		{"small db with large freelist", 66 << 20, 100 << 20, true},
	}
	for _, tc := range cases {
		if got := sqliteFreelistHigh(tc.freelist, tc.dbBytes); got != tc.wantAlert {
			t.Errorf("%s: sqliteFreelistHigh(%d, %d) = %v, want %v", tc.name, tc.freelist, tc.dbBytes, got, tc.wantAlert)
		}
	}
}

// --- embedding rules ---------------------------------------------------------

func TestAlertEmbeddingRules(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	alertTestBackupOK(t, s)
	s.Cfg.EmbeddingModel = "current-model"
	setIndexMetaForTest(t, s, "indexed-model", 16)

	events, _ := s.EvaluateAlerts(ctx)
	requireNoAlert(t, events, "embedding_rebuild_required")
	requireNoAlert(t, events, "embedding_rebuild_failed")

	setEmbeddingStateForTest(t, s, EmbeddingStatusRebuildRequired, true, "", "")
	events, _ = s.EvaluateAlerts(ctx)
	requireAlert(t, events, "embedding_rebuild_required", "P1",
		"status=rebuild_required", "current_model=current-model", "current_dim=32",
		"index_model=indexed-model", "index_dim=16", "sean maintenance index rebuild --reembed")
	requireNoAlert(t, events, "embedding_rebuild_failed")

	setEmbeddingStateForTest(t, s, EmbeddingStatusRebuilding, true, "", `{"phase":"baseline_running","done":3,"total":10}`)
	events, _ = s.EvaluateAlerts(ctx)
	requireAlert(t, events, "embedding_rebuild_required", "P1", "status=rebuilding", "index_model=indexed-model")
	requireNoAlert(t, events, "embedding_rebuild_failed")

	setEmbeddingStateForTest(t, s, EmbeddingStatusOK, false, "", "")
	events, _ = s.EvaluateAlerts(ctx)
	requireNoAlert(t, events, "embedding_rebuild_required")
	requireNoAlert(t, events, "embedding_rebuild_failed")

	setEmbeddingStateForTest(t, s, EmbeddingStatusFailed, true, "provider exploded: 500", `{"phase":"db","done":7,"total":20,"error":"provider exploded: 500"}`)
	events, _ = s.EvaluateAlerts(ctx)
	requireAlert(t, events, "embedding_rebuild_required", "P1", "status=failed", "sean maintenance index rebuild --reembed")
	failed := requireAlert(t, events, "embedding_rebuild_failed", "P1", "provider exploded: 500", "index_model=indexed-model", "index_dim=16")

	// Clearing the failed state clears both embedding alerts.
	setEmbeddingStateForTest(t, s, EmbeddingStatusOK, false, "", "")
	events, _ = s.EvaluateAlerts(ctx)
	requireNoAlert(t, events, "embedding_rebuild_required")
	requireNoAlert(t, events, "embedding_rebuild_failed")
	_ = failed
}

// --- ordering, audit and webhook behavior -----------------------------------

func TestAlertEvaluationOrderAuditAndWebhook(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	alertTestBackupOK(t, s)

	// Webhook receiver: captures the posted event list.
	var postedBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		postedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	// Configure retention/cap/webhook before creating the oversized backup, so
	// the save-time prune cannot remove the alert condition.
	saveAlertTestOps(t, s, func(o *OperationsConfig) {
		o.SchedulerRetentionDays = 1
		o.BackupKeep = 7
		o.BackupMaxTotalMB = 64
		o.AlertWebhookURL = ts.URL
	})
	now := time.Now().UTC()
	writeTestBackupFile(t, s, "sean-20261231T000001Z.db.gz", 65*1024*1024)

	sched := attachTestScheduler(t, s)
	enqueueTestPeriodic(t, sched, "backup", now)
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET last_error=? WHERE id=?", "periodic boom", scheduler.PeriodicID("backup")); err != nil {
		t.Fatal(err)
	}
	insertRawPeriodicJob(t, st, "periodic:backup:legacy", "backup", now)
	oldID := enqueueTestOneshot(t, sched, "distill", now)
	markTerminalJob(t, st, oldID, "done", now.Add(-48*time.Hour))

	if err := st.SetSetting(ctx, IndexReconcileLastRunSettingKey, now.Add(-3*s.EffectiveReconcileInterval(ctx)).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	s.Cfg.EmbeddingModel = "current-model"
	setIndexMetaForTest(t, s, "indexed-model", 16)
	setEmbeddingStateForTest(t, s, EmbeddingStatusFailed, true, "provider exploded", "")

	events, err := s.EvaluateAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantRules := []string{
		"scheduler_periodic_failed",
		"scheduler_duplicate_chains",
		"scheduler_job_history",
		"index_reconcile_backlog",
		"backup_total_exceeded",
		"embedding_rebuild_required",
		"embedding_rebuild_failed",
	}
	if got := alertRules(events); !reflect.DeepEqual(got, wantRules) {
		t.Fatalf("alert rule order = %v, want %v (events: %+v)", got, wantRules, events)
	}

	// RunAlertEvaluation keeps the existing behavior: one audit event per
	// alert and the same ordered list posted to the webhook.
	if err := s.RunAlertEvaluation(ctx, "system"); err != nil {
		t.Fatalf("RunAlertEvaluation: %v", err)
	}
	if len(postedBody) == 0 {
		t.Fatal("alert webhook was not called")
	}
	var posted []AlertEvent
	if err := json.Unmarshal(postedBody, &posted); err != nil {
		t.Fatalf("decode webhook payload: %v", err)
	}
	if got := alertRules(posted); !reflect.DeepEqual(got, wantRules) {
		t.Fatalf("webhook rule order = %v, want %v", got, wantRules)
	}
	for _, e := range posted {
		if e.Severity == "" || e.Message == "" {
			t.Fatalf("webhook event missing severity/message: %+v", e)
		}
	}

	audits, err := st.ListAudit(ctx, 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	alertAuditCount := 0
	for _, a := range audits {
		if a.Action != "alert" {
			continue
		}
		alertAuditCount++
		seen[a.ResourceID]++
	}
	if alertAuditCount != len(wantRules) {
		t.Fatalf("alert audit rows = %d, want %d (rules=%v)", alertAuditCount, len(wantRules), wantRules)
	}
	for _, rule := range wantRules {
		if seen[rule] != 1 {
			t.Fatalf("alert audit for %q = %d, want 1 (seen=%v)", rule, seen[rule], seen)
		}
	}
}
