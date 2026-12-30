package main

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/embedding"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

// Maintenance CLI (sean maintenance ...) implements the offline storage
// governance operations from the storage-growth remediation design (§5.2.5,
// §5.4.3, §7.3, §13.1, §13.5). Every command expects SEAN to be stopped: the
// health endpoint is probed before any database or index work starts.
const (
	maintenanceActor                  = "system:maintenance"
	maintenanceHealthTimeout          = 500 * time.Millisecond
	maintenanceLegacyBackupMaxAge     = 48 * time.Hour
	maintenanceDefaultBatchSize       = 64
	maintenanceSchemaVersion          = 5
	maintenanceBackupTimestampLayout  = "20060102T150405Z"
	maintenancePreflightText          = "sean maintenance embedding preflight"
	maintenanceBaselineSetting        = "index_state_baseline_v1"
	maintenanceIndexMetaSetting       = "index_meta"
	maintenanceEmbeddingStatusSetting = "embedding_status"
	maintenanceEmbeddingNeedSetting   = "embedding_rebuild_required"
	maintenanceEmbeddingProgSetting   = "embedding_rebuild_progress"
	maintenanceEmbeddingErrSetting    = "embedding_rebuild_last_error"
	maintenanceOperationsSetting      = "operations_config"
	maintenanceBackupLastSuccessKey   = "backup_last_success_at"
)

// maintenanceBackupNameRE mirrors service.backupFileNameRE: only managed
// backup archives are considered as backup anchors, never pre-v* directories
// or ad-hoc files.
var maintenanceBackupNameRE = regexp.MustCompile(`^sean-\d{8}T\d{6}Z\.db(\.gz)?$`)

const maintenanceUsage = `Usage: sean maintenance <command> [options]

Offline maintenance for the SEAN data directory. Stop SEAN before running any
maintenance command: every command probes the health endpoint first.

Commands:
  db vacuum                 Reclaim free pages and shrink the database
  db prune-jobs             Merge legacy periodic jobs and prune expired scheduler history
  backup restore <file>     Restore a SQLite backup (.db or .db.gz)
  legacy [--dry-run|--yes]  Verify a recent backup and list/delete legacy upgrade artifacts
  index rebuild [--reembed] [--batch-size N]
                            Rebuild the derived LanceDB index

Use "sean maintenance <command> -h" for command-specific options.
`

const maintenanceDBUsage = `Usage: sean maintenance db <vacuum|prune-jobs> [options]

Commands:
  vacuum       SQLite: PRAGMA wal_checkpoint(TRUNCATE) then VACUUM; PostgreSQL: VACUUM (ANALYZE)
  prune-jobs   Merge legacy periodic jobs, prune expired one-shot terminal rows and
               scheduler_run history, then ensure canonical periodic rows and constraint
`

const maintenanceDBVacuumUsage = `Usage: sean maintenance db vacuum

Reclaims free pages after large deletions (SQLite: PRAGMA wal_checkpoint(TRUNCATE)
followed by VACUUM; PostgreSQL: VACUUM (ANALYZE) outside any transaction).
Stop SEAN first. Prints before/after database size and records a
maintenance_vacuum audit event.
`

const maintenanceDBPruneJobsUsage = `Usage: sean maintenance db prune-jobs

Optional upgrade-window pre-cleanup: consolidates legacy duplicate periodic
chains into the canonical single-row model, prunes one-shot terminal jobs and
scheduler_run rows older than scheduler_retention_days /
scheduler_run_retention_days (read from the stored operations_config), then
ensures the canonical periodic rows and their partial unique index.
Stop SEAN first. Records maintenance_prune_jobs and scheduler_legacy_cleanup
audit events.
`

const maintenanceBackupUsage = `Usage: sean maintenance backup <restore> <file>

Commands:
  restore <file>   Restore a SQLite backup (.db or .db.gz) over the configured DB
`

const maintenanceBackupRestoreUsage = `Usage: sean maintenance backup restore <file>

Restores <file> (plain .db or gzip-compressed .db.gz) over the configured
SQLite database while SEAN is stopped. The archive is validated first (gzip CRC
and SQLite PRAGMA quick_check); the current database is saved to
sean.db.pre-restore-<UTC> before the atomic swap. LanceDB is not included in
backups: run "sean maintenance index rebuild" afterwards (add --reembed when
the restored DB embedding model/dim differs from the current configuration),
then start SEAN and let reconcile complete the LanceDB baseline.
Records a maintenance_restore audit event on the restored database.
`

const maintenanceLegacyUsage = `Usage: sean maintenance legacy [--dry-run|--yes]

Lists or deletes legacy upgrade artifacts in the data directory root. Only
these whitelisted entries are considered (symlinks are skipped):
  directories  pre-v*, lancedb.old.*
  files        sean.exe.before-*, sean.db.before-*

Refuses to run unless <DataDir>/backups contains the newest managed backup
(sean-*.db or sean-*.db.gz) modified within the last 48h that passes gzip CRC
verification and SQLite PRAGMA quick_check, and (when the database is readable)
the backup_last_success_at setting is also within 48h.

Default is --dry-run. Only --yes deletes; --yes writes a legacy_cleanup audit
event (deleted paths, count and bytes).
`

const maintenanceIndexUsage = `Usage: sean maintenance index <rebuild> [--reembed] [--batch-size N]

Commands:
  rebuild   Rebuild the derived LanceDB index (stop SEAN first)
`

const maintenanceIndexRebuildUsage = `Usage: sean maintenance index rebuild [--reembed] [--batch-size N]

Rebuilds the derived LanceDB index. Stop SEAN first.
  --reembed        Recompute DB embeddings (knowledge_chunk and version snapshots)
                   before rebuilding the index. Required when DB rows do not match
                   the configured embedding model/dimension.
  --batch-size N   Rows per embedding batch (default 64, must be > 0).

The existing LanceDB directory is atomically renamed to
<path>.pre-rebuild-<UTC>, knowledge_index_state is cleared, the baseline marker
is removed and index_meta / embedding_status=rebuilding /
embedding_rebuild_progress(phase=baseline_pending) are written. Start SEAN
afterwards so reconcile completes the baseline and sets embedding_status to ok.
`

// maintenanceDeps carries test seams for the maintenance commands. Zero values
// select the production behaviour.
type maintenanceDeps struct {
	out          io.Writer
	errOut       io.Writer
	now          func() time.Time
	checkStopped func(context.Context, config.Config) error
	newEmbedder  func(config.Config) (embedding.Embedder, error)
}

// runMaintenance is the entry point wired from cmd/sean/main.go for
// "sean maintenance ...". It loads configuration from the environment and
// stored storage config, then dispatches to the subcommands.
func runMaintenance(ctx context.Context, args []string) error {
	return runMaintenanceWithDeps(ctx, args, nil, maintenanceDeps{out: os.Stdout, errOut: os.Stderr})
}

// runMaintenanceWith is the test seam: a non-nil cfg bypasses config.Load and
// storage_config.json; nil loads them like the production entry point.
func runMaintenanceWith(ctx context.Context, args []string, cfg *config.Config, out, errOut io.Writer) error {
	return runMaintenanceWithDeps(ctx, args, cfg, maintenanceDeps{out: out, errOut: errOut})
}

func runMaintenanceWithDeps(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if deps.out == nil {
		deps.out = os.Stdout
	}
	if deps.errOut == nil {
		deps.errOut = os.Stderr
	}
	if deps.now == nil {
		deps.now = func() time.Time { return time.Now().UTC() }
	}
	if deps.checkStopped == nil {
		deps.checkStopped = ensureServiceStopped
	}
	if len(args) == 0 {
		fmt.Fprint(deps.errOut, maintenanceUsage)
		return errors.New("maintenance: missing subcommand")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(deps.out, maintenanceUsage)
		return nil
	case "db":
		return runMaintenanceDB(ctx, args[1:], cfg, deps)
	case "backup":
		return runMaintenanceBackup(ctx, args[1:], cfg, deps)
	case "legacy":
		return runMaintenanceLegacy(ctx, args[1:], cfg, deps)
	case "index":
		return runMaintenanceIndex(ctx, args[1:], cfg, deps)
	default:
		fmt.Fprintf(deps.errOut, "sean maintenance: unknown command %q\n\n", args[0])
		fmt.Fprint(deps.errOut, maintenanceUsage)
		return fmt.Errorf("maintenance: unknown command %q", args[0])
	}
}

