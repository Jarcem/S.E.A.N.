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

	"github.com/Jarcem/S.E.A.N/internal/api"
	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/lifecycle"
	"github.com/Jarcem/S.E.A.N/internal/scheduler"
	"github.com/Jarcem/S.E.A.N/internal/service"
	"github.com/Jarcem/S.E.A.N/internal/store"
	seanversion "github.com/Jarcem/S.E.A.N/internal/version"
	"github.com/Jarcem/S.E.A.N/internal/worker"
)

const version = seanversion.Version

func main() {
	if err := run(); err != nil {
		log.Fatalf("sean: %v", err)
	}
}

func run() error {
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

	jobs, err := scheduler.NewStore(ctx, st)
	if err != nil {
		_ = lc.Set(lifecycle.StateFailed, err.Error())
		return err
	}
	svc.AttachScheduler(jobs)
	exec := scheduler.NewExecutor(jobs, scheduler.ConfigFromEnv())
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
	reconcileInterval := 5 * time.Minute
	if v := os.Getenv("SEAN_RECONCILE_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			reconcileInterval = d
		}
	}
	enqueueReconcile := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "reconcile", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(reconcileInterval)})
	}
	exec.Register("reconcile", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.ReconcileIndex(ctx); err != nil {
			return err
		}
		return enqueueReconcile()
	})
	_ = enqueueReconcile()
	promoteInterval := time.Minute
	if v := os.Getenv("SEAN_PROMOTE_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			promoteInterval = d
		}
	}
	enqueuePromote := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "promote_observations", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(promoteInterval)})
	}
	exec.Register("promote_observations", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.PromoteObservations(ctx); err != nil {
			return err
		}
		return enqueuePromote()
	})
	_ = enqueuePromote()
	activationMaintenanceInterval := time.Hour
	if v := os.Getenv("SEAN_ACTIVATION_MAINTENANCE_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			activationMaintenanceInterval = d
		}
	}
	enqueueActivationMaintenance := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "activation_maintenance", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(activationMaintenanceInterval)})
	}
	exec.Register("activation_maintenance", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.RunActivationMaintenance(ctx); err != nil {
			return err
		}
		return enqueueActivationMaintenance()
	})
	_ = enqueueActivationMaintenance()
	retentionInterval := 24 * time.Hour
	if v := os.Getenv("SEAN_RETENTION_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			retentionInterval = d
		}
	}
	enqueueRetention := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "retention", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(retentionInterval)})
	}
	exec.Register("retention", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.RunRetention(ctx); err != nil {
			return err
		}
		return enqueueRetention()
	})
	_ = enqueueRetention()
	expireInterval := time.Hour
	if v := os.Getenv("SEAN_EXPIRE_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			expireInterval = d
		}
	}
	enqueueExpire := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "expire_knowledge", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(expireInterval)})
	}
	exec.Register("expire_knowledge", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.ExpireKnowledge(ctx); err != nil {
			return err
		}
		return enqueueExpire()
	})
	_ = enqueueExpire()
	wikiReconcileInterval := time.Hour
	if v := os.Getenv("SEAN_WIKI_RECONCILE_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			wikiReconcileInterval = d
		}
	}
	enqueueWikiReconcile := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "wiki_reconcile", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(wikiReconcileInterval)})
	}
	exec.Register("wiki_reconcile", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.ReconcileWiki(ctx); err != nil {
			return err
		}
		return enqueueWikiReconcile()
	})
	_ = enqueueWikiReconcile()
	ops, _ := svc.LoadOperationsConfig(ctx)
	backupInterval := time.Duration(ops.BackupIntervalHours) * time.Hour
	if v := os.Getenv("SEAN_BACKUP_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			backupInterval = d
		}
	}
	enqueueBackup := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "backup", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(backupInterval)})
	}
	exec.Register("backup", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.RunScheduledBackup(ctx); err != nil {
			return err
		}
		return enqueueBackup()
	})
	_ = enqueueBackup()
	alertInterval := time.Duration(ops.AlertEvalSeconds) * time.Second
	if v := os.Getenv("SEAN_ALERT_EVAL_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			alertInterval = d
		}
	}
	enqueueAlert := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "alert_eval", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(alertInterval)})
	}
	exec.Register("alert_eval", func(ctx context.Context, payload json.RawMessage) error {
		if err := svc.RunAlertEvaluation(ctx, "system"); err != nil {
			return err
		}
		return enqueueAlert()
	})
	_ = enqueueAlert()
	wikiMaintenanceInterval := time.Hour
	if v := os.Getenv("SEAN_WIKI_MAINTENANCE_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			wikiMaintenanceInterval = d
		}
	}
	enqueueWikiMaintenance := func() error {
		return jobs.Enqueue(ctx, &scheduler.Job{Type: "wiki_maintenance", Payload: json.RawMessage("null"), Status: scheduler.StatusPending, NextRunAt: time.Now().Add(wikiMaintenanceInterval)})
	}
	exec.Register("wiki_maintenance", func(ctx context.Context, payload json.RawMessage) error {
		if _, err := svc.RunWikiMaintenance(ctx); err != nil {
			return err
		}
		return enqueueWikiMaintenance()
	})
	_ = enqueueWikiMaintenance()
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

// startUpdateChecker schedules the startup + periodic update check from the
// persisted service config (editable in the admin UI; environment variables
// provide defaults when no saved config exists). It runs immediately at
// startup when enabled, then once per configured interval (default 60 minutes).
// When disabled it polls the config every 30 seconds so enabling it in the Web
// UI takes effect without a restart. stdio mode never calls this function.
func startUpdateChecker(ctx context.Context, svc *service.Service) {
	go func() {
		disabledLogged := false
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
				case <-time.After(30 * time.Second):
					continue
				}
			}
			disabledLogged = false
			res, err := svc.RunUpdateCheck(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("sean update check failed: %v", err)
			} else if res.UpdateAvailable {
				log.Printf("sean update available: current %s, latest %s (%s)", res.CurrentVersion, res.LatestVersion, res.LatestURL)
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
