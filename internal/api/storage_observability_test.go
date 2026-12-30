package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

// --- helpers -----------------------------------------------------------------

func storageGet(t *testing.T, client *http.Client, url, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func decodeJSONBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode JSON body: %v (%s)", err, body)
	}
	return out
}

func createStorageTestKey(t *testing.T, ts *httptest.Server, adminKey, name, role, aclID string, scopes []string) string {
	t.Helper()
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/admin/api-keys", adminKey, map[string]any{
		"name": name, "role": role, "acl_policy_id": aclID, "scopes": scopes,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create key %s = %d: %s", name, resp.StatusCode, body)
	}
	var out struct {
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode created key: %v", err)
	}
	if out.APIKey == "" {
		t.Fatalf("created key %s has no api_key: %s", name, body)
	}
	return out.APIKey
}

// --- /api/admin/system-status ------------------------------------------------

func TestSystemStatusEndpointAndAuth(t *testing.T) {
	srv, st, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()

	// Make the state non-trivial so the response proves it is not a stub.
	srv.Svc.Cfg.EmbeddingModel = "current-model"
	metaJSON := `{"embedding_model":"indexed-model","embedding_dim":16,"schema_version":5,"built_at":"2026-12-30T01:00:00Z","last_rebuild_at":"2026-12-30T02:00:00Z"}`
	for k, v := range map[string]string{
		service.IndexMetaSettingKey:                 metaJSON,
		service.EmbeddingStatusSettingKey:           service.EmbeddingStatusFailed,
		service.EmbeddingRebuildRequiredSettingKey:  "true",
		service.EmbeddingRebuildLastErrorSettingKey: "provider exploded",
		service.EmbeddingRebuildProgressSettingKey:  `{"phase":"db","done":7,"total":20,"started_at":"2026-12-30T00:00:00Z","error":"provider exploded"}`,
		service.EmbeddingStatusUpdatedAtSettingKey:  "2026-12-30T03:00:00Z",
		"some_unrelated_secret_setting":             "super-secret-value",
	} {
		if err := st.SetSetting(ctx, k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}

	// 1. Admin API key can read it.
	resp, body := storageGet(t, http.DefaultClient, ts.URL+"/api/admin/system-status", adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET system-status = %d: %s", resp.StatusCode, body)
	}
	top := decodeJSONBody(t, body)
	if len(top) != 1 {
		t.Fatalf("system-status top-level keys = %v, want only index", top)
	}
	index, ok := top["index"].(map[string]any)
	if !ok {
		t.Fatalf("system-status missing index object: %s", body)
	}
	if strings.Contains(string(body), "super-secret-value") {
		t.Fatalf("system-status leaked unrelated setting: %s", body)
	}
	allowedKeys := map[string]bool{
		"embedding_status": true, "rebuild_required": true, "current_model": true, "current_dim": true,
		"index_model": true, "index_dim": true, "schema_version": true, "built_at": true,
		"last_rebuild_at": true, "last_error": true, "progress": true, "action": true, "updated_at": true,
	}
	for k := range index {
		if !allowedKeys[k] {
			t.Fatalf("system-status returned unexpected field %q: %s", k, body)
		}
	}
	if index["embedding_status"] != service.EmbeddingStatusFailed {
		t.Fatalf("embedding_status = %v, want failed", index["embedding_status"])
	}
	if index["rebuild_required"] != true {
		t.Fatalf("rebuild_required = %v, want true", index["rebuild_required"])
	}
	if index["current_model"] != "current-model" {
		t.Fatalf("current_model = %v, want current-model", index["current_model"])
	}
	if index["current_dim"] != float64(32) {
		t.Fatalf("current_dim = %v, want 32", index["current_dim"])
	}
	if index["index_model"] != "indexed-model" || index["index_dim"] != float64(16) {
		t.Fatalf("index model/dim = %v/%v, want indexed-model/16", index["index_model"], index["index_dim"])
	}
	if index["schema_version"] != float64(5) || index["built_at"] != "2026-12-30T01:00:00Z" || index["last_rebuild_at"] != "2026-12-30T02:00:00Z" {
		t.Fatalf("index meta fields = %v", index)
	}
	if index["last_error"] != "provider exploded" {
		t.Fatalf("last_error = %v, want provider exploded", index["last_error"])
	}
	if index["updated_at"] != "2026-12-30T03:00:00Z" {
		t.Fatalf("updated_at = %v", index["updated_at"])
	}
	action, _ := index["action"].(string)
	if !strings.Contains(action, "sean maintenance index rebuild --reembed") {
		t.Fatalf("action = %q, want rebuild instruction", action)
	}
	progress, ok := index["progress"].(map[string]any)
	if !ok || progress["phase"] != "db" || progress["done"] != float64(7) || progress["total"] != float64(20) {
		t.Fatalf("progress = %v", index["progress"])
	}

	// 2. monitor.system.index matches exactly (same EmbeddingState payload).
	resp, monBody := storageGet(t, http.DefaultClient, ts.URL+"/api/admin/monitor", adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET monitor = %d: %s", resp.StatusCode, monBody)
	}
	mon := decodeJSONBody(t, monBody)
	sys, ok := mon["system"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing system block: %s", monBody)
	}
	if !reflect.DeepEqual(index, sys["index"]) {
		t.Fatalf("monitor.system.index != system-status index\nsystem-status: %v\nmonitor: %v", index, sys["index"])
	}

	// 3. No credentials -> 401.
	resp, body = storageGet(t, http.DefaultClient, ts.URL+"/api/admin/system-status", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("system-status without credentials = %d: %s, want 401", resp.StatusCode, body)
	}

	// 4. Authenticated non-admin -> 403.
	agentKey := createStorageTestKey(t, ts, adminKey, "agent-non-admin", auth.RoleRDAgent, aclID, []string{"*"})
	resp, body = storageGet(t, http.DefaultClient, ts.URL+"/api/admin/system-status", agentKey)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("system-status as non-admin = %d: %s, want 403", resp.StatusCode, body)
	}

	// 5. Narrow-scope admins still pass the identity-only route.
	for _, tc := range []struct {
		name   string
		scopes []string
	}{
		{"only search_knowledge", []string{"search_knowledge"}},
		{"only knowledge:read", []string{"knowledge:read"}},
		{"only manage", []string{"manage"}},
	} {
		key := createStorageTestKey(t, ts, adminKey, "admin-"+strings.ReplaceAll(tc.name, " ", "-"), auth.RoleAdmin, aclID, tc.scopes)
		resp, body = storageGet(t, http.DefaultClient, ts.URL+"/api/admin/system-status", key)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("system-status as narrow admin (%s) = %d: %s, want 200", tc.name, resp.StatusCode, body)
		}
		got := decodeJSONBody(t, body)
		if _, ok := got["index"].(map[string]any); !ok {
			t.Fatalf("narrow admin (%s) response missing index: %s", tc.name, body)
		}
	}

	// 6. Empty/nil-scope admin row is unrestricted (existing admin scope semantics).
	raw, err := auth.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashAPIKey(raw.Raw)
	if err != nil {
		t.Fatal(err)
	}
	emptyScopesKey := domain.APIKey{
		ID: domain.NewID("key"), KeyHash: hash, Name: "admin-empty-scopes",
		Owner: "system", Role: auth.RoleAdmin, ACLPolicyID: aclID,
		Status: "active", Scopes: nil, CreatedAt: domain.Now(),
	}
	if err := st.InsertAPIKey(ctx, emptyScopesKey); err != nil {
		t.Fatalf("insert empty-scope admin key: %v", err)
	}
	resp, body = storageGet(t, http.DefaultClient, ts.URL+"/api/admin/system-status", raw.Raw)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("system-status as empty-scope admin = %d: %s, want 200", resp.StatusCode, body)
	}

	// 7. Admin session cookie works without a bearer token.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	cookieClient := &http.Client{Jar: jar}
	loginResp, loginBody := postJSON(t, cookieClient, ts.URL+"/api/admin/session", "", map[string]any{"api_key": adminKey})
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("admin login = %d: %s", loginResp.StatusCode, loginBody)
	}
	resp, body = storageGet(t, cookieClient, ts.URL+"/api/admin/system-status", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("system-status with session cookie = %d: %s, want 200", resp.StatusCode, body)
	}
}