// maintenanceHasHelp reports whether args explicitly request help before a
// "--" terminator.
func maintenanceHasHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// maintenanceLoadConfig resolves the effective configuration. A nil cfg loads
// environment defaults and overlays storage_config.json exactly like the
// service startup path; an injected cfg is treated as already resolved.
func maintenanceLoadConfig(cfg *config.Config) (config.Config, error) {
	var c config.Config
	if cfg != nil {
		c = *cfg
	} else {
		c = config.Load()
		applied, err := config.ApplyStoredStorageConfig(c)
		if err != nil {
			return c, fmt.Errorf("load stored storage config: %w", err)
		}
		c = applied
	}
	return maintenanceNormalizeConfig(c), nil
}

// maintenanceNormalizeConfig makes relative datadir paths absolute and applies
// the same SQLite path resolution as service.RestoreBackup so store.Open and
// the file-size accounting address the same database file.
func maintenanceNormalizeConfig(c config.Config) config.Config {
	if c.DataDir != "" {
		if abs, err := filepath.Abs(c.DataDir); err == nil {
			c.DataDir = abs
		}
	}
	backend := strings.ToLower(strings.TrimSpace(c.DBBackend))
	if backend == "" {
		backend = "sqlite"
	}
	c.DBBackend = backend
	if backend == "sqlite" {
		p := strings.TrimSpace(c.SQLitePath)
		if p == "" && c.DataDir != "" {
			p = filepath.Join(c.DataDir, "sean.db")
		}
		if p != "" {
			if !filepath.IsAbs(p) && c.DataDir != "" {
				p = filepath.Join(c.DataDir, p)
			}
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
		}
		c.SQLitePath = p
	}
	if c.LanceDBPath != "" && !filepath.IsAbs(c.LanceDBPath) && c.DataDir != "" {
		c.LanceDBPath = filepath.Join(c.DataDir, c.LanceDBPath)
	}
	return c
}

// maintenanceHealthURL converts cfg.Addr (SEAN_ADDR) into the health endpoint
// URL. Wildcard listen addresses are probed on loopback.
func maintenanceHealthURL(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = ":8000"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/health", nil
}

// ensureServiceStopped probes the running service's /health endpoint with a
// short timeout. A 2xx answer means SEAN is still running and blocks the
// maintenance command; unreachable/refused endpoints are treated as stopped.
func ensureServiceStopped(ctx context.Context, cfg config.Config) error {
	healthURL, err := maintenanceHealthURL(cfg.Addr)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, maintenanceHealthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, healthURL, nil)
	if err != nil {
		return fmt.Errorf("build health request for %s: %w", healthURL, err)
	}
	client := &http.Client{Timeout: maintenanceHealthTimeout}
	resp, err := client.Do(req)
	if err != nil {
		// Refused connections, unreachable hosts and our short timeout mean no
		// healthy service answered. A cancelled parent context still stops us.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return fmt.Errorf("SEAN appears to be running: health endpoint %s returned HTTP %d; stop SEAN before running maintenance commands", healthURL, resp.StatusCode)
	}
	return nil
}

// maintenanceAudit appends one maintenance audit event.
func maintenanceAudit(ctx context.Context, st *store.Store, action, resourceType, resourceID, detail string) error {
	return st.InsertAudit(ctx, domain.AuditEvent{
		Actor:        maintenanceActor,
		ActorType:    "system",
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Decision:     "allow",
		Detail:       detail,
	})
}

// ---------------------------------------------------------------------------
// db vacuum / db prune-jobs
// ---------------------------------------------------------------------------

func runMaintenanceDB(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if len(args) == 0 {
		fmt.Fprint(deps.errOut, maintenanceDBUsage)
		return errors.New("maintenance db: missing subcommand (expected vacuum or prune-jobs)")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(deps.out, maintenanceDBUsage)
		return nil
	case "vacuum":
		return runMaintenanceDBVacuum(ctx, args[1:], cfg, deps)
	case "prune-jobs":
		return runMaintenanceDBPruneJobs(ctx, args[1:], cfg, deps)
	default:
		fmt.Fprintf(deps.errOut, "sean maintenance db: unknown subcommand %q\n\n", args[0])
		fmt.Fprint(deps.errOut, maintenanceDBUsage)
		return fmt.Errorf("maintenance db: unknown subcommand %q", args[0])
	}
}

// maintenanceVacuumPlan returns the SQL statements for each backend in
// execution order. PostgreSQL runs a single VACUUM (ANALYZE) directly on
// *sql.DB (autocommit, never inside a transaction).
func maintenanceVacuumPlan(backend string) ([]string, error) {
	switch backend {
	case "sqlite":
		return []string{"PRAGMA wal_checkpoint(TRUNCATE)", "VACUUM"}, nil
	case "postgres":
		return []string{"VACUUM (ANALYZE)"}, nil
	default:
		return nil, fmt.Errorf("unsupported database backend %q", backend)
	}
}

// maintenanceSQLiteSizes returns the main database, WAL and SHM file sizes in
// bytes. Missing sidecar files count as zero.
func maintenanceSQLiteSizes(dbPath string) (mainBytes, walBytes, shmBytes int64) {
	stat := func(p string) int64 {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			return 0
		}
		return info.Size()
	}
	return stat(dbPath), stat(dbPath + "-wal"), stat(dbPath + "-shm")
}

func runMaintenanceDBVacuum(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if maintenanceHasHelp(args) {
		fmt.Fprint(deps.out, maintenanceDBVacuumUsage)
		return nil
	}
	fs := flag.NewFlagSet("sean maintenance db vacuum", flag.ContinueOnError)
	fs.SetOutput(deps.errOut)
	fs.Usage = func() { fmt.Fprint(deps.errOut, maintenanceDBVacuumUsage) }
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("maintenance db vacuum: %w", err)
	}
	if fs.NArg() > 0 {
		fmt.Fprint(deps.errOut, maintenanceDBVacuumUsage)
		return fmt.Errorf("maintenance db vacuum: unexpected argument %q", fs.Arg(0))
	}
	c, err := maintenanceLoadConfig(cfg)
	if err != nil {
		return fmt.Errorf("maintenance db vacuum: %w", err)
	}
	if err := deps.checkStopped(ctx, c); err != nil {
		return fmt.Errorf("maintenance db vacuum: %w", err)
	}
	st, err := store.Open(ctx, c)
	if err != nil {
		return fmt.Errorf("maintenance db vacuum: open database: %w", err)
	}
	defer st.Close()
	plan, err := maintenanceVacuumPlan(st.Backend)
	if err != nil {
		return fmt.Errorf("maintenance db vacuum: %w", err)
	}
	var before, after int64
	switch st.Backend {
	case "sqlite":
		dbPath := c.SQLitePath
		var busy, logFrames, checkpointed int
		var walBefore, shmBefore, walAfter, shmAfter int64
		fmt.Fprintf(deps.out, "database: backend=sqlite path=%s\n", dbPath)
		// Flush/truncate the WAL first (the first step of the vacuum plan).
		// PRAGMA wal_checkpoint returns a row (busy, log, checkpointed); scan it
		// instead of using Exec, which modernc/sqlite reports as an error.
		if err := st.DB.QueryRowContext(ctx, plan[0]).Scan(&busy, &logFrames, &checkpointed); err != nil {
			return fmt.Errorf("maintenance db vacuum: %s: %w", plan[0], err)
		}
		fmt.Fprintf(deps.out, "wal checkpoint: busy=%d log_frames=%d checkpointed_frames=%d\n", busy, logFrames, checkpointed)
		if busy != 0 {
			return fmt.Errorf("maintenance db vacuum: WAL checkpoint is busy (%d); another connection may still be using the database", busy)
		}
		// Measure the main database file now that pending WAL frames are in it,
		// so before/after reflect the file that VACUUM can actually shrink.
		before, walBefore, shmBefore = maintenanceSQLiteSizes(dbPath)
		fmt.Fprintf(deps.out, "before: main_bytes=%d wal_bytes=%d shm_bytes=%d\n", before, walBefore, shmBefore)
		if _, err := st.DB.ExecContext(ctx, plan[1]); err != nil {
			return fmt.Errorf("maintenance db vacuum: %s: %w", plan[1], err)
		}
		// Truncate the WAL again so the measured post-vacuum size reflects the
		// reclaimed database file instead of frames buffered by VACUUM.
		_ = st.DB.QueryRowContext(ctx, plan[0]).Scan(&busy, &logFrames, &checkpointed)
		after, walAfter, shmAfter = maintenanceSQLiteSizes(dbPath)
		fmt.Fprintf(deps.out, "after: main_bytes=%d wal_bytes=%d shm_bytes=%d\n", after, walAfter, shmAfter)
	case "postgres":
		if err := st.DB.QueryRowContext(ctx, "SELECT pg_database_size(current_database())").Scan(&before); err != nil {
			return fmt.Errorf("maintenance db vacuum: read database size: %w", err)
		}
		fmt.Fprintf(deps.out, "database: backend=postgres size_bytes=%d\n", before)
		// VACUUM (ANALYZE) must not run inside a transaction: executing directly
		// on *sql.DB keeps the connection in autocommit mode.
		if _, err := st.DB.ExecContext(ctx, plan[0]); err != nil {
			return fmt.Errorf("maintenance db vacuum: %s: %w", plan[0], err)
		}
		if err := st.DB.QueryRowContext(ctx, "SELECT pg_database_size(current_database())").Scan(&after); err != nil {
			return fmt.Errorf("maintenance db vacuum: read database size after: %w", err)
		}
		fmt.Fprintf(deps.out, "after: size_bytes=%d\n", after)
	default:
		return fmt.Errorf("maintenance db vacuum: unsupported database backend %q", st.Backend)
	}
	reclaimed := before - after
	fmt.Fprintf(deps.out, "reclaimed: %d bytes\n", reclaimed)
	detail := fmt.Sprintf("backend=%s before_bytes=%d after_bytes=%d reclaimed_bytes=%d", st.Backend, before, after, reclaimed)
	if err := maintenanceAudit(ctx, st, "maintenance_vacuum", "database", "default", detail); err != nil {
		return fmt.Errorf("maintenance db vacuum: record maintenance_vacuum audit: %w", err)
	}
	fmt.Fprintln(deps.out, "audit: maintenance_vacuum recorded")
	return nil
}

