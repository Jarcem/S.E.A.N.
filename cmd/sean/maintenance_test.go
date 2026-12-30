package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/embedding"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

// ---------------------------------------------------------------------------
// Shared test helpers
// ---------------------------------------------------------------------------

const maintBackupLayout = "20060102T150405Z"

// maintClosedAddr returns a loopback address that was just closed. Health
// checks against it fail to connect, which the maintenance commands treat as
// "service stopped".
func maintClosedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for free port: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return addr
}

func maintTestConfig(t *testing.T, dir string) config.Config {
	t.Helper()
	return config.Config{
		Addr:           maintClosedAddr(t),
		DataDir:        dir,
		DBBackend:      "sqlite",
		SQLitePath:     filepath.Join(dir, "sean.db"),
		LanceDBPath:    filepath.Join(dir, "lancedb"),
		SearchBackend:  "embedded",
		EmbeddingModel: "hash-v2",
		EmbeddingDim:   8,
		ConfigSeed:     7,
		WorkerMode:     "embedded",
	}
}

func maintOpenStore(t *testing.T, cfg config.Config) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return st
}

func maintRun(t *testing.T, cfg *config.Config, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := runMaintenanceWith(context.Background(), args, cfg, &out, &errOut)
	return out.String(), errOut.String(), err
}

func maintRunDeps(t *testing.T, cfg *config.Config, deps maintenanceDeps, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	deps.out = &out
	deps.errOut = &errOut
	err := runMaintenanceWithDeps(context.Background(), args, cfg, deps)
	return out.String(), errOut.String(), err
}

func maintScalar(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func maintSetting(t *testing.T, st *store.Store, key string) (string, bool) {
	t.Helper()
	raw, ok, err := st.GetSetting(context.Background(), key)
	if err != nil {
		t.Fatalf("get setting %s: %v", key, err)
	}
	return raw, ok
}

func maintMustSetting(t *testing.T, st *store.Store, key string) string {
	t.Helper()
	raw, ok := maintSetting(t, st, key)
	if !ok {
		t.Fatalf("setting %s is missing", key)
	}
	return raw
}

func maintSetSetting(t *testing.T, st *store.Store, key, value string) {
	t.Helper()
	if err := st.SetSetting(context.Background(), key, value); err != nil {
		t.Fatalf("set setting %s: %v", key, err)
	}
}

type maintAuditRow struct {
	actor        string
	actorType    string
	resourceType string
	resourceID   string
	detail       string
}

func maintAuditRows(t *testing.T, st *store.Store, action string) []maintAuditRow {
	t.Helper()
	rows, err := st.DB.QueryContext(context.Background(), `SELECT actor, actor_type, resource_type, resource_id, detail FROM audit_log WHERE action=? ORDER BY rowid`, action)
	if err != nil {
		t.Fatalf("query audits for %s: %v", action, err)
	}
	defer rows.Close()
	out := []maintAuditRow{}
	for rows.Next() {
		var r maintAuditRow
		if err := rows.Scan(&r.actor, &r.actorType, &r.resourceType, &r.resourceID, &r.detail); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	return out
}

func maintFloat32Bytes(vec []float32) []byte {
	b := make([]byte, len(vec)*4)
	for i, f := range vec {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

func maintDecodeFloat32(b []byte) []float32 {
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

// maintHashEmbeddingBytes returns the persisted BLOB a hash embedder produces
// for model/dim (NewFromConfig falls back to HashEmbedder when APIBase is
// empty).
func maintHashEmbeddingBytes(t *testing.T, dim int, content string) []byte {
	t.Helper()
	vec := embedding.NewHashEmbedder(dim).Embed(content)
	if len(vec) != dim {
		t.Fatalf("hash embedder returned dimension %d, want %d", len(vec), dim)
	}
	f32 := make([]float32, len(vec))
	for i, v := range vec {
		f32[i] = float32(v)
	}
	return maintFloat32Bytes(f32)
}

func maintInsertKnowledge(t *testing.T, st *store.Store, id string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO knowledge(id,node_id,title,acl_policy_id,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		id, "node-"+id, "title "+id, "acl-default", "active", now, now); err != nil {
		t.Fatalf("insert knowledge %s: %v", id, err)
	}
}

func maintInsertLiveChunk(t *testing.T, st *store.Store, id, knowledgeID string, idx int, content, model string, dim int, emb []byte) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO knowledge_chunk(id,knowledge_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id,embedding_model,embedding_dim) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		id, knowledgeID, idx, content, "hash-"+id, emb, "acl-default", 0, "", model, dim); err != nil {
		t.Fatalf("insert live chunk %s: %v", id, err)
	}
}

func maintInsertVersionChunk(t *testing.T, st *store.Store, knowledgeID string, version, idx int, chunkID, content, model string, dim int, emb []byte) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO knowledge_version_chunk(knowledge_id,version,chunk_id,chunk_index,content,content_hash,embedding,acl_policy_id,page_no,source_doc_id,embedding_model,embedding_dim) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		knowledgeID, version, chunkID, idx, content, "hash-"+chunkID, emb, "acl-default", 0, "", model, dim); err != nil {
		t.Fatalf("insert version chunk %s v%d[%d]: %v", knowledgeID, version, idx, err)
	}
}

// maintQuerySettingDirect reads one setting over an independent SQLite
// connection. It is used from inside an injected embedder (while the
// maintenance command holds its own store connection) to observe progress
// written between batches.
func maintQuerySettingDirect(t *testing.T, dbPath, key string) (string, bool) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open direct sqlite: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var value string
	err = db.QueryRowContext(context.Background(), `SELECT value FROM settings WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		t.Fatalf("read setting %s directly: %v", key, err)
	}
	return value, true
}

// ---------------------------------------------------------------------------
// Usage, help and argument validation
// ---------------------------------------------------------------------------

func TestMaintenanceUsageAndArgumentErrors(t *testing.T) {
	ctx := context.Background()
	cfg := maintTestConfig(t, t.TempDir())
	cases := []struct {
		name       string
		args       []string
		wantErr    bool
		wantOut    string
		wantErrOut string
	}{
		{name: "no args", args: nil, wantErr: true, wantErrOut: "Usage: sean maintenance"},
		{name: "global help", args: []string{"-h"}, wantOut: "Usage: sean maintenance <command>"},
		{name: "global long help", args: []string{"--help"}, wantOut: "Usage: sean maintenance <command>"},
		{name: "unknown command", args: []string{"bogus"}, wantErr: true, wantErrOut: "unknown command \"bogus\""},
		{name: "db missing subcommand", args: []string{"db"}, wantErr: true, wantErrOut: "Usage: sean maintenance db"},
		{name: "db unknown subcommand", args: []string{"db", "bogus"}, wantErr: true, wantErrOut: "unknown subcommand \"bogus\""},
		{name: "db vacuum extra arg", args: []string{"db", "vacuum", "extra"}, wantErr: true, wantErrOut: "Usage: sean maintenance db vacuum"},
		{name: "db vacuum unknown flag", args: []string{"db", "vacuum", "--force"}, wantErr: true, wantErrOut: "Usage: sean maintenance db vacuum"},
		{name: "db vacuum help", args: []string{"db", "vacuum", "-h"}, wantOut: "Usage: sean maintenance db vacuum"},
		{name: "db prune-jobs help", args: []string{"db", "prune-jobs", "--help"}, wantOut: "Usage: sean maintenance db prune-jobs"},
		{name: "db prune-jobs extra arg", args: []string{"db", "prune-jobs", "x"}, wantErr: true, wantErrOut: "Usage: sean maintenance db prune-jobs"},
		{name: "backup missing subcommand", args: []string{"backup"}, wantErr: true, wantErrOut: "Usage: sean maintenance backup"},
		{name: "backup unknown subcommand", args: []string{"backup", "bogus"}, wantErr: true, wantErrOut: "unknown subcommand \"bogus\""},
		{name: "backup restore missing file", args: []string{"backup", "restore"}, wantErr: true, wantErrOut: "Usage: sean maintenance backup restore"},
		{name: "backup restore two files", args: []string{"backup", "restore", "a.db", "b.db"}, wantErr: true, wantErrOut: "Usage: sean maintenance backup restore"},
		{name: "backup restore help", args: []string{"backup", "restore", "-h"}, wantOut: "Usage: sean maintenance backup restore"},
		{name: "backup restore long help", args: []string{"backup", "restore", "--help"}, wantOut: "Usage: sean maintenance backup restore"},
		{name: "legacy help", args: []string{"legacy", "--help"}, wantOut: "Usage: sean maintenance legacy"},
		{name: "legacy dry-run and yes", args: []string{"legacy", "--dry-run", "--yes"}, wantErr: true, wantErrOut: "mutually exclusive"},
		{name: "legacy yes and dry-run reversed", args: []string{"legacy", "--yes", "--dry-run"}, wantErr: true, wantErrOut: "mutually exclusive"},
		{name: "legacy unknown flag", args: []string{"legacy", "--force"}, wantErr: true, wantErrOut: "Usage: sean maintenance legacy"},
		{name: "legacy extra arg", args: []string{"legacy", "extra"}, wantErr: true, wantErrOut: "Usage: sean maintenance legacy"},
		{name: "index missing subcommand", args: []string{"index"}, wantErr: true, wantErrOut: "Usage: sean maintenance index"},
		{name: "index unknown subcommand", args: []string{"index", "bogus"}, wantErr: true, wantErrOut: "unknown subcommand \"bogus\""},
		{name: "index rebuild help", args: []string{"index", "rebuild", "--help"}, wantOut: "Usage: sean maintenance index rebuild"},
		{name: "index rebuild batch size zero", args: []string{"index", "rebuild", "--batch-size", "0"}, wantErr: true, wantErrOut: "batch-size must be > 0"},
		{name: "index rebuild batch size negative", args: []string{"index", "rebuild", "--batch-size", "-3"}, wantErr: true, wantErrOut: "batch-size must be > 0"},
		{name: "index rebuild batch size non-numeric", args: []string{"index", "rebuild", "--batch-size", "abc"}, wantErr: true, wantErrOut: "invalid value"},
		{name: "index rebuild extra arg", args: []string{"index", "rebuild", "extra"}, wantErr: true, wantErrOut: "Usage: sean maintenance index rebuild"},
		{name: "index rebuild unknown flag", args: []string{"index", "rebuild", "--force"}, wantErr: true, wantErrOut: "Usage: sean maintenance index rebuild"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := runMaintenanceWith(ctx, tc.args, &cfg, &out, &errOut)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("runMaintenanceWith(%v) = nil error, want error", tc.args)
				}
			} else if err != nil {
				t.Fatalf("runMaintenanceWith(%v) error: %v\nout=%s\nerrOut=%s", tc.args, err, out.String(), errOut.String())
			}
			if tc.wantOut != "" && !strings.Contains(out.String(), tc.wantOut) {
				t.Errorf("stdout = %q, want substring %q", out.String(), tc.wantOut)
			}
			if tc.wantErrOut != "" && !strings.Contains(errOut.String(), tc.wantErrOut) {
				t.Errorf("stderr = %q, want substring %q", errOut.String(), tc.wantErrOut)
			}
			if tc.wantErr && tc.wantErrOut == "" && strings.TrimSpace(errOut.String()) == "" {
				t.Errorf("usage/argument error printed nothing to stderr (err=%v)", err)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Stop-service health check
// ---------------------------------------------------------------------------

func TestMaintenanceHealthURL(t *testing.T) {
	cases := []struct {
		addr string
		want string
	}{
		{addr: ":8000", want: "http://127.0.0.1:8000/health"},
		{addr: "0.0.0.0:8000", want: "http://127.0.0.1:8000/health"},
		{addr: "[::]:9000", want: "http://127.0.0.1:9000/health"},
		{addr: "localhost:8123", want: "http://localhost:8123/health"},
		{addr: "127.0.0.1:7000", want: "http://127.0.0.1:7000/health"},
		{addr: "", want: "http://127.0.0.1:8000/health"},
	}
	for _, tc := range cases {
		got, err := maintenanceHealthURL(tc.addr)
		if err != nil {
			t.Fatalf("maintenanceHealthURL(%q): %v", tc.addr, err)
		}
		if got != tc.want {
			t.Errorf("maintenanceHealthURL(%q) = %q, want %q", tc.addr, got, tc.want)
		}
	}
	if _, err := maintenanceHealthURL("not-an-address"); err == nil {
		t.Error("maintenanceHealthURL accepted an address without a port")
	}
}

func TestEnsureServiceStopped(t *testing.T) {
	ctx := context.Background()

	running := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	cfgRunning := config.Config{Addr: running.Listener.Addr().String()}
	err := ensureServiceStopped(ctx, cfgRunning)
	if err == nil {
		running.Close()
		t.Fatal("ensureServiceStopped returned nil while /health answered 200")
	}
	if !strings.Contains(err.Error(), "running") || !strings.Contains(err.Error(), "/health") {
		t.Errorf("error = %q, want mention of running service and /health", err)
	}
	running.Close()

	// After the server is stopped the port refuses connections: not blocked.
	if err := ensureServiceStopped(ctx, cfgRunning); err != nil {
		t.Fatalf("ensureServiceStopped after close: %v", err)
	}

	// A wildcard listen address is probed on loopback.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if err := ensureServiceStopped(ctx, config.Config{Addr: fmt.Sprintf("0.0.0.0:%d", port)}); err != nil {
		t.Fatalf("ensureServiceStopped for wildcard address: %v", err)
	}

	// Non-2xx health responses do not block (only a healthy 2xx service does).
	degraded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer degraded.Close()
	if err := ensureServiceStopped(ctx, config.Config{Addr: degraded.Listener.Addr().String()}); err != nil {
		t.Fatalf("ensureServiceStopped with 503 health: %v", err)
	}
}

// ---------------------------------------------------------------------------
// db vacuum
// ---------------------------------------------------------------------------

func TestMaintenanceVacuumPlan(t *testing.T) {
	sqlitePlan, err := maintenanceVacuumPlan("sqlite")
	if err != nil {
		t.Fatalf("sqlite plan: %v", err)
	}
	if len(sqlitePlan) != 2 || sqlitePlan[0] != "PRAGMA wal_checkpoint(TRUNCATE)" || sqlitePlan[1] != "VACUUM" {
		t.Fatalf("sqlite plan = %v", sqlitePlan)
	}
	pgPlan, err := maintenanceVacuumPlan("postgres")
	if err != nil {
		t.Fatalf("postgres plan: %v", err)
	}
	if len(pgPlan) != 1 || pgPlan[0] != "VACUUM (ANALYZE)" {
		t.Fatalf("postgres plan = %v, want [VACUUM (ANALYZE)]", pgPlan)
	}
	for _, stmt := range pgPlan {
		if strings.Contains(strings.ToUpper(stmt), "BEGIN") {
			t.Fatalf("postgres plan must not open a transaction: %v", pgPlan)
		}
	}
	if _, err := maintenanceVacuumPlan("mysql"); err == nil {
		t.Fatal("unsupported backend did not error")
	}
}

func TestMaintenanceVacuumSQLite(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	st := maintOpenStore(t, cfg)

	// Fill then delete ~1.6 MB of audit payload so the database has free pages
	// for VACUUM to reclaim.
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin fill tx: %v", err)
	}
	payload := strings.Repeat("x", 4096)
	for i := 0; i < 400; i++ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO audit_log(id,ts,actor,actor_type,action,resource_type,resource_id,acl_policy_id,decision,detail,ip) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			fmt.Sprintf("fill-%04d", i), time.Now().UTC().Format(time.RFC3339Nano), "test", "system", "bulk_fill", "audit", "", "", "allow", payload, ""); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert fill row: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit fill tx: %v", err)
	}
	if _, err := st.DB.ExecContext(ctx, `DELETE FROM audit_log WHERE action='bulk_fill'`); err != nil {
		t.Fatalf("delete fill rows: %v", err)
	}
	var busy, logFrames, checkpointed int
	if err := st.DB.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		t.Fatalf("test pre-checkpoint: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	beforeInfo, err := os.Stat(cfg.SQLitePath)
	if err != nil {
		t.Fatalf("stat db before: %v", err)
	}
	if beforeInfo.Size() < 1_000_000 {
		t.Fatalf("test setup expected a >1MB database before vacuum, got %d bytes", beforeInfo.Size())
	}

	out, errOut, err := maintRun(t, &cfg, "db", "vacuum")
	if err != nil {
		t.Fatalf("db vacuum: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	for _, want := range []string{
		"database: backend=sqlite path=" + cfg.SQLitePath,
		"before: main_bytes=",
		"wal checkpoint: busy=0",
		"after: main_bytes=",
		"reclaimed:",
		"audit: maintenance_vacuum recorded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("vacuum output missing %q:\n%s", want, out)
		}
	}
	beforeRE := regexp.MustCompile(`before: main_bytes=(\d+)`)
	afterRE := regexp.MustCompile(`after: main_bytes=(\d+)`)
	bm := beforeRE.FindStringSubmatch(out)
	am := afterRE.FindStringSubmatch(out)
	if len(bm) != 2 || len(am) != 2 {
		t.Fatalf("could not parse before/after sizes from output:\n%s", out)
	}
	beforeOut, afterOut := bm[1], am[1]
	if beforeOut == afterOut {
		t.Errorf("before/after bytes are equal (%s); expected VACUUM to shrink", beforeOut)
	}
	// The measured before size should match the file on disk before the command.
	if fmt.Sprintf("%d", beforeInfo.Size()) != beforeOut {
		t.Errorf("printed before bytes = %s, file size before = %d", beforeOut, beforeInfo.Size())
	}

	afterInfo, err := os.Stat(cfg.SQLitePath)
	if err != nil {
		t.Fatalf("stat db after: %v", err)
	}
	if afterInfo.Size() >= beforeInfo.Size() {
		t.Fatalf("db file did not shrink: before=%d after=%d", beforeInfo.Size(), afterInfo.Size())
	}

	st = maintOpenStore(t, cfg)
	defer st.Close()
	var check string
	if err := st.DB.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil {
		t.Fatalf("quick_check after vacuum: %v", err)
	}
	if check != "ok" {
		t.Fatalf("quick_check after vacuum = %q, want ok", check)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM audit_log WHERE action='bulk_fill'`); got != 0 {
		t.Fatalf("bulk_fill rows = %d after vacuum, want 0", got)
	}
	audits := maintAuditRows(t, st, "maintenance_vacuum")
	if len(audits) != 1 {
		t.Fatalf("maintenance_vacuum audits = %d, want 1", len(audits))
	}
	a := audits[0]
	if a.actor != maintenanceActor || a.actorType != "system" {
		t.Errorf("vacuum audit actor = %q/%q, want %q/system", a.actor, a.actorType, maintenanceActor)
	}
	for _, want := range []string{"backend=sqlite", "before_bytes=" + beforeOut, "after_bytes=" + afterOut, "reclaimed_bytes="} {
		if !strings.Contains(a.detail, want) {
			t.Errorf("vacuum audit detail missing %q: %s", want, a.detail)
		}
	}
}

