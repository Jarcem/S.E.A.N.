// Command sean runs the SEAN shared-memory server (HTTP + MCP) or an MCP stdio bridge.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Jarcem/SEAN/internal/api"
	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/lifecycle"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
	seanversion "github.com/Jarcem/SEAN/internal/version"
	"github.com/Jarcem/SEAN/internal/worker"
)

const version = seanversion.Version

func main() {
	if err := run(); err != nil {
		log.Fatalf("sean: %v", err)
	}
}

func run() error {
	// Offline maintenance subcommands reuse the same binary (design §13.1):
	// `sean maintenance db vacuum|backup restore|legacy|index rebuild ...`.
	// Handle them before flag.Parse so their own flags are parsed by the
	// maintenance dispatcher and the server flags stay unchanged.
	if len(os.Args) > 1 && os.Args[1] == "maintenance" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runMaintenance(ctx, os.Args[2:])
	}
	stdio := flag.Bool("stdio", false, "run as an MCP stdio server (requires SEAN_API_KEY)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("sean", version)
		return nil
	}

	lc := lifecycle.New()
	_ = lc.Set(lifecycle.StateValidating, "config loaded")
	cfg := config.Load()
	if applied, err := config.ApplyStoredStorageConfig(cfg); err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	} else {
		cfg = applied
	}
	if err := cfg.Validate(); err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}
	_ = lc.Set(lifecycle.StateInitializing, "config valid")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg)
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}
	defer st.Close()

	// Saved model-provider settings (edited from the Web console) override the
	// environment defaults before the worker and service are created.
	cfg, err = service.ApplyStoredModelConfig(ctx, st, cfg)
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}

	wp, err := startWorker(ctx, cfg)
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}
	if wp != nil {
		defer wp.Stop()
	}

	svc, err := service.New(ctx, st, cfg)
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}

	srv, err := api.New(ctx, svc, st, cfg)
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}
	// Optional client compatibility adapters are manual-only: nothing starts
	// here, but any adapter an admin started is stopped with the server. The
	// explicit StopAll in performAutoRestart covers the exec handoff where
	// defers do not run.
	defer srv.Adapters.StopAll()
	// Persisted monitor counters retry failed write-throughs every 5s and are
	// flushed on graceful shutdown / before a seamless auto-restart.
	go srv.RunMonitorCounterRetry(ctx)
	defer srv.FlushMonitorCounters(context.Background())
	srv.Lifecycle = lc
	restartCh := make(chan string, 1)
	srv.RestartFunc = func(reason string) {
		select {
		case restartCh <- reason:
		default:
			log.Printf("sean: auto-restart already requested; ignoring %s", reason)
		}
	}
	svc.AttachMetrics(srv.Metrics)
	// A seamless self-restart hands active admin sessions to the replacement
	// process. Sessions for keys missing/inactive in the newly opened database
	// are dropped (see restoreRestartSessions).
	if nonce := consumeRestartNonce(); nonce != "" {
		restoreRestartSessions(ctx, st, srv.Sessions, cfg.DataDir, nonce)
	}
	cleanupStaleRestartSessions(cfg.DataDir)
	_ = lc.Set(lifecycle.StateReady, "server initialized")

	// The stdio bridge only serves MCP (search/propose/feedback) for a local
	// agent session. It must not boot the scheduler or enqueue maintenance
	// jobs (reconcile, retention, backups, ...), which belong to the long-lived
	// HTTP service. MCP does not depend on the scheduler: service-side enqueue
	// helpers fall back to a goroutine when no scheduler is attached, and none
	// of the MCP tools enqueue jobs. The worker still starts above when the
	// search backend is LanceDB, because stdio search needs it.
	if *stdio {
		raw := os.Getenv("SEAN_API_KEY")
		if raw == "" {
			return errors.New("SEAN_API_KEY is required with -stdio")
		}
		p, err := srv.AuthenticateRawKey(ctx, raw)
		if err != nil {
			return fmt.Errorf("stdio authentication: %w", err)
		}
		mcpServer := srv.NewMCPServer(p)
		log.Printf("sean %s MCP stdio ready", version)
		if err := mcpServer.Run(ctx, &mcp.StdioTransport{}); err != nil {
			return fmt.Errorf("mcp stdio: %w", err)
		}
		return nil
	}

	exec, err := setupScheduler(ctx, st, svc, schedulerBootstrapHooks{})
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}
	exec.Start(ctx)
	defer exec.Stop()

	// GitHub Release update check: run immediately at startup and then once an
	// hour in the background. Failures are reported in the monitor and never
	// block or stop the service. stdio mode returns above and never checks.
	startUpdateChecker(ctx, svc)

	ln, err := openHTTPListener(cfg.Addr)
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}
	h := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("sean %s listening on %s (db=%s search=%s)", version, ln.Addr(), st.Backend, cfg.SearchBackend)
		errCh <- h.Serve(ln)
	}()

	// performAutoRestart drains HTTP, stops background workers, persists active
	// admin sessions for handoff, closes the store and replaces the process
	// image. On Unix the duplicated listener fd is inherited so connections
	// queue in the kernel instead of being refused while the new process starts.
	performAutoRestart := func(reason string) {
		log.Printf("sean: auto-restart requested (%s)", reason)
		_ = lc.Set(lifecycle.StateDraining, "auto-restart: "+reason)
		stop() // stop signal context / update checker before teardown
		listenerFile, lerr := dupListenerForExec(ln)
		if lerr != nil {
			log.Printf("sean: listener handoff unavailable (%v); replacement will rebind %s", lerr, cfg.Addr)
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if serr := h.Shutdown(shutdownCtx); serr != nil {
			_ = h.Close()
		}
		cancel()
		_ = lc.Set(lifecycle.StateStopping, "auto-restart")
		exec.Stop()
		if wp != nil {
			_ = wp.Stop()
		}
		srv.Adapters.StopAll()
		nonce := ""
		if n, nerr := newRestartNonce(); nerr == nil {
			if werr := writeRestartSessions(cfg.DataDir, n, srv.Sessions); werr == nil {
				nonce = n
			} else {
				log.Printf("sean: could not persist admin sessions for auto-restart: %v", werr)
			}
		} else {
			log.Printf("sean: could not create auto-restart handoff nonce: %v", nerr)
		}
		_ = st.InsertAudit(context.Background(), domain.AuditEvent{
			ID: domain.NewID("aud"), TS: domain.Now(), Actor: "system", ActorType: "system",
			Action: "auto_restart", ResourceType: "service", ResourceID: "default", Decision: "allow",
			Detail: fmt.Sprintf("reason=%s listener_handoff=%t sessions_handoff=%t", reason, listenerFile != nil, nonce != ""),
		})
		srv.FlushMonitorCounters(context.Background())
		_ = st.Close()
		extra := map[string]string{}
		if nonce != "" {
			extra[restartHandoffEnv] = nonce
		}
		if listenerFile != nil {
			extra[listenerFDEnv] = listenerFDValue(listenerFile)
		}
		env := restartEnv(extra)
		_ = lc.Set(lifecycle.StateStopped, "restarting")
		if rerr := execRestartProcess(env); rerr != nil {
			if listenerFile != nil {
				_ = listenerFile.Close()
			}
			if nonce != "" {
				_ = os.Remove(restartSessionsPath(cfg.DataDir, nonce))
			}
			log.Fatalf("sean: auto-restart failed after %s: %v", reason, rerr)
		}
	}
	select {
	case reason := <-restartCh:
		performAutoRestart(reason)
		return nil
	case <-ctx.Done():
		_ = lc.Set(lifecycle.StateDraining, "shutdown requested")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = lc.Set(lifecycle.StateStopping, "shutting down")
		_ = h.Shutdown(shutdownCtx)
		_ = lc.Set(lifecycle.StateStopped, "stopped")
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// schedulerBootstrapHooks lets tests observe the scheduler startup sequence
// without changing production behavior (Stage is nil in production).
type schedulerBootstrapHooks struct {
	Stage func(stage string)
}

func (h schedulerBootstrapHooks) step(stage string) {
	if h.Stage != nil {
		h.Stage(stage)
	}
}

// setupScheduler wires the scheduler store, registrations, one-time legacy
// migration and executor in the order required by the storage-growth design:
//
//	NewStore (tables/columns/normal indexes)
//	-> register oneshot + periodic jobs
//	-> ConsolidateLegacyPeriodic
//	-> EnsurePeriodic
//	-> EnsurePeriodicConstraint (partial unique index last)
//
// Execution starts only after this returns; main calls exec.Start(ctx).
func setupScheduler(ctx context.Context, st *store.Store, svc *service.Service, hooks schedulerBootstrapHooks) (*scheduler.Executor, error) {
	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		return nil, err
	}
	hooks.step("store_ready")
	svc.AttachScheduler(jobs)

	cfg := scheduler.ConfigFromEnv()
	// Both knobs are read at runtime: the run-history switch on every claim
	// and periodic failure callbacks for audit/alert consumption.
	cfg.RunHistoryEnabled = func(ctx context.Context) bool {
		ops, err := svc.LoadOperationsConfig(ctx)
		if err != nil {
			return true
		}
		return ops.SchedulerRunHistoryEnabled
	}
	cfg.OnPeriodicFailure = func(ctx context.Context, job scheduler.Job, cause error) {
		if err := svc.RecordSchedulerPeriodicFailure(ctx, job, cause); err != nil {
			log.Printf("scheduler: record periodic failure for %s: %v", job.ID, err)
		}
	}
	exec := scheduler.NewExecutor(jobs, cfg)
	exec.Register("source_import", func(ctx context.Context, payload json.RawMessage) error {
		var p service.ImportJobPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return svc.ProcessImportJob(ctx, p.JobID)
	})
	exec.Register("distillation", func(ctx context.Context, payload json.RawMessage) error {
		var p service.DistillTaskPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return svc.ProcessDistillationTask(ctx, p.TaskID)
	})
	registerPeriodicJobs(exec, svc)
	hooks.step("periodic_registered")

	now := time.Now().UTC()
	ops, err := svc.LoadOperationsConfig(ctx)
	if err != nil {
		ops = service.DefaultOperationsConfig()
	}
	retentionDays := ops.SchedulerRetentionDays
	if retentionDays <= 0 {
		retentionDays = service.DefaultOperationsConfig().SchedulerRetentionDays
	}
	terminalBefore := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	cleanupRes, err := jobs.ConsolidateLegacyPeriodic(ctx, exec.PeriodicTypes(), now, scheduler.WithTerminalBefore(terminalBefore))
	if err != nil {
		return nil, fmt.Errorf("scheduler: consolidate legacy periodic jobs: %w", err)
	}
	hooks.step("legacy_consolidated")
	if _, err := jobs.EnsurePeriodic(ctx, exec.PeriodicTypes(), now); err != nil {
		return nil, fmt.Errorf("scheduler: ensure periodic jobs: %w", err)
	}
	hooks.step("periodic_ensured")
	if err := jobs.EnsurePeriodicConstraint(ctx); err != nil {
		return nil, fmt.Errorf("scheduler: ensure periodic constraint: %w", err)
	}
	hooks.step("constraint_ensured")
	if err := svc.RecordSchedulerLegacyCleanup(ctx, cleanupRes); err != nil {
		log.Printf("scheduler: record legacy cleanup audit: %v", err)
	}
	if cleanupRes.DeletedLegacyRows > 0 || cleanupRes.PrunedTerminalRows > 0 || cleanupRes.CreatedPeriodicRows > 0 {
		log.Printf("scheduler: legacy cleanup deleted=%d periodic_created=%d periodic_kept=%d terminal_pruned=%d",
			cleanupRes.DeletedLegacyRows, cleanupRes.CreatedPeriodicRows, cleanupRes.KeptPeriodicRows, cleanupRes.PrunedTerminalRows)
	}
	hooks.step("ready")
	return exec, nil
}

// registerPeriodicJobs registers the periodic job types with their handlers and
// runtime interval readers. New periodic types are added by registering another
// PeriodicSpec; EnsurePeriodic and ConsolidateLegacyPeriodic derive their type
// list from this registry.
func registerPeriodicJobs(exec *scheduler.Executor, svc *service.Service) {
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "reconcile",
		Interval: svc.EffectiveReconcileInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.ReconcileIndex(ctx)
			return err
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "promote_observations",
		Interval: svc.EffectivePromoteInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.PromoteObservations(ctx)
			return err
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "activation_maintenance",
		Interval: svc.EffectiveActivationMaintenanceInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.RunActivationMaintenance(ctx)
			return err
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "retention",
		Interval: svc.EffectiveRetentionInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.RunRetention(ctx)
			return err
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "expire_knowledge",
		Interval: svc.EffectiveExpireInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.ExpireKnowledge(ctx)
			return err
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "wiki_reconcile",
		Interval: svc.EffectiveWikiReconcileInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.ReconcileWiki(ctx)
			return err
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "backup",
		Interval: svc.EffectiveBackupInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.RunScheduledBackup(ctx)
			return err
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "alert_eval",
		Interval: svc.EffectiveAlertInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			return svc.RunAlertEvaluation(ctx, "system")
		},
	})
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "wiki_maintenance",
		Interval: svc.WikiMaintenancePollInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := svc.RunWikiMaintenance(ctx)
			return err
		},
	})
	// LanceDB compaction/version cleanup (§5.3.4): single-row periodic job whose
	// interval and wait bound are read from OperationsConfig at runtime.
	exec.RegisterPeriodic(scheduler.PeriodicSpec{
		Type:     "lance_maintenance",
		Interval: svc.EffectiveVectorMaintenanceInterval,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			return svc.RunLanceMaintenance(ctx)
		},
	})
}