// maintenancePeriodicTypes mirrors cmd/sean-migrate's migratePeriodicTypes and
// the running service's periodic registry (the same ten job types). Intervals
// are only used when a canonical row has to be created; they honour the same
// environment overrides as the service.
func maintenancePeriodicTypes() []scheduler.PeriodicType {
	envOr := func(key string, def time.Duration) func(context.Context) time.Duration {
		return func(context.Context) time.Duration {
			if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
				if d, err := time.ParseDuration(raw); err == nil && d > 0 {
					return d
				}
			}
			return def
		}
	}
	return []scheduler.PeriodicType{
		{Type: "reconcile", Interval: envOr("SEAN_RECONCILE_INTERVAL", 5*time.Minute)},
		{Type: "promote_observations", Interval: envOr("SEAN_PROMOTE_INTERVAL", time.Minute)},
		{Type: "activation_maintenance", Interval: envOr("SEAN_ACTIVATION_MAINTENANCE_INTERVAL", time.Hour)},
		{Type: "retention", Interval: envOr("SEAN_RETENTION_INTERVAL", 24*time.Hour)},
		{Type: "expire_knowledge", Interval: envOr("SEAN_EXPIRE_INTERVAL", time.Hour)},
		{Type: "wiki_reconcile", Interval: envOr("SEAN_WIKI_RECONCILE_INTERVAL", time.Hour)},
		{Type: "backup", Interval: envOr("SEAN_BACKUP_INTERVAL", 24*time.Hour)},
		{Type: "alert_eval", Interval: envOr("SEAN_ALERT_EVAL_INTERVAL", 30*time.Second)},
		{Type: "wiki_maintenance", Interval: envOr("SEAN_WIKI_MAINTENANCE_INTERVAL", time.Hour)},
		{Type: "lance_maintenance", Interval: envOr("SEAN_VECTOR_MAINTENANCE_INTERVAL", time.Hour)},
	}
}

// maintenanceOperationsConfig loads the stored operations_config setting using
// the same defaults and normalization as service.LoadOperationsConfig.
func maintenanceOperationsConfig(ctx context.Context, st *store.Store) (service.OperationsConfig, error) {
	ops := service.DefaultOperationsConfig()
	raw, ok, err := st.GetSetting(ctx, maintenanceOperationsSetting)
	if err != nil {
		return ops, fmt.Errorf("read %s: %w", maintenanceOperationsSetting, err)
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &ops); err != nil {
			return ops, fmt.Errorf("parse %s: %w", maintenanceOperationsSetting, err)
		}
		ops = service.NormalizeOperationsConfig(ops)
	}
	return ops, nil
}

// maintenanceRetentionDays validates a retention setting and falls back to the
// documented default (7) when the stored value is out of range.
func maintenanceRetentionDays(name string, value int, errOut io.Writer) int {
	const def = 7
	if value >= 1 && value <= 365 {
		return value
	}
	fmt.Fprintf(errOut, "warning: %s=%d is outside [1,365]; using default %d\n", name, value, def)
	return def
}