func TestMaintenanceVacuumRefusesWhileServiceRuns(t *testing.T) {
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	st := maintOpenStore(t, cfg)
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	beforeInfo, err := os.Stat(cfg.SQLitePath)
	if err != nil {
		t.Fatalf("stat db: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	cfg.Addr = srv.Listener.Addr().String()
	out, _, err := maintRun(t, &cfg, "db", "vacuum")
	if err == nil {
		srv.Close()
		t.Fatalf("db vacuum succeeded while health endpoint answered 200:\n%s", out)
	}
	if !strings.Contains(err.Error(), "stop SEAN") {
		t.Errorf("error = %q, want guidance to stop SEAN", err)
	}
	afterRefused, err := os.Stat(cfg.SQLitePath)
	if err != nil {
		t.Fatalf("stat db after refusal: %v", err)
	}
	if afterRefused.Size() != beforeInfo.Size() {
		t.Errorf("database size changed while service was considered running: %d -> %d", beforeInfo.Size(), afterRefused.Size())
	}
	st = maintOpenStore(t, cfg)
	if got := len(maintAuditRows(t, st, "maintenance_vacuum")); got != 0 {
		t.Errorf("maintenance_vacuum audits after refused run = %d, want 0", got)
	}
	_ = st.Close()

	srv.Close()
	cfg.Addr = maintClosedAddr(t)
	out, errOut, err := maintRun(t, &cfg, "db", "vacuum")
	if err != nil {
		t.Fatalf("db vacuum after service stopped: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	if !strings.Contains(out, "maintenance_vacuum recorded") {
		t.Errorf("vacuum output missing audit confirmation:\n%s", out)
	}
}

// ---------------------------------------------------------------------------
// db prune-jobs
// ---------------------------------------------------------------------------

func maintInsertJobRow(t *testing.T, st *store.Store, id, jobType, status, kind string, next, updated time.Time) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, jobType, "null", status, 0, "", next.UTC().Format(time.RFC3339Nano), updated.UTC().Format(time.RFC3339Nano), updated.UTC().Format(time.RFC3339Nano), kind, "", nil); err != nil {
		t.Fatalf("insert scheduler job %s: %v", id, err)
	}
}

func maintInsertRunRow(t *testing.T, st *store.Store, id, jobType, status string, started time.Time) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO scheduler_run(id,job_type,kind,started_at,status,attempt,error,duration_ms) VALUES(?,?,?,?,?,?,?,?)`,
		id, jobType, "oneshot", started.UTC().Format(time.RFC3339Nano), status, 1, "", 10); err != nil {
		t.Fatalf("insert scheduler_run %s: %v", id, err)
	}
}

func TestMaintenancePruneJobs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	st := maintOpenStore(t, cfg)
	now := time.Now().UTC()

	// Creating the scheduler tables mirrors the pre-upgrade DB: tables/columns
	// exist, the partial unique index does not yet.
	if _, err := scheduler.NewStore(ctx, st); err != nil {
		t.Fatalf("scheduler.NewStore: %v", err)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='uq_scheduler_periodic_pending'`); got != 0 {
		t.Fatalf("NewStore unexpectedly created the partial unique index")
	}
	earliestReconcile := now.Add(-90 * time.Minute)
	maintInsertJobRow(t, st, "legacy-reconcile-a", "reconcile", "pending", "oneshot", now.Add(10*time.Minute), now.Add(-time.Hour))
	maintInsertJobRow(t, st, "legacy-reconcile-b", "reconcile", "pending", "oneshot", earliestReconcile, now.Add(-time.Hour))
	maintInsertJobRow(t, st, "legacy-reconcile-c", "reconcile", "pending", "oneshot", now.Add(5*time.Minute), now.Add(-time.Hour))
	maintInsertJobRow(t, st, "legacy-reconcile-done", "reconcile", "done", "oneshot", now.Add(-2*time.Hour), now.Add(-2*time.Hour))
	maintInsertJobRow(t, st, "legacy-backup-a", "backup", "pending", "oneshot", now.Add(2*time.Hour), now.Add(-time.Hour))
	maintInsertJobRow(t, st, "legacy-backup-b", "backup", "pending", "oneshot", now.Add(3*time.Hour), now.Add(-time.Hour))
	maintInsertJobRow(t, st, "legacy-lance-a", "lance_maintenance", "pending", "oneshot", now.Add(30*time.Minute), now.Add(-time.Hour))
	// An existing canonical row whose next_run_at must be preserved even though
	// legacy pending rows for the same type carry an earlier time.
	retentionNext := now.Add(5 * time.Hour)
	maintInsertJobRow(t, st, "periodic:retention", "retention", "pending", "periodic", retentionNext, now.Add(-time.Hour))

	maintInsertJobRow(t, st, "oneshot-old-done", "source_import", "done", "oneshot", now.Add(-10*24*time.Hour), now.Add(-10*24*time.Hour))
	maintInsertJobRow(t, st, "oneshot-old-failed", "distillation", "failed", "oneshot", now.Add(-9*24*time.Hour), now.Add(-9*24*time.Hour))
	maintInsertJobRow(t, st, "oneshot-recent-done", "source_import", "done", "oneshot", now.Add(-24*time.Hour), now.Add(-24*time.Hour))
	maintInsertJobRow(t, st, "oneshot-old-pending", "source_import", "pending", "oneshot", now.Add(-10*24*time.Hour), now.Add(-10*24*time.Hour))

	maintInsertRunRow(t, st, "run-old-done", "reconcile", "done", now.Add(-10*24*time.Hour))
	maintInsertRunRow(t, st, "run-old-failed", "backup", "failed", now.Add(-9*24*time.Hour))
	maintInsertRunRow(t, st, "run-recent", "reconcile", "done", now.Add(-time.Hour))

	// Old-client style operations_config: only the scheduler knobs are present,
	// every other field must be defaulted by OperationsConfig.UnmarshalJSON.
	maintSetSetting(t, st, maintenanceOperationsSetting, `{"scheduler_retention_days":3,"scheduler_run_retention_days":2}`)
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	out, errOut, err := maintRun(t, &cfg, "db", "prune-jobs")
	if err != nil {
		t.Fatalf("db prune-jobs: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	for _, want := range []string{
		"scheduler retention: job_days=3 run_days=2",
		"deleted_legacy_rows=7",
		"created_periodic_rows=9",
		"kept_periodic_rows=1",
		"pruned_terminal_rows=2",
		"pruned_runs=2",
		"ensured_periodic_created=0",
		"ensured_periodic_existing=10",
		"periodic_constraint=ensured",
		"audit: scheduler_legacy_cleanup and maintenance_prune_jobs recorded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prune-jobs output missing %q:\n%s", want, out)
		}
	}

	st = maintOpenStore(t, cfg)
	// 10 canonical periodic rows + oneshot-old-pending + oneshot-recent-done.
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job`); got != 12 {
		t.Fatalf("scheduler_job rows = %d, want 12", got)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE kind='periodic'`); got != 10 {
		t.Fatalf("canonical periodic rows = %d, want 10", got)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE job_type IN ('reconcile','backup','lance_maintenance') AND id <> ('periodic:' || job_type)`); got != 0 {
		t.Fatalf("legacy periodic rows remaining = %d, want 0", got)
	}
	for _, typ := range []string{"reconcile", "promote_observations", "activation_maintenance", "retention", "expire_knowledge", "wiki_reconcile", "backup", "alert_eval", "wiki_maintenance", "lance_maintenance"} {
		if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE id=? AND job_type=? AND kind='periodic' AND status='pending'`, "periodic:"+typ, typ); got != 1 {
			t.Errorf("canonical row for %s missing or not pending (count=%d)", typ, got)
		}
	}
	var reconcileNext string
	if err := st.DB.QueryRowContext(ctx, `SELECT next_run_at FROM scheduler_job WHERE id='periodic:reconcile'`).Scan(&reconcileNext); err != nil {
		t.Fatalf("read reconcile next_run_at: %v", err)
	}
	rt, err := time.Parse(time.RFC3339Nano, reconcileNext)
	if err != nil {
		t.Fatalf("parse reconcile next_run_at %q: %v", reconcileNext, err)
	}
	if !rt.Equal(earliestReconcile) {
		t.Errorf("periodic:reconcile next_run_at = %s, want earliest legacy pending %s", rt, earliestReconcile)
	}
	var retentionNextRaw string
	if err := st.DB.QueryRowContext(ctx, `SELECT next_run_at FROM scheduler_job WHERE id='periodic:retention'`).Scan(&retentionNextRaw); err != nil {
		t.Fatalf("read retention next_run_at: %v", err)
	}
	keepTime, err := time.Parse(time.RFC3339Nano, retentionNextRaw)
	if err != nil {
		t.Fatalf("parse retention next_run_at: %v", err)
	}
	if !keepTime.Equal(retentionNext) {
		t.Errorf("existing canonical periodic:retention next_run_at changed: got %s want %s", keepTime, retentionNext)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE id IN ('oneshot-old-done','oneshot-old-failed')`); got != 0 {
		t.Errorf("expired oneshot terminal rows remaining = %d, want 0", got)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE id='oneshot-recent-done'`); got != 1 {
		t.Errorf("recent oneshot terminal row was pruned")
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE id='oneshot-old-pending'`); got != 1 {
		t.Errorf("old pending oneshot row must not be pruned")
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_run`); got != 1 {
		t.Fatalf("scheduler_run rows = %d, want 1", got)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_run WHERE id='run-recent'`); got != 1 {
		t.Fatalf("recent scheduler_run row was pruned")
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='uq_scheduler_periodic_pending'`); got != 1 {
		t.Fatalf("partial unique index count = %d, want 1", got)
	}
	// The constraint must actually reject a second pending periodic row.
	if _, err := st.DB.ExecContext(ctx,
		`INSERT INTO scheduler_job(id,job_type,payload,status,attempt,last_error,next_run_at,created_at,updated_at,kind,run_token,lease_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		"periodic-dup-reconcile", "reconcile", "null", "pending", 0, "", now.Add(time.Hour).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), "periodic", "", nil); err == nil {
		t.Fatal("partial unique index did not reject a duplicate pending periodic row")
	}
	pruneAudits := maintAuditRows(t, st, "maintenance_prune_jobs")
	if len(pruneAudits) != 1 {
		t.Fatalf("maintenance_prune_jobs audits = %d, want 1", len(pruneAudits))
	}
	pa := pruneAudits[0]
	if pa.actor != maintenanceActor || pa.actorType != "system" {
		t.Errorf("prune audit actor = %q/%q", pa.actor, pa.actorType)
	}
	for _, want := range []string{
		"deleted_legacy_rows=7", "created_periodic_rows=9", "kept_periodic_rows=1",
		"pruned_terminal_rows=2", "pruned_runs=2", "periodic_types=10",
		"scheduler_retention_days=3", "scheduler_run_retention_days=2",
	} {
		if !strings.Contains(pa.detail, want) {
			t.Errorf("maintenance_prune_jobs detail missing %q: %s", want, pa.detail)
		}
	}
	legacyAudits := maintAuditRows(t, st, "scheduler_legacy_cleanup")
	if len(legacyAudits) != 1 {
		t.Fatalf("scheduler_legacy_cleanup audits = %d, want 1", len(legacyAudits))
	}
	for _, want := range []string{"deleted_rows=7", "created_periodic_rows=9", "kept_periodic_rows=1", "pruned_terminal_rows=2", "periodic_types=10"} {
		if !strings.Contains(legacyAudits[0].detail, want) {
			t.Errorf("scheduler_legacy_cleanup detail missing %q: %s", want, legacyAudits[0].detail)
		}
	}
	_ = st.Close()

	// A second run is idempotent: nothing left to delete, canonical rows kept.
	out, errOut, err = maintRun(t, &cfg, "db", "prune-jobs")
	if err != nil {
		t.Fatalf("second db prune-jobs: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	for _, want := range []string{
		"deleted_legacy_rows=0",
		"created_periodic_rows=0",
		"kept_periodic_rows=10",
		"pruned_terminal_rows=0",
		"pruned_runs=0",
		"ensured_periodic_created=0",
		"ensured_periodic_existing=10",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("second prune-jobs output missing %q:\n%s", want, out)
		}
	}
	st = maintOpenStore(t, cfg)
	defer st.Close()
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job`); got != 12 {
		t.Errorf("scheduler_job rows after second run = %d, want 12", got)
	}
	if got := len(maintAuditRows(t, st, "maintenance_prune_jobs")); got != 2 {
		t.Errorf("maintenance_prune_jobs audits after second run = %d, want 2", got)
	}
}