// --- monitor storage fixture -------------------------------------------------

// seedMonitorStorageFixture seeds one representative instance of every storage
// surface: backups, scheduler rows/runs, index backlog and LanceDB stats.
func seedMonitorStorageFixture(t *testing.T, srv *Server, st *store.Store, aclID string) time.Time {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	ops := service.DefaultOperationsConfig()
	ops.BackupKeep = 3
	ops.BackupMaxTotalMB = 64
	if _, err := srv.Svc.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatalf("save operations config: %v", err)
	}
	dir := filepath.Join(srv.Svc.Cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir backups: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sean-20261231T000000Z.db.gz"), bytes.Repeat([]byte("x"), 1234), 0o644); err != nil {
		t.Fatalf("write backup placeholder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignore-me.db"), []byte("ignored"), 0o644); err != nil {
		t.Fatalf("write unmanaged file: %v", err)
	}
	if err := st.SetSetting(ctx, "backup_last_success_at", "2026-12-31T00:00:00Z"); err != nil {
		t.Fatalf("set backup_last_success_at: %v", err)
	}
	if err := st.SetSetting(ctx, "retention_deleted_totals", `{"audit_log":12,"search_feedback":3}`); err != nil {
		t.Fatalf("set retention_deleted_totals: %v", err)
	}

	// Scheduler: two periodic rows (one failed with a lease), one pending
	// oneshot, one done and one failed oneshot, plus two run history rows.
	sched, err := scheduler.NewStore(ctx, st)
	if err != nil {
		t.Fatalf("new scheduler store: %v", err)
	}
	srv.Svc.AttachScheduler(sched)
	for _, jobType := range []string{"backup", "reconcile"} {
		j := &scheduler.Job{
			ID: scheduler.PeriodicID(jobType), Type: jobType, Kind: scheduler.KindPeriodic,
			Status: scheduler.StatusPending, NextRunAt: now.Add(time.Hour),
		}
		if err := sched.Enqueue(ctx, j); err != nil {
			t.Fatalf("enqueue periodic %s: %v", jobType, err)
		}
	}
	importJob := &scheduler.Job{Type: "import", Status: scheduler.StatusPending, NextRunAt: now}
	if err := sched.Enqueue(ctx, importJob); err != nil {
		t.Fatalf("enqueue import job: %v", err)
	}
	doneJob := &scheduler.Job{Type: "distill", Status: scheduler.StatusPending, NextRunAt: now}
	if err := sched.Enqueue(ctx, doneJob); err != nil {
		t.Fatalf("enqueue done job: %v", err)
	}
	failedJob := &scheduler.Job{Type: "distill", Status: scheduler.StatusPending, NextRunAt: now}
	if err := sched.Enqueue(ctx, failedJob); err != nil {
		t.Fatalf("enqueue failed job: %v", err)
	}
	lease := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET last_error=?, attempt=?, lease_until=? WHERE id=?",
		"periodic backup failed", 2, lease, scheduler.PeriodicID("backup")); err != nil {
		t.Fatalf("mark periodic failure: %v", err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET status='done' WHERE id=?", doneJob.ID); err != nil {
		t.Fatalf("mark done job: %v", err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE scheduler_job SET status='failed', last_error='distill failed' WHERE id=?", failedJob.ID); err != nil {
		t.Fatalf("mark failed job: %v", err)
	}

	runOlder := now.Add(-2 * time.Minute)
	runNewer := now.Add(-1 * time.Minute)
	runInsert := `INSERT INTO scheduler_run(id,job_type,kind,started_at,finished_at,status,attempt,error,duration_ms) VALUES(?,?,?,?,?,?,?,?,?)`
	if _, err := st.DB.ExecContext(ctx, runInsert,
		"run_monitor_1", "distill", "oneshot", runOlder.Format(time.RFC3339Nano), runOlder.Add(40*time.Millisecond).Format(time.RFC3339Nano),
		"done", 1, "", 40); err != nil {
		t.Fatalf("insert run 1: %v", err)
	}
	if _, err := st.DB.ExecContext(ctx, runInsert,
		"run_monitor_2", "backup", "periodic", runNewer.Format(time.RFC3339Nano), runNewer.Add(120*time.Millisecond).Format(time.RFC3339Nano),
		"failed", 2, "run boom", 120); err != nil {
		t.Fatalf("insert run 2: %v", err)
	}

	// Index: one dirty state (knowledge exists) and one stale state (orphan).
	nowStr := now.Format(time.RFC3339Nano)
	if _, err := st.DB.ExecContext(ctx,
		`INSERT INTO knowledge(id,node_id,title,acl_policy_id,status,confidence,source_type,version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		"kn_monitor_dirty", "node_monitor_dirty", "Monitor dirty knowledge", aclID, "provisional", 0.5, "manual", 1, nowStr, nowStr); err != nil {
		t.Fatalf("insert dirty knowledge: %v", err)
	}
	if err := st.InvalidateKnowledgeIndex(ctx, "kn_monitor_dirty"); err != nil {
		t.Fatalf("invalidate dirty knowledge: %v", err)
	}
	if _, err := st.MarkKnowledgeIndexed(ctx, "kn_monitor_stale", 1, "fp", "model", 32); err != nil {
		t.Fatalf("mark stale state: %v", err)
	}
	if err := st.SetSetting(ctx, service.IndexReconcileLastRunSettingKey, "2026-12-31T01:02:03Z"); err != nil {
		t.Fatalf("set index_reconcile_last_run_at: %v", err)
	}

	// LanceDB snapshot persisted by the maintenance job.
	lanceJSON := `{"version":12,"rows":34,"deleted_rows":5,"fragments":6,"small_fragments":2,"total_bytes":7890,"indices":["fts"],"fts_ready":true,"last_maintenance":{"at":"2026-12-31T01:00:00Z","ok":true,"error":""},"state":"ok","checked_at":"2026-12-31T01:00:05Z","error":"","ok":true}`
	if err := st.SetSetting(ctx, "lance_stats", lanceJSON); err != nil {
		t.Fatalf("set lance_stats: %v", err)
	}
	return now
}

func TestMonitorStorageAndSchedulerSections(t *testing.T) {
	srv, st, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	now := seedMonitorStorageFixture(t, srv, st, aclID)
	_ = now

	resp, body := storageGet(t, http.DefaultClient, ts.URL+"/api/admin/monitor", adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET monitor = %d: %s", resp.StatusCode, body)
	}
	out := decodeJSONBody(t, body)

	// Top-level scheduler block keeps legacy fields and adds the new ones.
	sched, ok := out["scheduler"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing scheduler block: %s", body)
	}
	if sched["available"] != true {
		t.Fatalf("scheduler.available = %v, want true", sched["available"])
	}
	byStatus, ok := sched["jobs_by_status"].(map[string]any)
	if !ok {
		t.Fatalf("scheduler.jobs_by_status missing: %v", sched["jobs_by_status"])
	}
	wantByStatus := map[string]float64{"pending": 3, "done": 1, "failed": 1}
	for status, want := range wantByStatus {
		if byStatus[status] != want {
			t.Fatalf("scheduler.jobs_by_status[%s] = %v, want %v (all=%v)", status, byStatus[status], want, byStatus)
		}
	}
	pendingChains, ok := sched["pending_chains"].(map[string]any)
	if !ok {
		t.Fatalf("scheduler.pending_chains missing: %v", sched["pending_chains"])
	}
	for _, jobType := range []string{"backup", "reconcile", "import"} {
		if pendingChains[jobType] != float64(1) {
			t.Fatalf("scheduler.pending_chains[%s] = %v, want 1 (all=%v)", jobType, pendingChains[jobType], pendingChains)
		}
	}
	if len(pendingChains) != 3 {
		t.Fatalf("scheduler.pending_chains = %v, want 3 types", pendingChains)
	}
	if sched["terminal_rows"] != float64(2) {
		t.Fatalf("scheduler.terminal_rows = %v, want 2", sched["terminal_rows"])
	}

	periodicJobs, ok := sched["periodic_jobs"].([]any)
	if !ok || len(periodicJobs) != 2 {
		t.Fatalf("scheduler.periodic_jobs = %v, want 2 entries", sched["periodic_jobs"])
	}
	backupPeriodic, ok := periodicJobs[0].(map[string]any)
	if !ok {
		t.Fatalf("periodic job 0 is not an object: %v", periodicJobs[0])
	}
	if backupPeriodic["id"] != scheduler.PeriodicID("backup") || backupPeriodic["job_type"] != "backup" || backupPeriodic["kind"] != "periodic" {
		t.Fatalf("periodic job identity fields = %v", backupPeriodic)
	}
	if backupPeriodic["status"] != "pending" || backupPeriodic["attempt"] != float64(2) || backupPeriodic["last_error"] != "periodic backup failed" {
		t.Fatalf("periodic job state fields = %v", backupPeriodic)
	}
	if s, _ := backupPeriodic["next_run_at"].(string); s == "" {
		t.Fatalf("periodic job missing next_run_at: %v", backupPeriodic)
	}
	if s, _ := backupPeriodic["lease_until"].(string); s == "" {
		t.Fatalf("periodic job missing lease_until: %v", backupPeriodic)
	}
	reconcilePeriodic := periodicJobs[1].(map[string]any)
	if reconcilePeriodic["job_type"] != "reconcile" || reconcilePeriodic["last_error"] != "" {
		t.Fatalf("reconcile periodic job = %v", reconcilePeriodic)
	}
	if _, present := reconcilePeriodic["lease_until"]; !present {
		t.Fatalf("reconcile periodic job missing lease_until key: %v", reconcilePeriodic)
	}
	for _, key := range []string{"id", "job_type", "kind", "status", "attempt", "last_error", "next_run_at", "lease_until"} {
		if _, present := backupPeriodic[key]; !present {
			t.Fatalf("periodic job missing key %q: %v", key, backupPeriodic)
		}
	}

	recentRuns, ok := sched["recent_runs"].([]any)
	if !ok || len(recentRuns) != 2 {
		t.Fatalf("scheduler.recent_runs = %v, want 2 entries", sched["recent_runs"])
	}
	newestRun, ok := recentRuns[0].(map[string]any)
	if !ok {
		t.Fatalf("recent run 0 is not an object: %v", recentRuns[0])
	}
	if newestRun["id"] != "run_monitor_2" || newestRun["job_type"] != "backup" || newestRun["kind"] != "periodic" ||
		newestRun["status"] != "failed" || newestRun["attempt"] != float64(2) || newestRun["error"] != "run boom" ||
		newestRun["duration_ms"] != float64(120) {
		t.Fatalf("newest run fields = %v", newestRun)
	}
	for _, key := range []string{"id", "job_type", "kind", "started_at", "finished_at", "status", "attempt", "error", "duration_ms"} {
		if _, present := newestRun[key]; !present {
			t.Fatalf("recent run missing key %q: %v", key, newestRun)
		}
	}
	if ts, _ := newestRun["started_at"].(string); ts == "" {
		t.Fatalf("recent run missing started_at: %v", newestRun)
	}
	if ts, _ := newestRun["finished_at"].(string); ts == "" {
		t.Fatalf("recent run missing finished_at: %v", newestRun)
	}
	oldestRun := recentRuns[1].(map[string]any)
	if oldestRun["id"] != "run_monitor_1" || oldestRun["status"] != "done" || oldestRun["error"] != "" || oldestRun["duration_ms"] != float64(40) {
		t.Fatalf("oldest run fields = %v", oldestRun)
	}

	// storage block, strict field names.
	storage, ok := out["storage"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing storage block: %s", body)
	}
	db, ok := storage["db"].(map[string]any)
	if !ok {
		t.Fatalf("storage.db missing: %v", storage["db"])
	}
	if db["backend"] != "sqlite" || db["path"] != srv.Cfg.SQLitePath {
		t.Fatalf("storage.db identity = backend %v path %v, want sqlite/%s", db["backend"], db["path"], srv.Cfg.SQLitePath)
	}
	for _, key := range []string{"size_bytes", "wal_bytes", "shm_bytes", "freelist_bytes"} {
		v, ok := db[key].(float64)
		if !ok || v < 0 {
			t.Fatalf("storage.db.%s = %v, want non-negative number", key, db[key])
		}
	}
	if db["size_bytes"].(float64) <= 0 {
		t.Fatalf("storage.db.size_bytes = %v, want > 0", db["size_bytes"])
	}

	backups, ok := storage["backups"].(map[string]any)
	if !ok {
		t.Fatalf("storage.backups missing: %v", storage["backups"])
	}
	wantBackups := map[string]any{
		"count": float64(1), "total_bytes": float64(1234), "last_success_at": "2026-12-31T00:00:00Z",
		"keep": float64(3), "max_total_mb": float64(64),
	}
	for k, want := range wantBackups {
		if backups[k] != want {
			t.Fatalf("storage.backups[%s] = %v, want %v (all=%v)", k, backups[k], want, backups)
		}
	}
	if len(backups) != len(wantBackups) {
		t.Fatalf("storage.backups fields = %v, want exactly %v", backups, wantBackups)
	}

	stSched, ok := storage["scheduler"].(map[string]any)
	if !ok {
		t.Fatalf("storage.scheduler missing: %v", storage["scheduler"])
	}
	if !reflect.DeepEqual(stSched["pending_chains"], pendingChains) {
		t.Fatalf("storage.scheduler.pending_chains = %v, want %v", stSched["pending_chains"], pendingChains)
	}
	if stSched["terminal_rows"] != float64(2) {
		t.Fatalf("storage.scheduler.terminal_rows = %v, want 2", stSched["terminal_rows"])
	}
	if !reflect.DeepEqual(stSched["recent_runs"], recentRuns) {
		t.Fatalf("storage.scheduler.recent_runs differs from scheduler.recent_runs")
	}

	idx, ok := storage["index"].(map[string]any)
	if !ok {
		t.Fatalf("storage.index missing: %v", storage["index"])
	}
	if idx["dirty"] != float64(1) || idx["stale"] != float64(1) || idx["last_reconcile_at"] != "2026-12-31T01:02:03Z" {
		t.Fatalf("storage.index = %v, want dirty=1 stale=1 last_reconcile_at=2026-12-31T01:02:03Z", idx)
	}

	lance, ok := storage["lancedb"].(map[string]any)
	if !ok {
		t.Fatalf("storage.lancedb missing: %v", storage["lancedb"])
	}
	wantLance := map[string]any{
		"version": float64(12), "rows": float64(34), "deleted_rows": float64(5), "fragments": float64(6),
		"small_fragments": float64(2), "total_bytes": float64(7890), "fts_ready": true,
		"state": "ok", "checked_at": "2026-12-31T01:00:05Z", "error": "",
	}
	for k, want := range wantLance {
		if lance[k] != want {
			t.Fatalf("storage.lancedb[%s] = %v, want %v (all=%v)", k, lance[k], want, lance)
		}
	}
	indices, ok := lance["indices"].([]any)
	if !ok || len(indices) != 1 || indices[0] != "fts" {
		t.Fatalf("storage.lancedb.indices = %v, want [fts]", lance["indices"])
	}
	lastMaint, ok := lance["last_maintenance"].(map[string]any)
	if !ok {
		t.Fatalf("storage.lancedb.last_maintenance = %v", lance["last_maintenance"])
	}
	if lastMaint["at"] != "2026-12-31T01:00:00Z" || lastMaint["ok"] != true || lastMaint["error"] != "" {
		t.Fatalf("storage.lancedb.last_maintenance = %v", lastMaint)
	}
	if len(lastMaint) != 3 {
		t.Fatalf("last_maintenance fields = %v, want at/ok/error", lastMaint)
	}
}

func TestMonitorStorageWithoutSchedulerTables(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, body := storageGet(t, http.DefaultClient, ts.URL+"/api/admin/monitor", adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET monitor without scheduler tables = %d: %s, want 200", resp.StatusCode, body)
	}
	out := decodeJSONBody(t, body)

	sched, ok := out["scheduler"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing scheduler block: %s", body)
	}
	if sched["available"] != false {
		t.Fatalf("scheduler.available = %v, want false without scheduler tables", sched["available"])
	}
	if len(sched["pending_chains"].(map[string]any)) != 0 {
		t.Fatalf("scheduler.pending_chains = %v, want {}", sched["pending_chains"])
	}
	if jobs, ok := sched["periodic_jobs"].([]any); !ok || len(jobs) != 0 {
		t.Fatalf("scheduler.periodic_jobs = %v, want []", sched["periodic_jobs"])
	}
	if runs, ok := sched["recent_runs"].([]any); !ok || len(runs) != 0 {
		t.Fatalf("scheduler.recent_runs = %v, want []", sched["recent_runs"])
	}
	if sched["terminal_rows"] != float64(0) {
		t.Fatalf("scheduler.terminal_rows = %v, want 0", sched["terminal_rows"])
	}

	storage, ok := out["storage"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing storage block: %s", body)
	}
	stSched, ok := storage["scheduler"].(map[string]any)
	if !ok {
		t.Fatalf("storage.scheduler missing: %v", storage["scheduler"])
	}
	if m, ok := stSched["pending_chains"].(map[string]any); !ok || len(m) != 0 {
		t.Fatalf("storage.scheduler.pending_chains = %v, want {}", stSched["pending_chains"])
	}
	if runs, ok := stSched["recent_runs"].([]any); !ok || len(runs) != 0 {
		t.Fatalf("storage.scheduler.recent_runs = %v, want []", stSched["recent_runs"])
	}
	if stSched["terminal_rows"] != float64(0) {
		t.Fatalf("storage.scheduler.terminal_rows = %v, want 0", stSched["terminal_rows"])
	}

	backups := storage["backups"].(map[string]any)
	if backups["count"] != float64(0) || backups["total_bytes"] != float64(0) || backups["last_success_at"] != "" ||
		backups["keep"] != float64(7) || backups["max_total_mb"] != float64(0) {
		t.Fatalf("storage.backups defaults = %v", backups)
	}
	idx := storage["index"].(map[string]any)
	if idx["dirty"] != float64(0) || idx["stale"] != float64(0) || idx["last_reconcile_at"] != "" {
		t.Fatalf("storage.index = %v, want zeros", idx)
	}
	lance, ok := storage["lancedb"].(map[string]any)
	if !ok {
		t.Fatalf("storage.lancedb missing: %v", storage["lancedb"])
	}
	indices, ok := lance["indices"].([]any)
	if !ok || indices == nil {
		t.Fatalf("storage.lancedb.indices = %v, want non-null []", lance["indices"])
	}
	if len(indices) != 0 {
		t.Fatalf("storage.lancedb.indices = %v, want []", lance["indices"])
	}
	if lance["version"] != float64(0) || lance["fragments"] != float64(0) || lance["total_bytes"] != float64(0) ||
		lance["fts_ready"] != false || lance["state"] != "" || lance["checked_at"] != "" || lance["error"] != "" {
		t.Fatalf("storage.lancedb zero values = %v", lance)
	}
	if lm, ok := lance["last_maintenance"].(map[string]any); !ok || lm["at"] != "" || lm["ok"] != false || lm["error"] != "" {
		t.Fatalf("storage.lancedb.last_maintenance = %v", lance["last_maintenance"])
	}
	// monitor.system.index is present even when scheduler tables are missing.
	if sys, ok := out["system"].(map[string]any); !ok || sys["index"] == nil {
		t.Fatalf("monitor.system.index missing: %v", out["system"])
	}
}

// --- /metrics ----------------------------------------------------------------

func metricValue(t *testing.T, rendered, prefix string) int64 {
	t.Helper()
	for _, line := range strings.Split(rendered, "\n") {
		if strings.HasPrefix(line, prefix) {
			raw := strings.TrimSpace(strings.TrimPrefix(line, prefix))
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				t.Fatalf("metric %q value %q is not an integer: %v", prefix, raw, err)
			}
			return n
		}
	}
	t.Fatalf("metric %q not found in:\n%s", prefix, rendered)
	return 0
}

func fetchMetrics(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics = %d: %s", resp.StatusCode, body)
	}
	return string(body)
}

func TestMetricSetLabeledGaugeRendering(t *testing.T) {
	m := newMetricSet()
	m.Inc("counter")
	m.SetGauge("plain_gauge", 2)
	m.IncLabeled("labeled_counter", map[string]string{"a": "b"})
	m.ObserveHistogram("hist", nil, 5)
	m.SetLabeledGauge("labeled_gauge", map[string]string{"job_type": "backup", "status": "pending"}, 3)
	m.SetLabeledGauge("labeled_gauge", map[string]string{"job_type": "backup", "status": "pending"}, 4)

	rendered := m.render()
	for _, want := range []string{
		`sean_counter 1`,
		`sean_plain_gauge 2`,
		`sean_labeled_counter{a="b"} 1`,
		`sean_labeled_gauge{job_type="backup",status="pending"} 4`,
		`sean_hist_bucket{le="5"} 1`,
		`sean_hist_count{} 1`,
	} {
		if !strings.Contains(rendered, want+"\n") {
			t.Fatalf("missing %q in rendered metrics:\n%s", want, rendered)
		}
	}
}

func TestMetricsStorageGauges(t *testing.T) {
	srv, st, aclID, _ := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	seedMonitorStorageFixture(t, srv, st, aclID)

	rendered := fetchMetrics(t, ts.URL+"/metrics")
	for _, want := range []string{
		// scheduler job rows (GROUP BY job_type,status)
		`sean_scheduler_job_rows{job_type="backup",status="pending"} 1`,
		`sean_scheduler_job_rows{job_type="reconcile",status="pending"} 1`,
		`sean_scheduler_job_rows{job_type="import",status="pending"} 1`,
		`sean_scheduler_job_rows{job_type="distill",status="done"} 1`,
		`sean_scheduler_job_rows{job_type="distill",status="failed"} 1`,
		// pending chains per type
		`sean_scheduler_pending_chains{job_type="backup"} 1`,
		`sean_scheduler_pending_chains{job_type="reconcile"} 1`,
		`sean_scheduler_pending_chains{job_type="import"} 1`,
		// terminal rows
		`sean_scheduler_terminal_rows 2`,
		// scheduler_run history grouped counts
		`sean_scheduler_runs_total{job_type="backup",status="failed"} 1`,
		`sean_scheduler_runs_total{job_type="distill",status="done"} 1`,
		// backups
		`sean_backup_count 1`,
		`sean_backup_size_bytes 1234`,
		// lancedb snapshot
		`sean_lancedb_versions 12`,
		`sean_lancedb_fragments 6`,
		`sean_lancedb_size_bytes 7890`,
		// index backlog
		`sean_index_dirty_count 1`,
		`sean_index_stale_count 1`,
		// retention deleted totals (including the six required tables with 0)
		`sean_retention_deleted_total{table="audit_log"} 12`,
		`sean_retention_deleted_total{table="search_feedback"} 3`,
		`sean_retention_deleted_total{table="search_event"} 0`,
		`sean_retention_deleted_total{table="wiki_hint_event"} 0`,
		`sean_retention_deleted_total{table="scheduler_job"} 0`,
		`sean_retention_deleted_total{table="scheduler_run"} 0`,
		// embedding defaults: ok / not required / 0%
		`sean_embedding_status 0`,
		`sean_embedding_rebuild_required 0`,
		`sean_embedding_rebuild_progress_percent 0`,
	} {
		if !strings.Contains(rendered, want+"\n") {
			t.Fatalf("missing metric %q in:\n%s", want, rendered)
		}
	}

	// DB file sizes: db > 0, wal/shm present (missing sidecars are 0).
	if got := metricValue(t, rendered, `sean_db_size_bytes{file="db"} `); got <= 0 {
		t.Fatalf("sean_db_size_bytes{file=\"db\"} = %d, want > 0", got)
	}
	_ = metricValue(t, rendered, `sean_db_size_bytes{file="wal"} `)
	_ = metricValue(t, rendered, `sean_db_size_bytes{file="shm"} `)

	// Backup last-success timestamp is Unix seconds.
	successAt, err := time.Parse(time.RFC3339Nano, "2026-12-31T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, rendered, `sean_backup_last_success_timestamp_seconds `); got != successAt.Unix() {
		t.Fatalf("sean_backup_last_success_timestamp_seconds = %d, want %d", got, successAt.Unix())
	}

	// Existing gauges remain present alongside the new ones.
	for _, want := range []string{
		`sean_db_backend 0`,
		`sean_search_backend 0`,
		`sean_schema_version `,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("legacy metric %q missing in:\n%s", want, rendered)
		}
	}

	// Embedding state transitions drive the status/required/progress gauges.
	ctx := context.Background()
	setEmbedding := func(status string, required bool, progress string) {
		t.Helper()
		flag := "false"
		if required {
			flag = "true"
		}
		for k, v := range map[string]string{
			service.EmbeddingStatusSettingKey:          status,
			service.EmbeddingRebuildRequiredSettingKey: flag,
			service.EmbeddingRebuildProgressSettingKey: progress,
			service.EmbeddingStatusUpdatedAtSettingKey: domain.Now(),
		} {
			if err := st.SetSetting(ctx, k, v); err != nil {
				t.Fatalf("set %s: %v", k, err)
			}
		}
	}

	setEmbedding(service.EmbeddingStatusRebuildRequired, true, `{"phase":"db","done":25,"total":100}`)
	rendered = fetchMetrics(t, ts.URL+"/metrics")
	for _, want := range []string{
		`sean_embedding_status 1`,
		`sean_embedding_rebuild_required 1`,
		`sean_embedding_rebuild_progress_percent 25`,
	} {
		if !strings.Contains(rendered, want+"\n") {
			t.Fatalf("after rebuild_required missing metric %q in:\n%s", want, rendered)
		}
	}

	setEmbedding(service.EmbeddingStatusRebuilding, true, `{"phase":"baseline_running","done":150,"total":100}`)
	rendered = fetchMetrics(t, ts.URL+"/metrics")
	for _, want := range []string{
		`sean_embedding_status 2`,
		`sean_embedding_rebuild_required 1`,
		`sean_embedding_rebuild_progress_percent 100`,
	} {
		if !strings.Contains(rendered, want+"\n") {
			t.Fatalf("after rebuilding missing metric %q in:\n%s", want, rendered)
		}
	}

	setEmbedding(service.EmbeddingStatusFailed, true, `{"phase":"db","done":4,"total":0}`)
	rendered = fetchMetrics(t, ts.URL+"/metrics")
	for _, want := range []string{
		`sean_embedding_status 3`,
		`sean_embedding_rebuild_required 1`,
		`sean_embedding_rebuild_progress_percent 0`,
	} {
		if !strings.Contains(rendered, want+"\n") {
			t.Fatalf("after failed missing metric %q in:\n%s", want, rendered)
		}
	}
}

// TestMetricsWithoutSchedulerOrLanceData verifies the scrape does not fail and
// still reports zeros when optional tables/settings are absent.
func TestMetricsWithoutSchedulerOrLanceData(t *testing.T) {
	srv, _, _, _ := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	rendered := fetchMetrics(t, ts.URL+"/metrics")
	for _, want := range []string{
		`sean_scheduler_terminal_rows 0`,
		`sean_backup_count 0`,
		`sean_backup_size_bytes 0`,
		`sean_backup_last_success_timestamp_seconds 0`,
		`sean_lancedb_versions 0`,
		`sean_lancedb_fragments 0`,
		`sean_lancedb_size_bytes 0`,
		`sean_index_dirty_count 0`,
		`sean_index_stale_count 0`,
		`sean_embedding_status 0`,
		`sean_retention_deleted_total{table="audit_log"} 0`,
		`sean_retention_deleted_total{table="scheduler_run"} 0`,
	} {
		if !strings.Contains(rendered, want+"\n") {
			t.Fatalf("missing metric %q in:\n%s", want, rendered)
		}
	}
	// Scheduler group-by series are absent (no rows / no tables), never NaN.
	if strings.Contains(rendered, "sean_scheduler_job_rows{") {
		t.Fatalf("unexpected scheduler_job_rows series without scheduler table:\n%s", rendered)
	}
	if strings.Contains(rendered, "sean_scheduler_pending_chains{") {
		t.Fatalf("unexpected scheduler_pending_chains series without scheduler table:\n%s", rendered)
	}
	if strings.Contains(rendered, `sean_db_size_bytes{file="db"}`) == false {
		t.Fatalf("sqlite db size series missing:\n%s", rendered)
	}
}