func runMaintenanceDBPruneJobs(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if maintenanceHasHelp(args) {
		fmt.Fprint(deps.out, maintenanceDBPruneJobsUsage)
		return nil
	}
	fs := flag.NewFlagSet("sean maintenance db prune-jobs", flag.ContinueOnError)
	fs.SetOutput(deps.errOut)
	fs.Usage = func() { fmt.Fprint(deps.errOut, maintenanceDBPruneJobsUsage) }
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("maintenance db prune-jobs: %w", err)
	}
	if fs.NArg() > 0 {
		fmt.Fprint(deps.errOut, maintenanceDBPruneJobsUsage)
		return fmt.Errorf("maintenance db prune-jobs: unexpected argument %q", fs.Arg(0))
	}
	c, err := maintenanceLoadConfig(cfg)
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: %w", err)
	}
	if err := deps.checkStopped(ctx, c); err != nil {
		return fmt.Errorf("maintenance db prune-jobs: %w", err)
	}
	st, err := store.Open(ctx, c)
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: open database: %w", err)
	}
	defer st.Close()
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: prepare scheduler tables: %w", err)
	}
	ops, err := maintenanceOperationsConfig(ctx, st)
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: %w", err)
	}
	retentionDays := maintenanceRetentionDays("scheduler_retention_days", ops.SchedulerRetentionDays, deps.errOut)
	runRetentionDays := maintenanceRetentionDays("scheduler_run_retention_days", ops.SchedulerRunRetentionDays, deps.errOut)
	now := deps.now().UTC()
	types := maintenancePeriodicTypes()
	jobCutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	runCutoff := now.Add(-time.Duration(runRetentionDays) * 24 * time.Hour)
	fmt.Fprintf(deps.out, "scheduler retention: job_days=%d run_days=%d\n", retentionDays, runRetentionDays)

	// Same order as the startup/migration path: merge legacy periodic chains
	// and prune expired oneshot history first (idempotent), then explicitly
	// prune terminal jobs and run history, then ensure canonical periodic rows
	// and only last create the partial unique index.
	res, err := jobs.ConsolidateLegacyPeriodic(ctx, types, now, scheduler.WithTerminalBefore(jobCutoff))
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: consolidate legacy periodic jobs: %w", err)
	}
	prunedTerminalExtra, err := jobs.PruneTerminalBefore(ctx, jobCutoff)
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: prune terminal jobs: %w", err)
	}
	prunedTerminal := res.PrunedTerminalRows + prunedTerminalExtra
	prunedRuns, err := jobs.PruneRunsBefore(ctx, runCutoff)
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: prune scheduler runs: %w", err)
	}
	ensured, err := jobs.EnsurePeriodic(ctx, types, now)
	if err != nil {
		return fmt.Errorf("maintenance db prune-jobs: ensure periodic jobs: %w", err)
	}
	if err := jobs.EnsurePeriodicConstraint(ctx); err != nil {
		return fmt.Errorf("maintenance db prune-jobs: ensure periodic constraint: %w", err)
	}
	fmt.Fprintf(deps.out, "deleted_legacy_rows=%d\n", res.DeletedLegacyRows)
	fmt.Fprintf(deps.out, "created_periodic_rows=%d\n", res.CreatedPeriodicRows)
	fmt.Fprintf(deps.out, "kept_periodic_rows=%d\n", res.KeptPeriodicRows)
	fmt.Fprintf(deps.out, "pruned_terminal_rows=%d\n", prunedTerminal)
	fmt.Fprintf(deps.out, "pruned_runs=%d\n", prunedRuns)
	fmt.Fprintf(deps.out, "ensured_periodic_created=%d\n", ensured.Created)
	fmt.Fprintf(deps.out, "ensured_periodic_existing=%d\n", ensured.Existing)
	fmt.Fprintln(deps.out, "periodic_constraint=ensured")

	// scheduler_legacy_cleanup mirrors the startup migration audit so operators
	// have one consistent event for the merge; maintenance_prune_jobs records
	// the CLI run including the separate run-history retention counts.
	legacyDetail := fmt.Sprintf("deleted_rows=%d retained_periodic_rows=%d created_periodic_rows=%d kept_periodic_rows=%d pruned_terminal_rows=%d periodic_types=%d batches=%d",
		res.DeletedLegacyRows, res.RetainedPeriodicRows, res.CreatedPeriodicRows, res.KeptPeriodicRows, res.PrunedTerminalRows, res.PeriodicTypes, res.Batches)
	if err := maintenanceAudit(ctx, st, "scheduler_legacy_cleanup", "scheduler_job", "maintenance", legacyDetail); err != nil {
		return fmt.Errorf("maintenance db prune-jobs: record scheduler_legacy_cleanup audit: %w", err)
	}
	detail := fmt.Sprintf("deleted_legacy_rows=%d created_periodic_rows=%d kept_periodic_rows=%d pruned_terminal_rows=%d pruned_runs=%d periodic_types=%d scheduler_retention_days=%d scheduler_run_retention_days=%d",
		res.DeletedLegacyRows, res.CreatedPeriodicRows, res.KeptPeriodicRows, prunedTerminal, prunedRuns, res.PeriodicTypes, retentionDays, runRetentionDays)
	if err := maintenanceAudit(ctx, st, "maintenance_prune_jobs", "scheduler_job", "maintenance", detail); err != nil {
		return fmt.Errorf("maintenance db prune-jobs: record maintenance_prune_jobs audit: %w", err)
	}
	fmt.Fprintln(deps.out, "audit: scheduler_legacy_cleanup and maintenance_prune_jobs recorded")
	return nil
}

// ---------------------------------------------------------------------------
// backup restore
// ---------------------------------------------------------------------------

func runMaintenanceBackup(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if len(args) == 0 {
		fmt.Fprint(deps.errOut, maintenanceBackupUsage)
		return errors.New("maintenance backup: missing subcommand (expected restore)")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(deps.out, maintenanceBackupUsage)
		return nil
	case "restore":
		return runMaintenanceBackupRestore(ctx, args[1:], cfg, deps)
	default:
		fmt.Fprintf(deps.errOut, "sean maintenance backup: unknown subcommand %q\n\n", args[0])
		fmt.Fprint(deps.errOut, maintenanceBackupUsage)
		return fmt.Errorf("maintenance backup: unknown subcommand %q", args[0])
	}
}

func runMaintenanceBackupRestore(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if maintenanceHasHelp(args) {
		fmt.Fprint(deps.out, maintenanceBackupRestoreUsage)
		return nil
	}
	fs := flag.NewFlagSet("sean maintenance backup restore", flag.ContinueOnError)
	fs.SetOutput(deps.errOut)
	fs.Usage = func() { fmt.Fprint(deps.errOut, maintenanceBackupRestoreUsage) }
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("maintenance backup restore: %w", err)
	}
	if fs.NArg() != 1 {
		fmt.Fprint(deps.errOut, maintenanceBackupRestoreUsage)
		if fs.NArg() == 0 {
			return errors.New("maintenance backup restore: backup file path is required")
		}
		return fmt.Errorf("maintenance backup restore: expected exactly one backup file, got %d", fs.NArg())
	}
	file := strings.TrimSpace(fs.Arg(0))
	if file == "" {
		fmt.Fprint(deps.errOut, maintenanceBackupRestoreUsage)
		return errors.New("maintenance backup restore: backup file path is required")
	}
	c, err := maintenanceLoadConfig(cfg)
	if err != nil {
		return fmt.Errorf("maintenance backup restore: %w", err)
	}
	if err := deps.checkStopped(ctx, c); err != nil {
		return fmt.Errorf("maintenance backup restore: %w", err)
	}
	preRestorePath, err := service.RestoreBackup(ctx, c, file)
	if err != nil {
		return fmt.Errorf("maintenance backup restore: %w", err)
	}
	absBackup, absErr := filepath.Abs(file)
	if absErr != nil {
		absBackup = file
	}
	fmt.Fprintf(deps.out, "backup restored: %s\n", absBackup)
	if preRestorePath != "" {
		fmt.Fprintf(deps.out, "pre-restore copy: %s\n", preRestorePath)
	} else {
		fmt.Fprintln(deps.out, "pre-restore copy: none (no existing database)")
	}
	fmt.Fprintln(deps.out, "next steps:")
	fmt.Fprintln(deps.out, "  1. Run: sean maintenance index rebuild")
	fmt.Fprintln(deps.out, "     (add --reembed if the restored DB embedding model/dim differs from the current configuration)")
	fmt.Fprintln(deps.out, "  2. Start SEAN so reconcile completes the LanceDB baseline (embedding_status becomes ok).")

	// RestoreBackup writes no audit event itself. Record maintenance_restore on
	// the restored database (best effort: the restore already succeeded and
	// the DB may intentionally be absent or unreadable).
	if err := maintenanceRecordRestoreAudit(ctx, c, absBackup, preRestorePath); err != nil {
		fmt.Fprintf(deps.errOut, "warning: backup restored but maintenance_restore audit was not recorded: %v\n", err)
	} else {
		fmt.Fprintln(deps.out, "audit: maintenance_restore recorded")
	}
	return nil
}

func maintenanceRecordRestoreAudit(ctx context.Context, cfg config.Config, backupPath, preRestorePath string) error {
	st, err := store.Open(ctx, cfg)
	if err != nil {
		return fmt.Errorf("open restored database: %w", err)
	}
	defer st.Close()
	detail := fmt.Sprintf("backup_path=%s pre_restore_path=%s backend=%s", backupPath, preRestorePath, st.Backend)
	return maintenanceAudit(ctx, st, "maintenance_restore", "database", filepath.Base(backupPath), detail)
}

// ---------------------------------------------------------------------------
// legacy cleanup
// ---------------------------------------------------------------------------