func TestMaintenancePruneJobsUsesDefaultRetention(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	st := maintOpenStore(t, cfg)
	now := time.Now().UTC()
	if _, err := scheduler.NewStore(ctx, st); err != nil {
		t.Fatalf("scheduler.NewStore: %v", err)
	}
	// No operations_config stored: defaults are scheduler_retention_days=7 and
	// scheduler_run_retention_days=7.
	maintInsertJobRow(t, st, "old-8d", "source_import", "done", "oneshot", now.Add(-8*24*time.Hour), now.Add(-8*24*time.Hour))
	maintInsertJobRow(t, st, "recent-6d", "source_import", "done", "oneshot", now.Add(-6*24*time.Hour), now.Add(-6*24*time.Hour))
	maintInsertRunRow(t, st, "run-old-8d", "reconcile", "done", now.Add(-8*24*time.Hour))
	maintInsertRunRow(t, st, "run-recent-6d", "reconcile", "done", now.Add(-6*24*time.Hour))
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	out, errOut, err := maintRun(t, &cfg, "db", "prune-jobs")
	if err != nil {
		t.Fatalf("db prune-jobs: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	for _, want := range []string{"scheduler retention: job_days=7 run_days=7", "pruned_terminal_rows=1", "pruned_runs=1", "deleted_legacy_rows=0"} {
		if !strings.Contains(out, want) {
			t.Errorf("default-retention output missing %q:\n%s", want, out)
		}
	}
	st = maintOpenStore(t, cfg)
	defer st.Close()
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE id='old-8d'`); got != 0 {
		t.Error("8-day-old terminal job was not pruned with default 7-day retention")
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE id='recent-6d'`); got != 1 {
		t.Error("6-day-old terminal job was pruned with default 7-day retention")
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_run WHERE id='run-old-8d'`); got != 0 {
		t.Error("8-day-old scheduler_run was not pruned with default 7-day retention")
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_run WHERE id='run-recent-6d'`); got != 1 {
		t.Error("6-day-old scheduler_run was pruned with default 7-day retention")
	}
	// EnsurePeriodic created all ten canonical rows even though no legacy rows
	// existed.
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM scheduler_job WHERE kind='periodic'`); got != 10 {
		t.Errorf("canonical periodic rows = %d, want 10", got)
	}
}

// ---------------------------------------------------------------------------
// backup restore
// ---------------------------------------------------------------------------

func TestMaintenanceBackupRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)

	// Create a database, take a compressed backup through the real service
	// path, then "stop the service" (close the store).
	st := maintOpenStore(t, cfg)
	maintInsertKnowledge(t, st, "k-original")
	svc, err := service.New(ctx, st, cfg)
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	backupPath, err := svc.RunBackup(ctx, "test")
	if err != nil {
		t.Fatalf("RunBackup: %v", err)
	}
	if !strings.HasSuffix(backupPath, ".db.gz") {
		t.Fatalf("RunBackup path = %q, want .db.gz", backupPath)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store after backup: %v", err)
	}

	// Mutate the live DB after the backup; restore must bring back the snapshot.
	st = maintOpenStore(t, cfg)
	maintInsertKnowledge(t, st, "k-after-backup")
	if err := st.Close(); err != nil {
		t.Fatalf("close store after mutation: %v", err)
	}

	out, errOut, err := maintRun(t, &cfg, "backup", "restore", backupPath)
	if err != nil {
		t.Fatalf("backup restore: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	for _, want := range []string{
		"backup restored: " + backupPath,
		"pre-restore copy: ",
		"sean maintenance index rebuild",
		"--reembed",
		"Start SEAN",
		"reconcile",
		"maintenance_restore recorded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("restore output missing %q:\n%s", want, out)
		}
	}
	preRE := regexp.MustCompile(`pre-restore copy: (\S+)`)
	pm := preRE.FindStringSubmatch(out)
	if len(pm) != 2 {
		t.Fatalf("could not parse pre-restore path from output:\n%s", out)
	}
	prePath := pm[1]
	if _, err := os.Stat(prePath); err != nil {
		t.Fatalf("pre-restore copy %s not found: %v", prePath, err)
	}
	if !strings.HasPrefix(filepath.Base(prePath), "sean.db.pre-restore-") {
		t.Errorf("pre-restore path = %s, want a sean.db.pre-restore-* anchor", prePath)
	}

	// The restored DB must contain the snapshot state and the audit event.
	st = maintOpenStore(t, cfg)
	defer st.Close()
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge WHERE id='k-original'`); got != 1 {
		t.Errorf("restored DB missing k-original (count=%d)", got)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge WHERE id='k-after-backup'`); got != 0 {
		t.Errorf("restored DB still contains post-backup row k-after-backup")
	}
	audits := maintAuditRows(t, st, "maintenance_restore")
	if len(audits) != 1 {
		t.Fatalf("maintenance_restore audits = %d, want 1", len(audits))
	}
	a := audits[0]
	if a.actor != maintenanceActor || a.actorType != "system" {
		t.Errorf("restore audit actor = %q/%q", a.actor, a.actorType)
	}
	for _, want := range []string{"backup_path=" + backupPath, "pre_restore_path=" + prePath, "backend=sqlite"} {
		if !strings.Contains(a.detail, want) {
			t.Errorf("restore audit detail missing %q: %s", want, a.detail)
		}
	}
	// The backup archive itself must remain in place.
	if _, err := os.Stat(backupPath); err != nil {
		t.Errorf("backup archive disappeared after restore: %v", err)
	}

	// Restoring a missing file fails without touching the current database.
	out2, _, err := maintRun(t, &cfg, "backup", "restore", filepath.Join(dir, "does-not-exist.db.gz"))
	if err == nil {
		t.Fatalf("restore of a missing file unexpectedly succeeded:\n%s", out2)
	}
	if !strings.Contains(err.Error(), "maintenance backup restore") {
		t.Errorf("missing-file restore error = %q", err)
	}
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge WHERE id='k-original'`); got != 1 {
		t.Errorf("failed restore modified the database: k-original count=%d", got)
	}
}