// startUpdateChecker schedules the startup + periodic update check from the
// persisted service config (editable in the admin UI; environment variables
// provide defaults when no saved config exists). It runs immediately at
// startup when enabled, then once per configured interval (default 60 minutes).
// When disabled it polls the config every 30 seconds so enabling it in the Web
// UI takes effect without a restart. stdio mode never calls this function.
func startUpdateChecker(ctx context.Context, svc *service.Service) {
	go func() {
		disabledLogged := false
		runNow := true
		for {
			if ctx.Err() != nil {
				return
			}
			cfg, err := svc.LoadUpdateCheckConfig(ctx)
			if err != nil {
				log.Printf("sean update check config error (using defaults): %v", err)
				cfg = service.DefaultUpdateCheckConfig()
			}
			if !cfg.Enabled {
				if !disabledLogged {
					log.Printf("sean update check disabled (configured in admin UI or SEAN_UPDATE_CHECK_ENABLED)")
					disabledLogged = true
				}
				select {
				case <-ctx.Done():
					return
				case <-svc.UpdateCheckConfigChanged():
					// Config was saved; the API handler already triggered an
					// immediate check when enabling, so just retire the old
					// timer and reload the config.
					runNow = false
					continue
				case <-time.After(30 * time.Second):
					runNow = true
					continue
				}
			}
			disabledLogged = false
			if runNow {
				res, err := svc.RunUpdateCheck(ctx)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					log.Printf("sean update check failed: %v", err)
				} else if res.UpdateAvailable {
					log.Printf("sean update available: current %s, latest %s (%s)", res.CurrentVersion, res.LatestVersion, res.LatestURL)
				}
				runNow = false
			}
			wait := time.Duration(cfg.IntervalMinutes) * time.Minute
			if wait <= 0 {
				wait = time.Hour
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				runNow = true
			case <-svc.UpdateCheckConfigChanged():
				// Re-arm the timer with the newly saved interval. The API
				// save path already triggers the immediate check.
				timer.Stop()
				runNow = false
			}
		}
	}()
}

func startWorker(ctx context.Context, cfg config.Config) (*worker.Process, error) {
	if cfg.SearchBackend != "lancedb" {
		return nil, nil
	}
	pyPath := cfg.PythonPath
	if !filepath.IsAbs(pyPath) {
		if p, err := filepath.Abs(pyPath); err == nil {
			pyPath = p
		}
	}
	p, err := worker.Start(worker.Config{PythonCommand: cfg.PythonCommand, PythonPath: pyPath, Addr: cfg.WorkerAddr, DataDir: cfg.DataDir, CacheDir: cfg.CacheDir, LanceDBPath: cfg.LanceDBPath, EmbeddingDim: cfg.EmbeddingDim, Mode: cfg.WorkerMode})
	if err != nil {
		return nil, err
	}
	if err := p.WaitReady(ctx); err != nil {
		return nil, err
	}
	log.Printf("sean: docling/lancedb worker ready at %s", cfg.WorkerAddr)
	return p, nil
}