func runMaintenanceLegacy(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if maintenanceHasHelp(args) {
		fmt.Fprint(deps.out, maintenanceLegacyUsage)
		return nil
	}
	fs := flag.NewFlagSet("sean maintenance legacy", flag.ContinueOnError)
	fs.SetOutput(deps.errOut)
	fs.Usage = func() { fmt.Fprint(deps.errOut, maintenanceLegacyUsage) }
	yes := fs.Bool("yes", false, "delete the whitelisted legacy artifacts")
	dryRun := fs.Bool("dry-run", false, "list what would be deleted without deleting (default)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("maintenance legacy: %w", err)
	}
	if fs.NArg() > 0 {
		fmt.Fprint(deps.errOut, maintenanceLegacyUsage)
		return fmt.Errorf("maintenance legacy: unexpected argument %q", fs.Arg(0))
	}
	if *yes && *dryRun {
		fmt.Fprintln(deps.errOut, "sean maintenance legacy: --dry-run and --yes are mutually exclusive")
		fmt.Fprint(deps.errOut, maintenanceLegacyUsage)
		return errors.New("maintenance legacy: --dry-run and --yes are mutually exclusive")
	}
	c, err := maintenanceLoadConfig(cfg)
	if err != nil {
		return fmt.Errorf("maintenance legacy: %w", err)
	}
	if err := deps.checkStopped(ctx, c); err != nil {
		return fmt.Errorf("maintenance legacy: %w", err)
	}
	now := deps.now().UTC()
	artifacts, err := maintenanceScanLegacyArtifacts(c.DataDir)
	if err != nil {
		return fmt.Errorf("maintenance legacy: scan data directory: %w", err)
	}
	verdict := maintenanceVerifyRecentBackup(ctx, c, now, deps.out)
	if !verdict.OK {
		reason := verdict.Reason
		if reason == "" {
			reason = "no recent verified backup found"
		}
		fmt.Fprintf(deps.out, "legacy cleanup refused: %s\n", reason)
		return fmt.Errorf("maintenance legacy: refusing to clean legacy artifacts: %s", reason)
	}
	fmt.Fprintf(deps.out, "backup verification passed: %s\n", verdict.Path)
	if len(artifacts) == 0 {
		fmt.Fprintf(deps.out, "no legacy artifacts found in %s\n", c.DataDir)
		return nil
	}
	var totalBytes int64
	for _, a := range artifacts {
		totalBytes += a.bytes
	}
	if !*yes {
		fmt.Fprintf(deps.out, "dry-run: %d legacy artifact(s), %d bytes would be deleted (pass --yes to delete):\n", len(artifacts), totalBytes)
		for _, a := range artifacts {
			fmt.Fprintf(deps.out, "  would delete: %s (%s, %d bytes)\n", a.path, a.kind(), a.bytes)
		}
		fmt.Fprintln(deps.out, "dry-run: nothing deleted")
		return nil
	}
	var deleted []maintenanceLegacyArtifact
	var deletedBytes int64
	for _, a := range artifacts {
		var derr error
		if a.isDir {
			derr = os.RemoveAll(a.path)
		} else {
			derr = os.Remove(a.path)
		}
		if derr != nil {
			return fmt.Errorf("maintenance legacy: delete %s: %w", a.path, derr)
		}
		deleted = append(deleted, a)
		deletedBytes += a.bytes
		fmt.Fprintf(deps.out, "deleted: %s (%s, %d bytes)\n", a.path, a.kind(), a.bytes)
	}
	fmt.Fprintf(deps.out, "deleted %d legacy artifact(s), %d bytes\n", len(deleted), deletedBytes)

	paths := make([]string, 0, len(deleted))
	for _, a := range deleted {
		paths = append(paths, a.path)
	}
	detail := fmt.Sprintf("deleted_count=%d deleted_bytes=%d deleted_paths=%s", len(deleted), deletedBytes, strings.Join(paths, ","))
	if err := maintenanceWriteLegacyAudit(ctx, c, detail); err != nil {
		fmt.Fprintf(deps.errOut, "warning: legacy artifacts deleted but legacy_cleanup audit was not recorded: %v\n", err)
	} else {
		fmt.Fprintln(deps.out, "audit: legacy_cleanup recorded")
	}
	return nil
}