// ---------------------------------------------------------------------------
// legacy cleanup
// ---------------------------------------------------------------------------

type maintLegacyFixture struct {
	t                 *testing.T
	dir               string
	cfg               config.Config
	legacyDirs        []string
	legacyFiles       []string
	unknown           []string
	symlinkTargetDir  string
	symlinkTargetFile string
	symlinkDirLink    string
	symlinkFileLink   string
	symlinksCreated   bool
}

func maintWriteSizedFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("z"), size), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func newMaintLegacyFixture(t *testing.T) *maintLegacyFixture {
	t.Helper()
	dir := t.TempDir()
	f := &maintLegacyFixture{t: t, dir: dir, cfg: maintTestConfig(t, dir)}
	ctx := context.Background()

	// Seed a valid SQLite database (needed for the backup_last_success_at check).
	st, err := store.Open(ctx, f.cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO knowledge(id,node_id,title,acl_policy_id,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		"k-legacy", "node-k-legacy", "legacy", "acl-default", "active", time.Now().UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		_ = st.Close()
		t.Fatalf("insert knowledge: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	// Whitelisted legacy artifacts: 120 + 60 + 30 + 40 = 250 bytes.
	f.legacyDirs = []string{"pre-v1", "lancedb.old.20260101"}
	f.legacyFiles = []string{"sean.exe.before-20261230", "sean.db.before-embedding-switch"}
	maintWriteSizedFile(t, filepath.Join(dir, "pre-v1", "data.bin"), 120)
	maintWriteSizedFile(t, filepath.Join(dir, "lancedb.old.20260101", "data.bin"), 60)
	maintWriteSizedFile(t, filepath.Join(dir, "sean.exe.before-20261230"), 30)
	maintWriteSizedFile(t, filepath.Join(dir, "sean.db.before-embedding-switch"), 40)

	// Entries that must never be touched by this command.
	f.unknown = []string{
		"lancedb.pre-rebuild-20261231",
		"other-dir",
		"sean.db.pre-restore-20261231",
		"notes.txt",
	}
	maintWriteSizedFile(t, filepath.Join(dir, "lancedb.pre-rebuild-20261231", "data.bin"), 25)
	maintWriteSizedFile(t, filepath.Join(dir, "other-dir", "file.txt"), 10)
	maintWriteSizedFile(t, filepath.Join(dir, "sean.db.pre-restore-20261231"), 10)
	maintWriteSizedFile(t, filepath.Join(dir, "notes.txt"), 10)

	// Symlinks whose names match the whitelist must be skipped (Lstat), so
	// neither the link nor its target is touched.
	f.symlinkTargetDir = t.TempDir()
	f.symlinkTargetFile = filepath.Join(t.TempDir(), "target.bin")
	maintWriteSizedFile(t, filepath.Join(f.symlinkTargetDir, "keep.txt"), 12)
	maintWriteSizedFile(t, f.symlinkTargetFile, 14)
	f.symlinkDirLink = filepath.Join(dir, "pre-v-link")
	f.symlinkFileLink = filepath.Join(dir, "sean.exe.before-link")
	dirErr := os.Symlink(f.symlinkTargetDir, f.symlinkDirLink)
	fileErr := os.Symlink(f.symlinkTargetFile, f.symlinkFileLink)
	f.symlinksCreated = dirErr == nil && fileErr == nil
	if !f.symlinksCreated {
		t.Logf("symlink creation not available (dir err=%v, file err=%v); symlink assertions skipped", dirErr, fileErr)
	}
	return f
}

func (f *maintLegacyFixture) legacyPaths() []string {
	out := make([]string, 0, len(f.legacyDirs)+len(f.legacyFiles))
	for _, d := range f.legacyDirs {
		out = append(out, filepath.Join(f.dir, d))
	}
	for _, name := range f.legacyFiles {
		out = append(out, filepath.Join(f.dir, name))
	}
	return out
}

func (f *maintLegacyFixture) assertLegacyPresent(t *testing.T) {
	t.Helper()
	for _, p := range f.legacyPaths() {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("legacy artifact %s missing: %v", p, err)
		}
	}
}

func (f *maintLegacyFixture) assertLegacyGone(t *testing.T) {
	t.Helper()
	for _, p := range f.legacyPaths() {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("legacy artifact %s still present (err=%v)", p, err)
		}
	}
}

func (f *maintLegacyFixture) assertUntouched(t *testing.T) {
	t.Helper()
	for _, rel := range f.unknown {
		if _, err := os.Lstat(filepath.Join(f.dir, rel)); err != nil {
			t.Errorf("non-whitelisted entry %s was removed: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "lancedb.pre-rebuild-20261231", "data.bin")); err != nil {
		t.Errorf("lancedb.pre-rebuild-* content was touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.symlinkTargetDir, "keep.txt")); err != nil {
		t.Errorf("symlink target directory content was removed: %v", err)
	}
	if _, err := os.Stat(f.symlinkTargetFile); err != nil {
		t.Errorf("symlink target file was removed: %v", err)
	}
	if f.symlinksCreated {
		if _, err := os.Lstat(f.symlinkDirLink); err != nil {
			t.Errorf("whitelisted-name symlink %s was removed: %v", f.symlinkDirLink, err)
		}
		if _, err := os.Lstat(f.symlinkFileLink); err != nil {
			t.Errorf("whitelisted-name symlink %s was removed: %v", f.symlinkFileLink, err)
		}
	}
}

// createBackup writes a real gzip backup through the store and optionally
// stamps backup_last_success_at and the file mtime. Zero times leave the
// setting/mtime untouched.
func (f *maintLegacyFixture) createBackup(name string, modTime, settingTime time.Time) string {
	f.t.Helper()
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(f.dir, "backups"), 0o755); err != nil {
		f.t.Fatalf("mkdir backups: %v", err)
	}
	path := filepath.Join(f.dir, "backups", name)
	st, err := store.Open(ctx, f.cfg)
	if err != nil {
		f.t.Fatalf("open store for backup: %v", err)
	}
	if _, err := st.BackupSQLiteGzip(ctx, path); err != nil {
		_ = st.Close()
		f.t.Fatalf("BackupSQLiteGzip: %v", err)
	}
	if !settingTime.IsZero() {
		if err := st.SetSetting(ctx, maintenanceBackupLastSuccessKey, settingTime.UTC().Format(time.RFC3339Nano)); err != nil {
			_ = st.Close()
			f.t.Fatalf("set %s: %v", maintenanceBackupLastSuccessKey, err)
		}
	}
	if err := st.Close(); err != nil {
		f.t.Fatalf("close store after backup: %v", err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			f.t.Fatalf("chtimes backup: %v", err)
		}
	}
	return path
}

func (f *maintLegacyFixture) backupName(offset time.Duration) string {
	return "sean-" + time.Now().UTC().Add(offset).Format(maintBackupLayout) + ".db.gz"
}

func TestMaintenanceLegacyDryRunAndDelete(t *testing.T) {
	f := newMaintLegacyFixture(t)

	// No backup at all: even dry-run refuses and deletes nothing.
	out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
	if err == nil {
		t.Fatalf("legacy --dry-run without a backup unexpectedly succeeded:\n%s", out)
	}
	for _, want := range []string{"backup check: FAILED", "does not exist", "legacy cleanup refused"} {
		if !strings.Contains(out, want) {
			t.Errorf("no-backup output missing %q:\n%s", want, out)
		}
	}
	f.assertLegacyPresent(t)
	f.assertUntouched(t)

	// A fresh, verified backup unlocks the command.
	now := time.Now().UTC()
	backupPath := f.createBackup(f.backupName(-time.Minute), now.Add(-30*time.Minute), now)

	out, errOut, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
	if err != nil {
		t.Fatalf("legacy --dry-run: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	for _, want := range []string{
		"backup check: newest managed backup " + backupPath,
		"gzip=true",
		"sqlite quick_check=ok",
		"backup check: freshness passed",
		"settings check: " + maintenanceBackupLastSuccessKey,
		"backup check: OK (" + backupPath + ")",
		"would delete: " + filepath.Join(f.dir, "pre-v1") + " (dir, 120 bytes)",
		"would delete: " + filepath.Join(f.dir, "lancedb.old.20260101") + " (dir, 60 bytes)",
		"would delete: " + filepath.Join(f.dir, "sean.exe.before-20261230") + " (file, 30 bytes)",
		"would delete: " + filepath.Join(f.dir, "sean.db.before-embedding-switch") + " (file, 40 bytes)",
		"4 legacy artifact(s), 250 bytes would be deleted",
		"dry-run: nothing deleted",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{
		filepath.Join(f.dir, "lancedb.pre-rebuild-20261231"),
		filepath.Join(f.dir, "sean.db.pre-restore-20261231"),
		filepath.Join(f.dir, "notes.txt"),
		filepath.Join(f.dir, "other-dir"),
		f.symlinkDirLink,
		f.symlinkFileLink,
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("dry-run output lists non-whitelisted entry %q:\n%s", forbidden, out)
		}
	}
	f.assertLegacyPresent(t)
	f.assertUntouched(t)

	// Dry-run writes no audit event.
	st := maintOpenStore(t, f.cfg)
	if got := len(maintAuditRows(t, st, "legacy_cleanup")); got != 0 {
		t.Errorf("legacy_cleanup audits after dry-run = %d, want 0", got)
	}
	_ = st.Close()

	// --yes deletes exactly the whitelisted entries and audits the result.
	out, errOut, err = maintRun(t, &f.cfg, "legacy", "--yes")
	if err != nil {
		t.Fatalf("legacy --yes: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	for _, want := range []string{
		"deleted: " + filepath.Join(f.dir, "pre-v1") + " (dir, 120 bytes)",
		"deleted: " + filepath.Join(f.dir, "sean.db.before-embedding-switch") + " (file, 40 bytes)",
		"deleted 4 legacy artifact(s), 250 bytes",
		"legacy_cleanup recorded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("--yes output missing %q:\n%s", want, out)
		}
	}
	f.assertLegacyGone(t)
	f.assertUntouched(t)

	st = maintOpenStore(t, f.cfg)
	defer st.Close()
	audits := maintAuditRows(t, st, "legacy_cleanup")
	if len(audits) != 1 {
		t.Fatalf("legacy_cleanup audits = %d, want 1", len(audits))
	}
	a := audits[0]
	if a.actor != maintenanceActor || a.actorType != "system" {
		t.Errorf("legacy_cleanup actor = %q/%q", a.actor, a.actorType)
	}
	for _, want := range []string{
		"deleted_count=4",
		"deleted_bytes=250",
		"deleted_paths=",
		filepath.Join(f.dir, "pre-v1"),
		filepath.Join(f.dir, "lancedb.old.20260101"),
		filepath.Join(f.dir, "sean.exe.before-20261230"),
		filepath.Join(f.dir, "sean.db.before-embedding-switch"),
	} {
		if !strings.Contains(a.detail, want) {
			t.Errorf("legacy_cleanup detail missing %q: %s", want, a.detail)
		}
	}
	// The legacy command must not have touched the database data itself.
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge WHERE id='k-legacy'`); got != 1 {
		t.Errorf("legacy cleanup removed database data")
	}
}

func TestMaintenanceLegacyRejectsUnqualifiedBackups(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("empty backups directory", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		if err := os.MkdirAll(filepath.Join(f.dir, "backups"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err == nil {
			t.Fatalf("expected refusal with empty backups dir:\n%s", out)
		}
		for _, want := range []string{"backup check: FAILED", "no managed backup", "legacy cleanup refused"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		f.assertLegacyPresent(t)
	})

	t.Run("corrupt newest gzip", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		// Older valid backup plus a newer corrupt archive: the newest must be
		// the one that verifies, so a corrupt newest refuses.
		f.createBackup("sean-"+now.Add(-2*time.Minute).Format(maintBackupLayout)+".db.gz", now.Add(-time.Hour), now)
		badPath := filepath.Join(f.dir, "backups", "sean-"+now.Add(-time.Minute).Format(maintBackupLayout)+".db.gz")
		if err := os.WriteFile(badPath, []byte("this is definitely not gzip"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err == nil {
			t.Fatalf("expected refusal with corrupt newest backup:\n%s", out)
		}
		for _, want := range []string{"newest managed backup " + badPath, "archive verification passed", "backup check: FAILED"} {
			if want == "archive verification passed" {
				if strings.Contains(out, want) {
					t.Errorf("corrupt backup reported as verified:\n%s", out)
				}
				continue
			}
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		f.assertLegacyPresent(t)
	})

	t.Run("truncated gzip crc", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		path := f.createBackup(f.backupName(-time.Minute), now.Add(-time.Minute), now)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) < 16 {
			t.Fatalf("backup unexpectedly small: %d", len(data))
		}
		if err := os.WriteFile(path, data[:len(data)-6], 0o644); err != nil {
			t.Fatal(err)
		}
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err == nil {
			t.Fatalf("expected refusal with truncated gzip backup:\n%s", out)
		}
		if !strings.Contains(out, "backup check: FAILED") || !strings.Contains(out, "archive verification") && !strings.Contains(out, "gzip") {
			t.Errorf("truncated-gzip output not diagnostic:\n%s", out)
		}
		f.assertLegacyPresent(t)
	})

	t.Run("gzip payload is not sqlite", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		if err := os.MkdirAll(filepath.Join(f.dir, "backups"), 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write([]byte("this gzip payload is not a sqlite database")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(f.dir, "backups", f.backupName(-time.Minute))
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		// Make the setting look fresh so only the archive fails.
		st := maintOpenStore(t, f.cfg)
		if err := st.SetSetting(ctx, maintenanceBackupLastSuccessKey, now.Format(time.RFC3339Nano)); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		_ = st.Close()
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err == nil {
			t.Fatalf("expected refusal when gzip payload is not sqlite:\n%s", out)
		}
		if !strings.Contains(out, "backup check: FAILED") || !strings.Contains(out, "quick_check") {
			t.Errorf("non-sqlite payload output not diagnostic:\n%s", out)
		}
		f.assertLegacyPresent(t)
	})

	t.Run("backup older than 48h", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		old := now.Add(-72 * time.Hour)
		f.createBackup(f.backupName(-time.Minute), old, now)
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err == nil {
			t.Fatalf("expected refusal with 72h-old backup:\n%s", out)
		}
		for _, want := range []string{"backup check: FAILED", "older than 48h"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		f.assertLegacyPresent(t)
	})

	t.Run("stale backup_last_success_at", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		f.createBackup(f.backupName(-time.Minute), now.Add(-time.Minute), now.Add(-72*time.Hour))
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err == nil {
			t.Fatalf("expected refusal with stale backup_last_success_at:\n%s", out)
		}
		for _, want := range []string{"backup check: FAILED", maintenanceBackupLastSuccessKey, "older than 48h"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		f.assertLegacyPresent(t)
	})

	t.Run("missing backup_last_success_at", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		f.createBackup(f.backupName(-time.Minute), now.Add(-time.Minute), time.Time{})
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err == nil {
			t.Fatalf("expected refusal with missing backup_last_success_at:\n%s", out)
		}
		if !strings.Contains(out, maintenanceBackupLastSuccessKey+" is missing") {
			t.Errorf("output missing missing-setting diagnostic:\n%s", out)
		}
		f.assertLegacyPresent(t)
	})

	t.Run("unreadable database falls back to file checks", func(t *testing.T) {
		f := newMaintLegacyFixture(t)
		f.createBackup(f.backupName(-time.Minute), now.Add(-time.Minute), now)
		// Corrupt the live database after the backup: the settings check must be
		// skipped and the verified backup file alone decides.
		if err := os.WriteFile(f.cfg.SQLitePath, []byte("this is not a sqlite database"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, _, err := maintRun(t, &f.cfg, "legacy", "--dry-run")
		if err != nil {
			t.Fatalf("legacy dry-run with unreadable DB: %v\nout=%s", err, out)
		}
		for _, want := range []string{"settings check: skipped", "backup check: OK", "would delete:"} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%s", want, out)
			}
		}
		f.assertLegacyPresent(t)
	})
}

// ---------------------------------------------------------------------------
// index rebuild
// ---------------------------------------------------------------------------

// maintTestEmbedder wraps a real embedder and can fail a chosen call. The
// onCall hook runs at the start of every Embed call (including preflight).
type maintTestEmbedder struct {
	inner  embedding.Embedder
	calls  int
	failAt int
	onCall func(call int)
}

func (e *maintTestEmbedder) Embed(text string) []float64 {
	e.calls++
	if e.onCall != nil {
		e.onCall(e.calls)
	}
	if e.failAt > 0 && e.calls == e.failAt {
		return nil
	}
	return e.inner.Embed(text)
}

func (e *maintTestEmbedder) Dimensions() int { return e.inner.Dimensions() }

// maintStaticEmbedder always returns a fixed vector (used for dimension
// mismatch preflight checks).
type maintStaticEmbedder struct {
	vec   []float64
	calls int
}

func (e *maintStaticEmbedder) Embed(string) []float64 {
	e.calls++
	return e.vec
}
func (e *maintStaticEmbedder) Dimensions() int { return len(e.vec) }

func maintInsertIndexState(t *testing.T, st *store.Store, knowledgeID, model string, dim int) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := st.DB.ExecContext(context.Background(),
		`INSERT INTO knowledge_index_state(knowledge_id,dirty,revision,indexed_fingerprint,embedding_model,embedding_dim,indexed_at,last_error,attempts,next_retry_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		knowledgeID, 1, 1, "fp-"+knowledgeID, model, dim, nil, "", 0, nil, now); err != nil {
		t.Fatalf("insert knowledge_index_state %s: %v", knowledgeID, err)
	}
}

const maintOldIndexMetaJSON = `{"embedding_model":"old-model","embedding_dim":4,"schema_version":5,"built_at":"2026-01-01T00:00:00Z","last_rebuild_at":"2026-01-01T00:00:00Z"}`

func maintCreateLanceDir(t *testing.T, path, marker string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(filepath.Join(path, "marker.txt"), []byte(marker), 0o644); err != nil {
		t.Fatalf("write lancedb marker: %v", err)
	}
}

func maintDirsWithPrefix(t *testing.T, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

type maintChunkRow struct {
	content string
	model   string
	dim     int
	emb     []byte
}

func maintReadLiveChunk(t *testing.T, st *store.Store, id string) maintChunkRow {
	t.Helper()
	var r maintChunkRow
	var emb []byte
	if err := st.DB.QueryRowContext(context.Background(), `SELECT content, embedding_model, embedding_dim, embedding FROM knowledge_chunk WHERE id=?`, id).Scan(&r.content, &r.model, &r.dim, &emb); err != nil {
		t.Fatalf("read live chunk %s: %v", id, err)
	}
	r.emb = emb
	return r
}

func maintReadVersionChunk(t *testing.T, st *store.Store, knowledgeID string, version, idx int) maintChunkRow {
	t.Helper()
	var r maintChunkRow
	var emb []byte
	if err := st.DB.QueryRowContext(context.Background(), `SELECT content, embedding_model, embedding_dim, embedding FROM knowledge_version_chunk WHERE knowledge_id=? AND version=? AND chunk_index=?`, knowledgeID, version, idx).Scan(&r.content, &r.model, &r.dim, &emb); err != nil {
		t.Fatalf("read version chunk %s v%d[%d]: %v", knowledgeID, version, idx, err)
	}
	r.emb = emb
	return r
}

func maintAssertChunkEmbedded(t *testing.T, label, content, model string, dim int, got maintChunkRow) {
	t.Helper()
	if got.model != model || got.dim != dim {
		t.Errorf("%s model/dim = %s/%d, want %s/%d", label, got.model, got.dim, model, dim)
	}
	want := maintHashEmbeddingBytes(t, dim, content)
	if !bytes.Equal(got.emb, want) {
		t.Errorf("%s embedding bytes were not recomputed from content (len got=%d want=%d)", label, len(got.emb), len(want))
	}
}

func maintAssertChunkUnchanged(t *testing.T, label string, want maintChunkRow, got maintChunkRow) {
	t.Helper()
	if got.model != want.model || got.dim != want.dim || !bytes.Equal(got.emb, want.emb) {
		t.Errorf("%s changed unexpectedly: model/dim %s/%d -> %s/%d, emb equal=%t", label, want.model, want.dim, got.model, got.dim, bytes.Equal(want.emb, got.emb))
	}
}

// decodeMaintProgress unmarshals an embedding_rebuild_progress value.
func decodeMaintProgress(t *testing.T, raw string) maintenanceRebuildProgress {
	t.Helper()
	var p maintenanceRebuildProgress
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatalf("parse embedding_rebuild_progress %q: %v", raw, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, p.StartedAt); err != nil {
		t.Errorf("progress started_at %q is not RFC3339Nano: %v", p.StartedAt, err)
	}
	return p
}

func decodeMaintMeta(t *testing.T, raw string) maintenanceIndexMeta {
	t.Helper()
	var m maintenanceIndexMeta
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("parse index_meta %q: %v", raw, err)
	}
	return m
}

func TestMaintenanceIndexRebuildRefusesMismatchWithoutReembed(t *testing.T) {
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	cfg.EmbeddingModel = "hash-v2"
	cfg.EmbeddingDim = 8
	st := maintOpenStore(t, cfg)
	maintInsertKnowledge(t, st, "k1")
	maintInsertLiveChunk(t, st, "l1", "k1", 0, "needs reembedding", "old-model", 4, []byte{1, 2, 3, 4})
	maintInsertIndexState(t, st, "k1", "old-model", 4)
	maintSetSetting(t, st, maintenanceBaselineSetting, "1")
	maintSetSetting(t, st, maintenanceIndexMetaSetting, maintOldIndexMetaJSON)
	maintSetSetting(t, st, maintenanceEmbeddingStatusSetting, "ok")
	maintSetSetting(t, st, maintenanceEmbeddingNeedSetting, "false")
	maintSetSetting(t, st, maintenanceEmbeddingProgSetting, "old-progress")
	maintSetSetting(t, st, maintenanceEmbeddingErrSetting, "old-error")
	maintCreateLanceDir(t, cfg.LanceDBPath, "marker-refuse")
	before := maintReadLiveChunk(t, st, "l1")
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	out, _, err := maintRun(t, &cfg, "index", "rebuild")
	if err == nil {
		t.Fatalf("index rebuild without --reembed accepted mismatched chunks:\n%s", out)
	}
	if !strings.Contains(err.Error(), "--reembed") {
		t.Errorf("error = %q, want a --reembed hint", err)
	}
	if !strings.Contains(err.Error(), "1 live chunk(s) and 0 version snapshot chunk(s)") {
		t.Errorf("error = %q, want chunk counts", err)
	}
	if strings.Contains(out, "Start SEAN") {
		t.Errorf("refused rebuild still printed the start-SEAN instruction:\n%s", out)
	}

	// Nothing may have changed.
	if fi, statErr := os.Stat(cfg.LanceDBPath); statErr != nil || !fi.IsDir() {
		t.Fatalf("lancedb directory was moved after refusal: err=%v", statErr)
	}
	if pre := maintDirsWithPrefix(t, dir, "lancedb.pre-rebuild-"); len(pre) != 0 {
		t.Errorf("pre-rebuild directories created after refusal: %v", pre)
	}
	st = maintOpenStore(t, cfg)
	defer st.Close()
	maintAssertChunkUnchanged(t, "live chunk l1", before, maintReadLiveChunk(t, st, "l1"))
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge_index_state`); got != 1 {
		t.Errorf("knowledge_index_state rows after refusal = %d, want 1", got)
	}
	if raw, ok := maintSetting(t, st, maintenanceBaselineSetting); !ok || raw != "1" {
		t.Errorf("baseline marker after refusal = %q (present=%t), want 1", raw, ok)
	}
	if got, _ := maintSetting(t, st, maintenanceIndexMetaSetting); got != maintOldIndexMetaJSON {
		t.Errorf("index_meta changed after refusal:\n got %s\nwant %s", got, maintOldIndexMetaJSON)
	}
	for key, want := range map[string]string{
		maintenanceEmbeddingStatusSetting: "ok",
		maintenanceEmbeddingNeedSetting:   "false",
		maintenanceEmbeddingProgSetting:   "old-progress",
		maintenanceEmbeddingErrSetting:    "old-error",
	} {
		if got, _ := maintSetting(t, st, key); got != want {
			t.Errorf("setting %s after refusal = %q, want %q", key, got, want)
		}
	}
	if got := len(maintAuditRows(t, st, "embedding_rebuild_started")); got != 0 {
		t.Errorf("embedding_rebuild_started audits after refusal = %d, want 0", got)
	}
	if got := len(maintAuditRows(t, st, "embedding_rebuild_failed")); got != 0 {
		t.Errorf("embedding_rebuild_failed audits after refusal = %d, want 0", got)
	}
}

func TestMaintenanceIndexRebuildPreflightFailures(t *testing.T) {
	seed := func(t *testing.T, apiBase string) (*maintIndexFixture, *store.Store) {
		t.Helper()
		f := newMaintIndexFixture(t, apiBase)
		st := maintOpenStore(t, f.cfg)
		maintInsertKnowledge(t, st, "k1")
		maintInsertLiveChunk(t, st, "l1", "k1", 0, "old chunk", "old-model", 4, []byte{1, 2, 3, 4})
		maintInsertIndexState(t, st, "k1", "old-model", 4)
		maintSetSetting(t, st, maintenanceBaselineSetting, "1")
		maintSetSetting(t, st, maintenanceIndexMetaSetting, maintOldIndexMetaJSON)
		maintSetSetting(t, st, maintenanceEmbeddingStatusSetting, "ok")
		maintSetSetting(t, st, maintenanceEmbeddingNeedSetting, "false")
		maintSetSetting(t, st, maintenanceEmbeddingProgSetting, "old-progress")
		maintSetSetting(t, st, maintenanceEmbeddingErrSetting, "old-error")
		maintSetSetting(t, st, "embedding_rebuild_last_success_at", "old-success")
		return f, st
	}
	assertUntouched := func(t *testing.T, f *maintIndexFixture, before maintChunkRow) {
		t.Helper()
		if _, err := os.Stat(f.cfg.LanceDBPath); err != nil {
			t.Errorf("lancedb directory moved after preflight failure: %v", err)
		}
		if pre := maintDirsWithPrefix(t, f.dir, "lancedb.pre-rebuild-"); len(pre) != 0 {
			t.Errorf("pre-rebuild directories created after preflight failure: %v", pre)
		}
		st := maintOpenStore(t, f.cfg)
		defer st.Close()
		maintAssertChunkUnchanged(t, "live chunk l1", before, maintReadLiveChunk(t, st, "l1"))
		if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge_index_state`); got != 1 {
			t.Errorf("knowledge_index_state rows = %d, want 1", got)
		}
		if got, _ := maintSetting(t, st, maintenanceBaselineSetting); got != "1" {
			t.Errorf("baseline marker = %q, want 1", got)
		}
		if got, _ := maintSetting(t, st, maintenanceIndexMetaSetting); got != maintOldIndexMetaJSON {
			t.Errorf("index_meta changed: %s", got)
		}
		for key, want := range map[string]string{
			maintenanceEmbeddingStatusSetting: "ok",
			maintenanceEmbeddingNeedSetting:   "false",
			maintenanceEmbeddingProgSetting:   "old-progress",
			maintenanceEmbeddingErrSetting:    "old-error",
		} {
			if got, _ := maintSetting(t, st, key); got != want {
				t.Errorf("setting %s = %q, want %q", key, got, want)
			}
		}
		if got, _ := maintSetting(t, st, "embedding_rebuild_last_success_at"); got != "old-success" {
			t.Errorf("embedding_rebuild_last_success_at = %q, want old-success", got)
		}
		if got := len(maintAuditRows(t, st, "embedding_rebuild_started")); got != 0 {
			t.Errorf("embedding_rebuild_started audits = %d, want 0", got)
		}
		if got := len(maintAuditRows(t, st, "embedding_rebuild_failed")); got != 0 {
			t.Errorf("embedding_rebuild_failed audits = %d, want 0", got)
		}
	}

	t.Run("provider unavailable", func(t *testing.T) {
		f, st := seed(t, "http://"+maintClosedAddr(t))
		before := maintReadLiveChunk(t, st, "l1")
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		out, _, err := maintRun(t, &f.cfg, "index", "rebuild", "--reembed")
		if err == nil {
			t.Fatalf("rebuild with unavailable provider unexpectedly succeeded:\n%s", out)
		}
		if !strings.Contains(err.Error(), "preflight failed") || !strings.Contains(err.Error(), "no vector") {
			t.Errorf("error = %q, want preflight/no-vector diagnostic", err)
		}
		if strings.Contains(out, "Start SEAN") {
			t.Errorf("failed preflight printed start-SEAN instruction:\n%s", out)
		}
		assertUntouched(t, f, before)
	})

	t.Run("provider returns wrong dimension", func(t *testing.T) {
		f, st := seed(t, "")
		before := maintReadLiveChunk(t, st, "l1")
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		bad := &maintStaticEmbedder{vec: []float64{1, 2, 3, 4}}
		deps := maintenanceDeps{newEmbedder: func(config.Config) (embedding.Embedder, error) { return bad, nil }}
		out, _, err := maintRunDeps(t, &f.cfg, deps, "index", "rebuild", "--reembed")
		if err == nil {
			t.Fatalf("rebuild with wrong-dimension provider unexpectedly succeeded:\n%s", out)
		}
		if !strings.Contains(err.Error(), "dimension 4") || !strings.Contains(err.Error(), "embedding dimension is 8") {
			t.Errorf("error = %q, want dimension mismatch diagnostic", err)
		}
		if bad.calls != 1 {
			t.Errorf("preflight embed calls = %d, want 1", bad.calls)
		}
		assertUntouched(t, f, before)
	})
}

type maintIndexFixture struct {
	dir string
	cfg config.Config
}

func newMaintIndexFixture(t *testing.T, apiBase string) *maintIndexFixture {
	t.Helper()
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	cfg.EmbeddingModel = "hash-v2"
	cfg.EmbeddingDim = 8
	cfg.EmbeddingAPIURL = apiBase
	maintCreateLanceDir(t, cfg.LanceDBPath, "marker")
	return &maintIndexFixture{dir: dir, cfg: cfg}
}

func TestMaintenanceIndexRebuildReembedSuccess(t *testing.T) {
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	cfg.EmbeddingModel = "hash-v2"
	cfg.EmbeddingDim = 8
	st := maintOpenStore(t, cfg)
	maintInsertKnowledge(t, st, "k1")
	maintInsertKnowledge(t, st, "k2")

	// Three live rows need re-embedding; l4 already matches and must be skipped.
	maintInsertLiveChunk(t, st, "l1", "k1", 0, "alpha content", "old-model", 4, []byte{1, 2, 3, 4})
	maintInsertLiveChunk(t, st, "l2", "k1", 1, "beta content", "old-model", 4, []byte{5, 6, 7, 8})
	maintInsertLiveChunk(t, st, "l3", "k2", 0, "gamma content", "", 0, nil)
	sentinel := make([]byte, 8*4) // all-zero float32 vector, target model/dim
	maintInsertLiveChunk(t, st, "l4", "k2", 1, "delta already target", "hash-v2", 8, sentinel)
	// Two version snapshot rows need re-embedding; v3 already matches.
	maintInsertVersionChunk(t, st, "k1", 1, 0, "l1", "alpha version", "old-model", 4, []byte{9, 9, 9, 9})
	maintInsertVersionChunk(t, st, "k2", 1, 1, "l3", "gamma version", "old-model", 4, nil)
	maintInsertVersionChunk(t, st, "k2", 2, 1, "l4", "delta version", "hash-v2", 8, append([]byte(nil), sentinel...))

	maintInsertIndexState(t, st, "k1", "old-model", 4)
	maintInsertIndexState(t, st, "k2", "old-model", 4)
	maintSetSetting(t, st, maintenanceBaselineSetting, "1")
	maintSetSetting(t, st, maintenanceIndexMetaSetting, maintOldIndexMetaJSON)
	maintSetSetting(t, st, maintenanceEmbeddingStatusSetting, "rebuild_required")
	maintSetSetting(t, st, maintenanceEmbeddingNeedSetting, "true")
	maintSetSetting(t, st, maintenanceEmbeddingErrSetting, "old error")
	maintSetSetting(t, st, maintenanceEmbeddingProgSetting, "old-progress")
	maintSetSetting(t, st, "embedding_rebuild_last_success_at", "old-success")
	maintCreateLanceDir(t, cfg.LanceDBPath, "marker-reembed")
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	// Observe embedding_rebuild_progress at the start of every embed call to
	// prove progress is committed after each batch (batch size 2).
	base := embedding.NewHashEmbedder(8)
	seen := map[int]maintenanceRebuildProgress{}
	rawSeen := map[int]string{}
	wrapper := &maintTestEmbedder{inner: base, onCall: func(n int) {
		raw, ok := maintQuerySettingDirect(t, cfg.SQLitePath, maintenanceEmbeddingProgSetting)
		if !ok {
			t.Fatalf("embedding_rebuild_progress missing at embed call %d", n)
		}
		rawSeen[n] = raw
		if n == 1 {
			return // preflight runs before the initial progress write
		}
		var p maintenanceRebuildProgress
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatalf("progress JSON at embed call %d: %v (%s)", n, err, raw)
		}
		seen[n] = p
	}}
	deps := maintenanceDeps{newEmbedder: func(config.Config) (embedding.Embedder, error) { return wrapper, nil }}
	out, errOut, err := maintRunDeps(t, &cfg, deps, "index", "rebuild", "--reembed", "--batch-size", "2")
	if err != nil {
		t.Fatalf("index rebuild --reembed: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	if wrapper.calls != 6 {
		t.Fatalf("embed calls = %d, want 6 (1 preflight + 3 live + 2 version)", wrapper.calls)
	}
	if rawSeen[1] != "old-progress" {
		t.Errorf("progress before initial write = %q, want old-progress (preflight must precede state writes)", rawSeen[1])
	}
	if p := seen[4]; p.Phase != "db" || p.Done != 2 || p.Total != 5 || p.Error != "" {
		t.Errorf("progress at embed call 4 = %+v, want phase=db done=2 total=5", p)
	}
	if p := seen[5]; p.Phase != "db" || p.Done != 3 || p.Total != 5 || p.Error != "" {
		t.Errorf("progress at embed call 5 = %+v, want phase=db done=3 total=5 (after live batch 2)", p)
	}

	for _, want := range []string{
		"index rebuild: mode=reembed target_model=hash-v2 target_dim=8 batch_size=2",
		"preflight: embedding provider available, dimension=8",
		"3 live + 2 version snapshot chunk(s) to re-embed",
		"lancedb: renamed " + cfg.LanceDBPath,
		"index state: cleared 2 knowledge_index_state row(s); baseline marker removed",
		"embedding_status=rebuilding",
		"embedding_rebuild_started recorded",
		"Start SEAN now: reconcile will complete the LanceDB baseline and set embedding_status to ok.",
		"请启动 SEAN，reconcile 将完成基线并把状态置为 ok。",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rebuild output missing %q:\n%s", want, out)
		}
	}

	// LanceDB directory was atomically renamed with all content preserved.
	if _, err := os.Stat(cfg.LanceDBPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("original lancedb path still exists after rebuild (err=%v)", err)
	}
	preDirs := maintDirsWithPrefix(t, dir, "lancedb.pre-rebuild-")
	if len(preDirs) != 1 {
		t.Fatalf("lancedb.pre-rebuild-* directories = %v, want exactly 1", preDirs)
	}
	renamed := preDirs[0]
	if marker, err := os.ReadFile(filepath.Join(renamed, "marker.txt")); err != nil || string(marker) != "marker-reembed" {
		t.Errorf("renamed lancedb directory content lost: marker=%q err=%v", marker, err)
	}

	st = maintOpenStore(t, cfg)
	defer st.Close()
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge_index_state`); got != 0 {
		t.Errorf("knowledge_index_state rows = %d, want 0", got)
	}
	if raw, ok := maintSetting(t, st, maintenanceBaselineSetting); ok {
		t.Errorf("baseline marker still present after rebuild: %q", raw)
	}
	for key, want := range map[string]string{
		maintenanceEmbeddingStatusSetting:   "rebuilding",
		maintenanceEmbeddingNeedSetting:     "true",
		maintenanceEmbeddingErrSetting:      "",
		"embedding_rebuild_last_success_at": "old-success", // CLI must not write the success timestamp
	} {
		if got, _ := maintSetting(t, st, key); got != want {
			t.Errorf("setting %s = %q, want %q", key, got, want)
		}
	}

	// index_meta contract: exact JSON fields and order, shared timestamp with
	// the baseline_pending progress.
	metaRaw := maintMustSetting(t, st, maintenanceIndexMetaSetting)
	meta := decodeMaintMeta(t, metaRaw)
	if meta.EmbeddingModel != "hash-v2" || meta.EmbeddingDim != 8 || meta.SchemaVersion != 5 || meta.BuiltAt != "" {
		t.Errorf("index_meta = %+v", meta)
	}
	wantMetaRaw, _ := json.Marshal(maintenanceIndexMeta{
		EmbeddingModel: "hash-v2", EmbeddingDim: 8, SchemaVersion: 5, BuiltAt: "", LastRebuildAt: meta.LastRebuildAt,
	})
	if metaRaw != string(wantMetaRaw) {
		t.Errorf("index_meta JSON contract mismatch:\n got %s\nwant %s", metaRaw, wantMetaRaw)
	}
	progressRaw := maintMustSetting(t, st, maintenanceEmbeddingProgSetting)
	progress := decodeMaintProgress(t, progressRaw)
	if progress.Phase != "baseline_pending" || progress.Done != 0 || progress.Total != 0 || progress.Error != "" {
		t.Errorf("embedding_rebuild_progress = %+v, want baseline_pending 0/0 with empty error", progress)
	}
	if progress.StartedAt != meta.LastRebuildAt {
		t.Errorf("progress started_at %q != index_meta last_rebuild_at %q", progress.StartedAt, meta.LastRebuildAt)
	}
	wantProgressRaw := fmt.Sprintf(`{"phase":"baseline_pending","done":0,"total":0,"started_at":%q,"error":""}`, progress.StartedAt)
	if progressRaw != wantProgressRaw {
		t.Errorf("embedding_rebuild_progress JSON contract mismatch:\n got %s\nwant %s", progressRaw, wantProgressRaw)
	}

	// Live and version rows: rows needing re-embedding now carry the target
	// model/dim and vectors recomputed from content; already-target rows were
	// left untouched.
	maintAssertChunkEmbedded(t, "live l1", "alpha content", "hash-v2", 8, maintReadLiveChunk(t, st, "l1"))
	maintAssertChunkEmbedded(t, "live l2", "beta content", "hash-v2", 8, maintReadLiveChunk(t, st, "l2"))
	maintAssertChunkEmbedded(t, "live l3", "gamma content", "hash-v2", 8, maintReadLiveChunk(t, st, "l3"))
	l4 := maintReadLiveChunk(t, st, "l4")
	if l4.model != "hash-v2" || l4.dim != 8 || !bytes.Equal(l4.emb, sentinel) {
		t.Errorf("already-target live chunk l4 was modified (model/dim=%s/%d emb=%x)", l4.model, l4.dim, l4.emb)
	}
	maintAssertChunkEmbedded(t, "version k1 v1[0]", "alpha version", "hash-v2", 8, maintReadVersionChunk(t, st, "k1", 1, 0))
	maintAssertChunkEmbedded(t, "version k2 v1[1]", "gamma version", "hash-v2", 8, maintReadVersionChunk(t, st, "k2", 1, 1))
	v3 := maintReadVersionChunk(t, st, "k2", 2, 1)
	if v3.model != "hash-v2" || v3.dim != 8 || !bytes.Equal(v3.emb, sentinel) {
		t.Errorf("already-target version chunk k2 v2[1] was modified (model/dim=%s/%d emb=%x)", v3.model, v3.dim, v3.emb)
	}

	// Audit: exactly one embedding_rebuild_started with the contract detail.
	started := maintAuditRows(t, st, "embedding_rebuild_started")
	if len(started) != 1 {
		t.Fatalf("embedding_rebuild_started audits = %d, want 1", len(started))
	}
	a := started[0]
	if a.actor != maintenanceActor || a.actorType != "system" {
		t.Errorf("embedding_rebuild_started actor = %q/%q", a.actor, a.actorType)
	}
	for _, want := range []string{
		"mode=reembed", "model=hash-v2", "dim=8", "live_done=3", "version_done=2", "renamed_path=" + renamed,
	} {
		if !strings.Contains(a.detail, want) {
			t.Errorf("embedding_rebuild_started detail missing %q: %s", want, a.detail)
		}
	}
	if got := len(maintAuditRows(t, st, "embedding_rebuild_failed")); got != 0 {
		t.Errorf("embedding_rebuild_failed audits = %d, want 0", got)
	}
}

func TestMaintenanceIndexRebuildIndexOnlySuccess(t *testing.T) {
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	cfg.EmbeddingModel = "hash-v2"
	cfg.EmbeddingDim = 8
	st := maintOpenStore(t, cfg)
	maintInsertKnowledge(t, st, "k1")
	liveContent := "index only live"
	versionContent := "index only version"
	maintInsertLiveChunk(t, st, "l1", "k1", 0, liveContent, "hash-v2", 8, maintHashEmbeddingBytes(t, 8, liveContent))
	maintInsertVersionChunk(t, st, "k1", 1, 0, "l1", versionContent, "hash-v2", 8, maintHashEmbeddingBytes(t, 8, versionContent))
	maintInsertIndexState(t, st, "k1", "hash-v2", 8)
	maintInsertIndexState(t, st, "k-orphan", "hash-v2", 8)
	maintSetSetting(t, st, maintenanceBaselineSetting, "1")
	maintSetSetting(t, st, maintenanceIndexMetaSetting, maintOldIndexMetaJSON)
	maintSetSetting(t, st, maintenanceEmbeddingStatusSetting, "rebuild_required")
	maintSetSetting(t, st, maintenanceEmbeddingNeedSetting, "true")
	maintSetSetting(t, st, maintenanceEmbeddingErrSetting, "old error")
	maintSetSetting(t, st, maintenanceEmbeddingProgSetting, "old-progress")
	// Deliberately no LanceDB directory: rename must be skipped and noted.
	beforeLive := maintReadLiveChunk(t, st, "l1")
	beforeVersion := maintReadVersionChunk(t, st, "k1", 1, 0)
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	// No --reembed: all DB rows already match the target model/dim.
	out, errOut, err := maintRun(t, &cfg, "index", "rebuild")
	if err != nil {
		t.Fatalf("index-only rebuild: %v\nout=%s\nerrOut=%s", err, out, errOut)
	}
	if strings.Contains(out, "mode=reembed") {
		t.Errorf("index-only output claims reembed mode:\n%s", out)
	}
	for _, want := range []string{
		"index rebuild: mode=index target_model=hash-v2 target_dim=8 batch_size=64",
		"preflight: all DB chunks match model=hash-v2 dim=8",
		"lancedb: " + cfg.LanceDBPath + " does not exist; skipping rename",
		"index state: cleared 2 knowledge_index_state row(s); baseline marker removed",
		"embedding_status=rebuilding",
		"Start SEAN now: reconcile will complete the LanceDB baseline and set embedding_status to ok.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("index-only output missing %q:\n%s", want, out)
		}
	}
	if pre := maintDirsWithPrefix(t, dir, "lancedb.pre-rebuild-"); len(pre) != 0 {
		t.Errorf("pre-rebuild directories created without a lancedb dir: %v", pre)
	}

	st = maintOpenStore(t, cfg)
	defer st.Close()
	maintAssertChunkUnchanged(t, "live l1", beforeLive, maintReadLiveChunk(t, st, "l1"))
	maintAssertChunkUnchanged(t, "version k1 v1[0]", beforeVersion, maintReadVersionChunk(t, st, "k1", 1, 0))
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge_index_state`); got != 0 {
		t.Errorf("knowledge_index_state rows = %d, want 0", got)
	}
	if raw, ok := maintSetting(t, st, maintenanceBaselineSetting); ok {
		t.Errorf("baseline marker still present: %q", raw)
	}
	for key, want := range map[string]string{
		maintenanceEmbeddingStatusSetting: "rebuilding",
		maintenanceEmbeddingNeedSetting:   "true",
		maintenanceEmbeddingErrSetting:    "",
	} {
		if got, _ := maintSetting(t, st, key); got != want {
			t.Errorf("setting %s = %q, want %q", key, got, want)
		}
	}
	if _, ok := maintSetting(t, st, "embedding_rebuild_last_success_at"); ok {
		t.Error("index-only rebuild wrote embedding_rebuild_last_success_at; the CLI must not set the success timestamp")
	}
	meta := decodeMaintMeta(t, maintMustSetting(t, st, maintenanceIndexMetaSetting))
	if meta.EmbeddingModel != "hash-v2" || meta.EmbeddingDim != 8 || meta.SchemaVersion != 5 || meta.BuiltAt != "" {
		t.Errorf("index_meta = %+v", meta)
	}
	progress := decodeMaintProgress(t, maintMustSetting(t, st, maintenanceEmbeddingProgSetting))
	if progress.Phase != "baseline_pending" || progress.Done != 0 || progress.Total != 0 || progress.Error != "" {
		t.Errorf("embedding_rebuild_progress = %+v", progress)
	}
	if progress.StartedAt != meta.LastRebuildAt {
		t.Errorf("progress started_at %q != index_meta last_rebuild_at %q", progress.StartedAt, meta.LastRebuildAt)
	}
	started := maintAuditRows(t, st, "embedding_rebuild_started")
	if len(started) != 1 {
		t.Fatalf("embedding_rebuild_started audits = %d, want 1", len(started))
	}
	detail := started[0].detail
	for _, want := range []string{"mode=index", "model=hash-v2", "dim=8", "live_done=0", "version_done=0", "renamed_path="} {
		if !strings.Contains(detail, want) {
			t.Errorf("embedding_rebuild_started detail missing %q: %s", want, detail)
		}
	}
	if strings.HasSuffix(detail, "renamed_path=") == false {
		t.Errorf("embedding_rebuild_started detail should end with empty renamed_path: %s", detail)
	}
}