// maintenanceScanLegacyArtifacts inspects only the data directory root. The
// whitelist is deliberately narrow and symlinks are skipped via os.Lstat so a
// link can never redirect deletion outside the data directory.
func maintenanceScanLegacyArtifacts(dataDir string) ([]maintenanceLegacyArtifact, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("data directory is not configured")
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	out := []maintenanceLegacyArtifact{}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dataDir, name)
		info, lerr := os.Lstat(path)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				continue
			}
			return nil, lerr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		switch {
		case info.IsDir() && (strings.HasPrefix(name, "pre-v") || strings.HasPrefix(name, "lancedb.old.")):
			size, serr := maintenanceDirBytes(path)
			if serr != nil {
				return nil, serr
			}
			out = append(out, maintenanceLegacyArtifact{path: path, name: name, isDir: true, bytes: size})
		case info.Mode().IsRegular() && (strings.HasPrefix(name, "sean.exe.before-") || strings.HasPrefix(name, "sean.db.before-")):
			out = append(out, maintenanceLegacyArtifact{path: path, name: name, isDir: false, bytes: info.Size()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

type maintenanceLegacyArtifact struct {
	path  string
	name  string
	isDir bool
	bytes int64
}

func (a maintenanceLegacyArtifact) kind() string {
	if a.isDir {
		return "dir"
	}
	return "file"
}

// maintenanceDirBytes sums regular file sizes below root without following
// symlinks.
func maintenanceDirBytes(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// maintenanceBackupVerdict is the result of verifying the newest managed
// backup before legacy cleanup.
type maintenanceBackupVerdict struct {
	OK             bool
	Path           string
	Reason         string
	Size           int64
	ModTime        time.Time
	Gzip           bool
	SettingChecked bool
	SettingRaw     string
}

// maintenanceVerifyRecentBackup selects the newest managed backup in
// <DataDir>/backups and verifies the archive fully (gzip CRC + SQLite
// quick_check) and its freshness (mtime within maintenanceLegacyBackupMaxAge).
// When the current database is readable the backup_last_success_at setting is
// also required to be fresh; when it cannot be opened the file checks alone
// decide and the skipped setting check is printed.
func maintenanceVerifyRecentBackup(ctx context.Context, cfg config.Config, now time.Time, out io.Writer) maintenanceBackupVerdict {
	verdict := maintenanceBackupVerdict{}
	backupsDir := filepath.Join(cfg.DataDir, "backups")
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			verdict.Reason = fmt.Sprintf("backup directory %s does not exist", backupsDir)
			fmt.Fprintf(out, "backup check: FAILED: %s\n", verdict.Reason)
			return verdict
		}
		verdict.Reason = fmt.Sprintf("cannot read backup directory %s: %v", backupsDir, err)
		fmt.Fprintf(out, "backup check: FAILED: %s\n", verdict.Reason)
		return verdict
	}
	type candidate struct {
		name string
		path string
		info os.FileInfo
	}
	cands := []candidate{}
	for _, entry := range entries {
		if !maintenanceBackupNameRE.MatchString(entry.Name()) {
			continue
		}
		path := filepath.Join(backupsDir, entry.Name())
		info, lerr := os.Lstat(path)
		if lerr != nil || !info.Mode().IsRegular() {
			continue
		}
		cands = append(cands, candidate{name: entry.Name(), path: path, info: info})
	}
	if len(cands) == 0 {
		verdict.Reason = fmt.Sprintf("no managed backup (sean-YYYYMMDDTHHMMSSZ.db[.gz]) in %s", backupsDir)
		fmt.Fprintf(out, "backup check: FAILED: %s\n", verdict.Reason)
		return verdict
	}
	// Newest by the canonical filename timestamp; backup pruning uses the same
	// ordering.
	sort.Slice(cands, func(i, j int) bool { return cands[i].name > cands[j].name })
	newest := cands[0]
	verdict.Path = newest.path
	verdict.Size = newest.info.Size()
	verdict.ModTime = newest.info.ModTime()
	fmt.Fprintf(out, "backup check: newest managed backup %s (bytes=%d, modified=%s, age=%s)\n",
		newest.path, verdict.Size, verdict.ModTime.UTC().Format(time.RFC3339), now.Sub(verdict.ModTime).Round(time.Second))

	isGzip, verr := maintenanceValidateBackupArchive(ctx, newest.path)
	verdict.Gzip = isGzip
	if verr != nil {
		verdict.Reason = fmt.Sprintf("newest backup %s is not a valid recent backup: %v", newest.path, verr)
		fmt.Fprintf(out, "backup check: FAILED: %s\n", verdict.Reason)
		return verdict
	}
	fmt.Fprintf(out, "backup check: archive verification passed (gzip=%t, gzip crc/complete decompress, sqlite quick_check=ok)\n", isGzip)
	age := now.Sub(verdict.ModTime)
	if age > maintenanceLegacyBackupMaxAge {
		verdict.Reason = fmt.Sprintf("newest backup %s was modified %s ago, older than %s", newest.path, age.Round(time.Second), maintenanceLegacyBackupMaxAge)
		fmt.Fprintf(out, "backup check: FAILED: %s\n", verdict.Reason)
		return verdict
	}
	fmt.Fprintf(out, "backup check: freshness passed (modified within %s)\n", maintenanceLegacyBackupMaxAge)

	checked, fresh, raw, reason := maintenanceBackupSettingFresh(ctx, cfg, now, out)
	verdict.SettingChecked = checked
	verdict.SettingRaw = raw
	if checked && !fresh {
		verdict.Reason = reason
		fmt.Fprintf(out, "backup check: FAILED: %s\n", verdict.Reason)
		return verdict
	}
	verdict.OK = true
	fmt.Fprintf(out, "backup check: OK (%s)\n", newest.path)
	return verdict
}

// maintenanceBackupSettingFresh checks backup_last_success_at when the current
// database can be opened. It returns checked=false (with a printed note) when
// the database is not a readable SQLite database, so file checks alone decide.
func maintenanceBackupSettingFresh(ctx context.Context, cfg config.Config, now time.Time, out io.Writer) (checked, fresh bool, raw, reason string) {
	if cfg.DBBackend != "sqlite" {
		fmt.Fprintf(out, "settings check: skipped (backup_last_success_at check only applies to the sqlite backend, got %q)\n", cfg.DBBackend)
		return false, false, "", ""
	}
	dbPath := cfg.SQLitePath
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintf(out, "settings check: skipped (database %s is not readable: %v); relying on file verification\n", dbPath, err)
		return false, false, "", ""
	}
	st, err := store.Open(ctx, cfg)
	if err != nil {
		fmt.Fprintf(out, "settings check: skipped (cannot open database: %v); relying on file verification\n", err)
		return false, false, "", ""
	}
	defer st.Close()
	raw, ok, err := st.GetSetting(ctx, maintenanceBackupLastSuccessKey)
	if err != nil {
		fmt.Fprintf(out, "settings check: skipped (cannot read %s: %v); relying on file verification\n", maintenanceBackupLastSuccessKey, err)
		return false, false, "", ""
	}
	if !ok || strings.TrimSpace(raw) == "" {
		reason = fmt.Sprintf("setting %s is missing", maintenanceBackupLastSuccessKey)
		fmt.Fprintf(out, "settings check: FAILED: %s\n", reason)
		return true, false, "", reason
	}
	raw = strings.TrimSpace(raw)
	ts, perr := time.Parse(time.RFC3339Nano, raw)
	if perr != nil {
		reason = fmt.Sprintf("setting %s=%q is not a valid timestamp: %v", maintenanceBackupLastSuccessKey, raw, perr)
		fmt.Fprintf(out, "settings check: FAILED: %s\n", reason)
		return true, false, raw, reason
	}
	age := now.Sub(ts)
	if age > maintenanceLegacyBackupMaxAge {
		reason = fmt.Sprintf("setting %s=%s is %s old, older than %s", maintenanceBackupLastSuccessKey, raw, age.Round(time.Second), maintenanceLegacyBackupMaxAge)
		fmt.Fprintf(out, "settings check: FAILED: %s\n", reason)
		return true, false, raw, reason
	}
	fmt.Fprintf(out, "settings check: %s=%s is fresh (within %s)\n", maintenanceBackupLastSuccessKey, raw, maintenanceLegacyBackupMaxAge)
	return true, true, raw, ""
}

// maintenanceValidateBackupArchive verifies a managed backup the same way
// service.RestoreBackup validates a restore source: gzip streams must
// decompress fully with a valid CRC/trailer, and the decompressed SQLite file
// must pass PRAGMA quick_check. Verification happens on a temporary copy so
// the backup archive itself is never modified.
func maintenanceValidateBackupArchive(ctx context.Context, path string) (bool, error) {
	in, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("open backup: %w", err)
	}
	defer in.Close()
	var magic [2]byte
	n, readErr := io.ReadFull(in, magic[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return false, fmt.Errorf("read backup: %w", readErr)
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return false, fmt.Errorf("rewind backup: %w", err)
	}
	isGzip := strings.HasSuffix(strings.ToLower(path), ".gz") || (n == 2 && magic[0] == 0x1f && magic[1] == 0x8b)

	tmp, err := os.CreateTemp("", "sean-maintenance-backup-*.db")
	if err != nil {
		return isGzip, fmt.Errorf("create verification temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
		_ = os.Remove(tmpPath + "-journal")
	}()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
		}
	}()
	if isGzip {
		zr, zerr := gzip.NewReader(in)
		if zerr != nil {
			return true, fmt.Errorf("not a valid gzip stream: %w", zerr)
		}
		written, copyErr := io.Copy(tmp, zr)
		closeErr := zr.Close()
		if copyErr != nil {
			return true, fmt.Errorf("decompress gzip backup: %w", copyErr)
		}
		if closeErr != nil {
			return true, fmt.Errorf("finish gzip backup: %w", closeErr)
		}
		if written == 0 {
			return true, errors.New("decompressed backup is empty")
		}
	} else {
		written, copyErr := io.Copy(tmp, in)
		if copyErr != nil {
			return false, fmt.Errorf("read backup: %w", copyErr)
		}
		if written == 0 {
			return false, errors.New("backup is empty")
		}
	}
	if err := tmp.Close(); err != nil {
		return isGzip, fmt.Errorf("close verification temp file: %w", err)
	}
	cleanup = false

	db, err := sql.Open("sqlite", tmpPath)
	if err != nil {
		return isGzip, fmt.Errorf("open sqlite verification copy: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return isGzip, fmt.Errorf("sqlite quick_check: %w", err)
	}
	var results []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			return isGzip, fmt.Errorf("sqlite quick_check: %w", err)
		}
		results = append(results, line)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return isGzip, fmt.Errorf("sqlite quick_check: %w", err)
	}
	_ = rows.Close()
	if len(results) != 1 || strings.TrimSpace(results[0]) != "ok" {
		return isGzip, fmt.Errorf("sqlite quick_check failed: %s", strings.Join(results, "; "))
	}
	return isGzip, nil
}

// maintenanceWriteLegacyAudit records legacy_cleanup on the current database
// (opening store may migrate schema, which is acceptable for this maintenance
// command). Returns an error when the database cannot be opened or written so
// the caller can warn; deletion has already succeeded at this point.
func maintenanceWriteLegacyAudit(ctx context.Context, cfg config.Config, detail string) error {
	if cfg.DBBackend == "sqlite" {
		if _, err := os.Stat(cfg.SQLitePath); err != nil {
			return fmt.Errorf("database %s is not readable: %w", cfg.SQLitePath, err)
		}
	}
	st, err := store.Open(ctx, cfg)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()
	return maintenanceAudit(ctx, st, "legacy_cleanup", "storage", "legacy", detail)
}

// ---------------------------------------------------------------------------
// index rebuild
// ---------------------------------------------------------------------------

// maintenanceIndexMeta is the JSON contract stored in the index_meta setting.
type maintenanceIndexMeta struct {
	EmbeddingModel string `json:"embedding_model"`
	EmbeddingDim   int    `json:"embedding_dim"`
	SchemaVersion  int    `json:"schema_version"`
	BuiltAt        string `json:"built_at"`
	LastRebuildAt  string `json:"last_rebuild_at"`
}

// maintenanceRebuildProgress is the JSON contract stored in the
// embedding_rebuild_progress setting.
type maintenanceRebuildProgress struct {
	Phase     string `json:"phase"`
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	StartedAt string `json:"started_at"`
	Error     string `json:"error"`
}

func maintenanceIndexMetaJSON(model string, dim int, now string) (string, error) {
	b, err := json.Marshal(maintenanceIndexMeta{
		EmbeddingModel: model,
		EmbeddingDim:   dim,
		SchemaVersion:  maintenanceSchemaVersion,
		BuiltAt:        "",
		LastRebuildAt:  now,
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func maintenanceProgressJSON(phase string, done, total int, startedAt, errText string) (string, error) {
	b, err := json.Marshal(maintenanceRebuildProgress{
		Phase:     phase,
		Done:      done,
		Total:     total,
		StartedAt: startedAt,
		Error:     errText,
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// maintenanceSetSettings writes settings in order, failing on the first error.
func maintenanceSetSettings(ctx context.Context, st *store.Store, pairs [][2]string) error {
	for _, p := range pairs {
		if err := st.SetSetting(ctx, p[0], p[1]); err != nil {
			return fmt.Errorf("set setting %s: %w", p[0], err)
		}
	}
	return nil
}

// maintenanceDeleteSetting removes a setting. DELETE is used (rather than an
// empty value) for index_state_baseline_v1 because the baseline marker is
// presence-based.
func maintenanceDeleteSetting(ctx context.Context, st *store.Store, key string) error {
	query := "DELETE FROM settings WHERE key = ?"
	if st.Backend == "postgres" {
		query = "DELETE FROM settings WHERE key = $1"
	}
	if _, err := st.DB.ExecContext(ctx, query, key); err != nil {
		return fmt.Errorf("delete setting %s: %w", key, err)
	}
	return nil
}

func runMaintenanceIndex(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if len(args) == 0 {
		fmt.Fprint(deps.errOut, maintenanceIndexUsage)
		return errors.New("maintenance index: missing subcommand (expected rebuild)")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(deps.out, maintenanceIndexUsage)
		return nil
	case "rebuild":
		return runMaintenanceIndexRebuild(ctx, args[1:], cfg, deps)
	default:
		fmt.Fprintf(deps.errOut, "sean maintenance index: unknown subcommand %q\n\n", args[0])
		fmt.Fprint(deps.errOut, maintenanceIndexUsage)
		return fmt.Errorf("maintenance index: unknown subcommand %q", args[0])
	}
}

func runMaintenanceIndexRebuild(ctx context.Context, args []string, cfg *config.Config, deps maintenanceDeps) error {
	if maintenanceHasHelp(args) {
		fmt.Fprint(deps.out, maintenanceIndexRebuildUsage)
		return nil
	}
	fs := flag.NewFlagSet("sean maintenance index rebuild", flag.ContinueOnError)
	fs.SetOutput(deps.errOut)
	fs.Usage = func() { fmt.Fprint(deps.errOut, maintenanceIndexRebuildUsage) }
	reembed := fs.Bool("reembed", false, "recompute DB embeddings and version snapshots before rebuilding the index")
	batchSize := fs.Int("batch-size", maintenanceDefaultBatchSize, "rows per embedding batch")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("maintenance index rebuild: %w", err)
	}
	if fs.NArg() > 0 {
		fmt.Fprint(deps.errOut, maintenanceIndexRebuildUsage)
		return fmt.Errorf("maintenance index rebuild: unexpected argument %q", fs.Arg(0))
	}
	if *batchSize <= 0 {
		fmt.Fprintf(deps.errOut, "sean maintenance index rebuild: --batch-size must be > 0, got %d\n", *batchSize)
		fmt.Fprint(deps.errOut, maintenanceIndexRebuildUsage)
		return fmt.Errorf("maintenance index rebuild: --batch-size must be > 0, got %d", *batchSize)
	}
	c, err := maintenanceLoadConfig(cfg)
	if err != nil {
		return fmt.Errorf("maintenance index rebuild: %w", err)
	}
	if err := deps.checkStopped(ctx, c); err != nil {
		return fmt.Errorf("maintenance index rebuild: %w", err)
	}
	st, err := store.Open(ctx, c)
	if err != nil {
		return fmt.Errorf("maintenance index rebuild: open database: %w", err)
	}
	defer st.Close()
	// Saved model-provider settings (WebUI) override environment defaults, the
	// same way the server applies them before creating the worker/service.
	c, err = service.ApplyStoredModelConfig(ctx, st, c)
	if err != nil {
		return fmt.Errorf("maintenance index rebuild: apply stored model config: %w", err)
	}
	model := strings.TrimSpace(c.EmbeddingModel)
	dim := c.EmbeddingDim
	if dim <= 0 {
		return fmt.Errorf("maintenance index rebuild: embedding dimension must be > 0, got %d", dim)
	}
	newEmbedder := deps.newEmbedder
	if newEmbedder == nil {
		newEmbedder = func(cfg config.Config) (embedding.Embedder, error) {
			return embedding.NewFromConfig(embedding.Config{
				APIBase: cfg.EmbeddingAPIURL,
				APIKey:  cfg.EmbeddingAPIKey,
				Model:   cfg.EmbeddingModel,
				Dim:     cfg.EmbeddingDim,
			})
		}
	}
	emb, err := newEmbedder(c)
	if err != nil {
		return fmt.Errorf("maintenance index rebuild: create embedder: %w", err)
	}
	mode := "index"
	if *reembed {
		mode = "reembed"
	}
	fmt.Fprintf(deps.out, "index rebuild: mode=%s target_model=%s target_dim=%d batch_size=%d\n", mode, model, dim, *batchSize)

	// ----- Preflight: nothing is modified before these checks pass. -----
	var liveTotal, versionTotal int
	if *reembed {
		probe := emb.Embed(maintenancePreflightText)
		if probe == nil {
			return errors.New("maintenance index rebuild: embedding preflight failed: the provider returned no vector for the target model; no data or state was changed")
		}
		if len(probe) != dim {
			return fmt.Errorf("maintenance index rebuild: embedding preflight returned dimension %d, but the configured embedding dimension is %d; no data or state was changed", len(probe), dim)
		}
		fmt.Fprintf(deps.out, "preflight: embedding provider available, dimension=%d\n", len(probe))
	} else {
		liveTotal, versionTotal, err = st.CountChunksNeedingEmbedding(ctx, model, dim)
		if err != nil {
			return fmt.Errorf("maintenance index rebuild: count chunks needing embedding: %w", err)
		}
		if liveTotal+versionTotal > 0 {
			return fmt.Errorf("maintenance index rebuild: database contains %d live chunk(s) and %d version snapshot chunk(s) whose embedding model/dim does not match model=%q dim=%d; rerun with --reembed", liveTotal, versionTotal, model, dim)
		}
		fmt.Fprintf(deps.out, "preflight: all DB chunks match model=%s dim=%d\n", model, dim)
	}
	if *reembed {
		liveTotal, versionTotal, err = st.CountChunksNeedingEmbedding(ctx, model, dim)
		if err != nil {
			return fmt.Errorf("maintenance index rebuild: count chunks needing embedding: %w", err)
		}
	}
	startedAt := deps.now().UTC().Format(time.RFC3339Nano)
	var liveDone, versionDone int
	done := 0
	total := liveTotal + versionTotal
	if *reembed {
		fmt.Fprintf(deps.out, "target model=%s dim=%d: %d live + %d version snapshot chunk(s) to re-embed\n", model, dim, liveTotal, versionTotal)
	}

	// markFailed persists embedding_status=failed, the progress error, the
	// last error and the embedding_rebuild_failed audit, then returns an error
	// wrapping cause. Rows already updated stay updated so a rerun can resume.
	markFailed := func(phase string, doneCount, totalCount int, cause error) error {
		errText := cause.Error()
		progress, perr := maintenanceProgressJSON(phase, doneCount, totalCount, startedAt, errText)
		stateErr := error(nil)
		if perr != nil {
			stateErr = perr
		} else {
			stateErr = maintenanceSetSettings(ctx, st, [][2]string{
				{maintenanceEmbeddingStatusSetting, "failed"},
				{maintenanceEmbeddingNeedSetting, "true"},
				{maintenanceEmbeddingProgSetting, progress},
				{maintenanceEmbeddingErrSetting, errText},
			})
		}
		detail := fmt.Sprintf("mode=%s phase=%s model=%s dim=%d done=%d total=%d error=%s", mode, phase, model, dim, doneCount, totalCount, errText)
		auditErr := maintenanceAudit(ctx, st, "embedding_rebuild_failed", "embedding", "index", detail)
		wrapped := fmt.Errorf("embedding rebuild failed: %w", cause)
		if stateErr != nil {
			wrapped = errors.Join(wrapped, fmt.Errorf("record failed rebuild state: %w", stateErr))
		}
		if auditErr != nil {
			wrapped = errors.Join(wrapped, fmt.Errorf("record embedding_rebuild_failed audit: %w", auditErr))
		}
		return wrapped
	}

	// ----- DB recompute (only with --reembed). -----
	if *reembed {
		progress, perr := maintenanceProgressJSON("db", 0, total, startedAt, "")
		if perr != nil {
			return fmt.Errorf("maintenance index rebuild: %w", perr)
		}
		if err := maintenanceSetSettings(ctx, st, [][2]string{
			{maintenanceEmbeddingStatusSetting, "rebuilding"},
			{maintenanceEmbeddingNeedSetting, "true"},
			{maintenanceEmbeddingProgSetting, progress},
			{maintenanceEmbeddingErrSetting, ""},
		}); err != nil {
			return fmt.Errorf("maintenance index rebuild: initialize rebuild progress: %w", err)
		}
		fmt.Fprintf(deps.out, "db recompute: progress %d/%d\n", done, total)

		embedRow := func(content, label string) ([]float32, error) {
			vec := emb.Embed(content)
			if vec == nil {
				return nil, fmt.Errorf("embed %s: embedding provider returned no vector", label)
			}
			if len(vec) != dim {
				return nil, fmt.Errorf("embed %s: expected dimension %d, got %d", label, dim, len(vec))
			}
			out := make([]float32, len(vec))
			for i, v := range vec {
				out[i] = float32(v)
			}
			return out, nil
		}
		writeProgress := func() error {
			p, jerr := maintenanceProgressJSON("db", done, total, startedAt, "")
			if jerr != nil {
				return jerr
			}
			if err := st.SetSetting(ctx, maintenanceEmbeddingProgSetting, p); err != nil {
				return fmt.Errorf("write embedding_rebuild_progress: %w", err)
			}
			return nil
		}

		for {
			rows, lerr := st.ListLiveChunksNeedingEmbedding(ctx, model, dim, *batchSize)
			if lerr != nil {
				return markFailed("db", done, total, fmt.Errorf("list live chunks needing embedding: %w", lerr))
			}
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				vec, eerr := embedRow(row.Content, "live chunk "+row.ID)
				if eerr != nil {
					return markFailed("db", done, total, eerr)
				}
				if uerr := st.UpdateLiveChunkEmbedding(ctx, row.ID, vec, model, dim); uerr != nil {
					return markFailed("db", done, total, fmt.Errorf("update live chunk %s: %w", row.ID, uerr))
				}
				done++
				liveDone++
			}
			if perr := writeProgress(); perr != nil {
				return markFailed("db", done, total, perr)
			}
			fmt.Fprintf(deps.out, "db recompute: progress %d/%d (live done=%d version done=%d)\n", done, total, liveDone, versionDone)
		}
		for {
			rows, lerr := st.ListVersionChunksNeedingEmbedding(ctx, model, dim, *batchSize)
			if lerr != nil {
				return markFailed("db", done, total, fmt.Errorf("list version chunks needing embedding: %w", lerr))
			}
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				label := fmt.Sprintf("version chunk %s v%d[%d]", row.KnowledgeID, row.Version, row.ChunkIndex)
				vec, eerr := embedRow(row.Content, label)
				if eerr != nil {
					return markFailed("db", done, total, eerr)
				}
				if uerr := st.UpdateVersionChunkEmbedding(ctx, row.KnowledgeID, row.Version, row.ChunkIndex, vec, model, dim); uerr != nil {
					return markFailed("db", done, total, fmt.Errorf("update %s: %w", label, uerr))
				}
				done++
				versionDone++
			}
			if perr := writeProgress(); perr != nil {
				return markFailed("db", done, total, perr)
			}
			fmt.Fprintf(deps.out, "db recompute: progress %d/%d (live done=%d version done=%d)\n", done, total, liveDone, versionDone)
		}
	}

	// ----- Index rebuild (both modes). -----
	now := deps.now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	failIndex := func(cause error) error {
		if *reembed {
			return markFailed("db", done, total, cause)
		}
		return markFailed("baseline", 0, 0, cause)
	}
	renamedPath := ""
	if lpath := strings.TrimSpace(c.LanceDBPath); lpath != "" {
		if _, statErr := os.Lstat(lpath); statErr == nil {
			dest, uerr := maintenanceUniquePreRebuildPath(lpath, now)
			if uerr != nil {
				return failIndex(fmt.Errorf("choose LanceDB backup path: %w", uerr))
			}
			if rerr := os.Rename(lpath, dest); rerr != nil {
				return failIndex(fmt.Errorf("rename LanceDB directory %s to %s: %w", lpath, dest, rerr))
			}
			renamedPath = dest
			fmt.Fprintf(deps.out, "lancedb: renamed %s -> %s\n", lpath, dest)
		} else if errors.Is(statErr, os.ErrNotExist) {
			fmt.Fprintf(deps.out, "lancedb: %s does not exist; skipping rename\n", lpath)
		} else {
			return failIndex(fmt.Errorf("inspect LanceDB path %s: %w", lpath, statErr))
		}
	} else {
		fmt.Fprintln(deps.out, "lancedb: LANCEDB_PATH is empty; skipping rename")
	}

	cleared, err := st.ClearKnowledgeIndexState(ctx)
	if err != nil {
		return failIndex(fmt.Errorf("clear knowledge_index_state: %w", err))
	}
	if err := maintenanceDeleteSetting(ctx, st, maintenanceBaselineSetting); err != nil {
		return failIndex(fmt.Errorf("delete %s: %w", maintenanceBaselineSetting, err))
	}
	metaJSON, err := maintenanceIndexMetaJSON(model, dim, nowStr)
	if err != nil {
		return failIndex(fmt.Errorf("encode index_meta: %w", err))
	}
	baselineProgress, err := maintenanceProgressJSON("baseline_pending", 0, 0, nowStr, "")
	if err != nil {
		return failIndex(fmt.Errorf("encode embedding_rebuild_progress: %w", err))
	}
	if err := maintenanceSetSettings(ctx, st, [][2]string{
		{maintenanceIndexMetaSetting, metaJSON},
		{maintenanceEmbeddingStatusSetting, "rebuilding"},
		{maintenanceEmbeddingNeedSetting, "true"},
		{maintenanceEmbeddingProgSetting, baselineProgress},
		{maintenanceEmbeddingErrSetting, ""},
	}); err != nil {
		return failIndex(fmt.Errorf("write index rebuild settings: %w", err))
	}
	detail := fmt.Sprintf("mode=%s model=%s dim=%d live_done=%d version_done=%d renamed_path=%s", mode, model, dim, liveDone, versionDone, renamedPath)
	if err := maintenanceAudit(ctx, st, "embedding_rebuild_started", "embedding", "index", detail); err != nil {
		return fmt.Errorf("maintenance index rebuild: record embedding_rebuild_started audit: %w", err)
	}
	fmt.Fprintf(deps.out, "index state: cleared %d knowledge_index_state row(s); baseline marker removed\n", cleared)
	fmt.Fprintf(deps.out, "settings: index_meta model=%s dim=%d schema_version=%d; embedding_status=rebuilding; embedding_rebuild_progress.phase=baseline_pending\n", model, dim, maintenanceSchemaVersion)
	fmt.Fprintln(deps.out, "audit: embedding_rebuild_started recorded")
	fmt.Fprintln(deps.out, "Start SEAN now: reconcile will complete the LanceDB baseline and set embedding_status to ok.")
	fmt.Fprintln(deps.out, "请启动 SEAN，reconcile 将完成基线并把状态置为 ok。")
	return nil
}

// maintenanceUniquePreRebuildPath returns <base>.pre-rebuild-<UTC>, adding a
// numeric suffix when that path already exists.
func maintenanceUniquePreRebuildPath(base string, now time.Time) (string, error) {
	stem := base + ".pre-rebuild-" + now.UTC().Format(maintenanceBackupTimestampLayout)
	candidate := stem
	for i := 2; ; i++ {
		_, err := os.Lstat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		candidate = fmt.Sprintf("%s-%d", stem, i)
	}
}