func TestMaintenanceIndexRebuildReembedFailureAndResume(t *testing.T) {
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	cfg.EmbeddingModel = "hash-v2"
	cfg.EmbeddingDim = 8
	st := maintOpenStore(t, cfg)
	maintInsertKnowledge(t, st, "k1")
	maintInsertKnowledge(t, st, "k2")
	maintInsertLiveChunk(t, st, "l1", "k1", 0, "first chunk", "old-model", 4, []byte{1, 1, 1, 1})
	maintInsertLiveChunk(t, st, "l2", "k1", 1, "second chunk", "old-model", 4, []byte{2, 2, 2, 2})
	maintInsertLiveChunk(t, st, "l3", "k2", 0, "third chunk", "old-model", 4, []byte{3, 3, 3, 3})
	maintInsertVersionChunk(t, st, "k1", 1, 0, "l1", "first version", "old-model", 4, []byte{4, 4, 4, 4})
	maintInsertIndexState(t, st, "k1", "old-model", 4)
	maintInsertIndexState(t, st, "k2", "old-model", 4)
	maintSetSetting(t, st, maintenanceBaselineSetting, "1")
	maintSetSetting(t, st, maintenanceIndexMetaSetting, maintOldIndexMetaJSON)
	maintSetSetting(t, st, maintenanceEmbeddingStatusSetting, "rebuild_required")
	maintSetSetting(t, st, maintenanceEmbeddingNeedSetting, "true")
	maintSetSetting(t, st, maintenanceEmbeddingErrSetting, "old error")
	maintSetSetting(t, st, maintenanceEmbeddingProgSetting, "old-progress")
	maintSetSetting(t, st, "embedding_rebuild_last_success_at", "old-success")
	maintCreateLanceDir(t, cfg.LanceDBPath, "marker-failure")
	beforeL3 := maintReadLiveChunk(t, st, "l3")
	beforeV1 := maintReadVersionChunk(t, st, "k1", 1, 0)
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	// Batch size 2: embed call 1 = preflight; calls 2-3 = l1, l2 (batch 1
	// commits, progress done=2); call 4 = l3 fails before the batch commits.
	failing := &maintTestEmbedder{inner: embedding.NewHashEmbedder(8), failAt: 4}
	deps := maintenanceDeps{newEmbedder: func(config.Config) (embedding.Embedder, error) { return failing, nil }}
	out, _, err := maintRunDeps(t, &cfg, deps, "index", "rebuild", "--reembed", "--batch-size", "2")
	if err == nil {
		t.Fatalf("rebuild with injected mid-batch failure unexpectedly succeeded:\n%s", out)
	}
	if !strings.Contains(err.Error(), "embedding rebuild failed") || !strings.Contains(err.Error(), "no vector") {
		t.Errorf("failure error = %q, want embedding rebuild failed + no vector", err)
	}
	if failing.calls != 4 {
		t.Errorf("embed calls before failure = %d, want 4", failing.calls)
	}
	if strings.Contains(out, "Start SEAN") {
		t.Errorf("failed rebuild printed start-SEAN instruction:\n%s", out)
	}

	st = maintOpenStore(t, cfg)
	// l1 and l2 were updated before the failure; l3 and the version snapshot
	// are still old so the rerun resumes from them.
	maintAssertChunkEmbedded(t, "live l1", "first chunk", "hash-v2", 8, maintReadLiveChunk(t, st, "l1"))
	maintAssertChunkEmbedded(t, "live l2", "second chunk", "hash-v2", 8, maintReadLiveChunk(t, st, "l2"))
	maintAssertChunkUnchanged(t, "live l3", beforeL3, maintReadLiveChunk(t, st, "l3"))
	maintAssertChunkUnchanged(t, "version k1 v1[0]", beforeV1, maintReadVersionChunk(t, st, "k1", 1, 0))
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge_index_state`); got != 2 {
		t.Errorf("knowledge_index_state rows after failure = %d, want 2 (index must be untouched)", got)
	}
	if got, _ := maintSetting(t, st, maintenanceBaselineSetting); got != "1" {
		t.Errorf("baseline marker after failure = %q, want 1 (index must be untouched)", got)
	}
	if got, _ := maintSetting(t, st, maintenanceIndexMetaSetting); got != maintOldIndexMetaJSON {
		t.Errorf("index_meta changed after DB-phase failure: %s", got)
	}
	if _, statErr := os.Stat(cfg.LanceDBPath); statErr != nil {
		t.Errorf("lancedb directory moved after DB-phase failure: %v", statErr)
	}
	if pre := maintDirsWithPrefix(t, dir, "lancedb.pre-rebuild-"); len(pre) != 0 {
		t.Errorf("pre-rebuild directories created after DB-phase failure: %v", pre)
	}
	if got, _ := maintSetting(t, st, "embedding_rebuild_last_success_at"); got != "old-success" {
		t.Errorf("embedding_rebuild_last_success_at = %q, want old-success", got)
	}

	// Failure state contract.
	if got, _ := maintSetting(t, st, maintenanceEmbeddingStatusSetting); got != "failed" {
		t.Errorf("embedding_status after failure = %q, want failed", got)
	}
	if got, _ := maintSetting(t, st, maintenanceEmbeddingNeedSetting); got != "true" {
		t.Errorf("embedding_rebuild_required after failure = %q, want true", got)
	}
	lastErr := maintMustSetting(t, st, maintenanceEmbeddingErrSetting)
	if lastErr == "" || !strings.Contains(lastErr, "no vector") {
		t.Errorf("embedding_rebuild_last_error = %q, want the failure reason", lastErr)
	}
	// While failed, the settings loaders / monitoring expect these keys.
	progressRaw := maintMustSetting(t, st, maintenanceEmbeddingProgSetting)
	progress := decodeMaintProgress(t, progressRaw)
	if progress.Phase != "db" || progress.Done != 2 || progress.Total != 4 || progress.Error != lastErr {
		t.Errorf("failure progress = %+v (raw=%s), want phase=db done=2 total=4 error=%q", progress, progressRaw, lastErr)
	}
	wantProgressKeys := fmt.Sprintf(`{"phase":"db","done":2,"total":4,"started_at":%q,"error":%q}`, progress.StartedAt, lastErr)
	if progressRaw != wantProgressKeys {
		t.Errorf("failure progress JSON = %s, want %s", progressRaw, wantProgressKeys)
	}

	failedAudits := maintAuditRows(t, st, "embedding_rebuild_failed")
	if len(failedAudits) != 1 {
		t.Fatalf("embedding_rebuild_failed audits = %d, want 1", len(failedAudits))
	}
	fa := failedAudits[0]
	if fa.actor != maintenanceActor || fa.actorType != "system" {
		t.Errorf("embedding_rebuild_failed actor = %q/%q", fa.actor, fa.actorType)
	}
	for _, want := range []string{"mode=reembed", "phase=db", "model=hash-v2", "dim=8", "done=2", "total=4", "error="} {
		if !strings.Contains(fa.detail, want) {
			t.Errorf("embedding_rebuild_failed detail missing %q: %s", want, fa.detail)
		}
	}
	if got := len(maintAuditRows(t, st, "embedding_rebuild_started")); got != 0 {
		t.Errorf("embedding_rebuild_started audits after failure = %d, want 0", got)
	}
	_ = st.Close()

	// Rerun with a working embedder: rows l1/l2 are skipped, only the remaining
	// 3 rows (l3, version k1 v1[0]) plus the preflight call hit the provider.
	resume := &maintTestEmbedder{inner: embedding.NewHashEmbedder(8)}
	resumeDeps := maintenanceDeps{newEmbedder: func(config.Config) (embedding.Embedder, error) { return resume, nil }}
	out2, errOut2, err2 := maintRunDeps(t, &cfg, resumeDeps, "index", "rebuild", "--reembed", "--batch-size", "2")
	if err2 != nil {
		t.Fatalf("resumed rebuild: %v\nout=%s\nerrOut=%s", err2, out2, errOut2)
	}
	if resume.calls != 3 {
		t.Errorf("resumed embed calls = %d, want 3 (1 preflight + l3 + version snapshot); l1/l2 must be skipped", resume.calls)
	}
	if !strings.Contains(out2, "1 live + 1 version snapshot chunk(s) to re-embed") {
		t.Errorf("resumed output does not report remaining rows:\n%s", out2)
	}
	for _, want := range []string{"progress 2/2", "embedding_rebuild_started recorded", "Start SEAN now"} {
		if !strings.Contains(out2, want) {
			t.Errorf("resumed output missing %q:\n%s", want, out2)
		}
	}

	st = maintOpenStore(t, cfg)
	defer st.Close()
	maintAssertChunkEmbedded(t, "live l1", "first chunk", "hash-v2", 8, maintReadLiveChunk(t, st, "l1"))
	maintAssertChunkEmbedded(t, "live l3", "third chunk", "hash-v2", 8, maintReadLiveChunk(t, st, "l3"))
	maintAssertChunkEmbedded(t, "version k1 v1[0]", "first version", "hash-v2", 8, maintReadVersionChunk(t, st, "k1", 1, 0))
	if got := maintScalar(t, st, `SELECT COUNT(*) FROM knowledge_index_state`); got != 0 {
		t.Errorf("knowledge_index_state rows after resume = %d, want 0", got)
	}
	if raw, ok := maintSetting(t, st, maintenanceBaselineSetting); ok {
		t.Errorf("baseline marker still present after resume: %q", raw)
	}
	for key, want := range map[string]string{
		maintenanceEmbeddingStatusSetting:   "rebuilding",
		maintenanceEmbeddingNeedSetting:     "true",
		maintenanceEmbeddingErrSetting:      "",
		"embedding_rebuild_last_success_at": "old-success",
	} {
		if got, _ := maintSetting(t, st, key); got != want {
			t.Errorf("setting after resume %s = %q, want %q", key, got, want)
		}
	}
	meta := decodeMaintMeta(t, maintMustSetting(t, st, maintenanceIndexMetaSetting))
	if meta.EmbeddingModel != "hash-v2" || meta.EmbeddingDim != 8 || meta.SchemaVersion != 5 || meta.BuiltAt != "" {
		t.Errorf("index_meta after resume = %+v", meta)
	}
	progress = decodeMaintProgress(t, maintMustSetting(t, st, maintenanceEmbeddingProgSetting))
	if progress.Phase != "baseline_pending" || progress.Done != 0 || progress.Total != 0 || progress.Error != "" {
		t.Errorf("progress after resume = %+v", progress)
	}
	if pre := maintDirsWithPrefix(t, dir, "lancedb.pre-rebuild-"); len(pre) != 1 {
		t.Errorf("pre-rebuild directories after resume = %v, want 1", pre)
	}
	started := maintAuditRows(t, st, "embedding_rebuild_started")
	if len(started) != 1 {
		t.Fatalf("embedding_rebuild_started audits after resume = %d, want 1", len(started))
	}
	for _, want := range []string{"mode=reembed", "live_done=1", "version_done=1"} {
		if !strings.Contains(started[0].detail, want) {
			t.Errorf("resume started audit missing %q: %s", want, started[0].detail)
		}
	}
	if got := len(maintAuditRows(t, st, "embedding_rebuild_failed")); got != 1 {
		t.Errorf("embedding_rebuild_failed audits after resume = %d, want 1 (from the first run)", got)
	}
}

func TestMaintenanceUniquePreRebuildPath(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "lancedb")
	now := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)
	want := base + ".pre-rebuild-20261231T020000Z"
	got, err := maintenanceUniquePreRebuildPath(base, now)
	if err != nil {
		t.Fatalf("first path: %v", err)
	}
	if got != want {
		t.Fatalf("first path = %q, want %q", got, want)
	}
	if err := os.MkdirAll(got, 0o755); err != nil {
		t.Fatal(err)
	}
	got2, err := maintenanceUniquePreRebuildPath(base, now)
	if err != nil {
		t.Fatalf("second path: %v", err)
	}
	if got2 != want+"-2" {
		t.Fatalf("second path = %q, want %q", got2, want+"-2")
	}
	if err := os.MkdirAll(got2, 0o755); err != nil {
		t.Fatal(err)
	}
	got3, err := maintenanceUniquePreRebuildPath(base, now)
	if err != nil {
		t.Fatalf("third path: %v", err)
	}
	if got3 != want+"-3" {
		t.Fatalf("third path = %q, want %q", got3, want+"-3")
	}
}

// TestMaintenanceRunLoadsConfigFromEnv exercises the production entry point
// (runMaintenance) so config.Load plus storage_config application are covered
// without an injected config.
func TestMaintenanceRunLoadsConfigFromEnv(t *testing.T) {
	dir := t.TempDir()
	cfg := maintTestConfig(t, dir)
	t.Setenv("SEAN_DATA_DIR", dir)
	t.Setenv("SEAN_ADDR", cfg.Addr)
	t.Setenv("DB_BACKEND", "sqlite")
	t.Setenv("SQLITE_PATH", cfg.SQLitePath)
	t.Setenv("LANCEDB_PATH", cfg.LanceDBPath)
	t.Setenv("SEARCH_BACKEND", "embedded")
	t.Setenv("EMBEDDING_MODEL", "hash-env")
	t.Setenv("EMBEDDING_DIM", "8")
	if err := runMaintenance(context.Background(), []string{"db", "vacuum"}); err != nil {
		t.Fatalf("runMaintenance(db vacuum) via env config: %v", err)
	}
	st, err := store.Open(context.Background(), config.Config{DBBackend: "sqlite", SQLitePath: cfg.SQLitePath})
	if err != nil {
		t.Fatalf("open db after env-driven vacuum: %v", err)
	}
	defer st.Close()
	if got := len(maintAuditRows(t, st, "maintenance_vacuum")); got != 1 {
		t.Errorf("maintenance_vacuum audits after env-driven run = %d, want 1", got)
	}
}
