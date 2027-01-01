// Package api implements SEAN's HTTP API, MCP endpoint and embedded admin UI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/clientadapters"
	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/lifecycle"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
	"github.com/Jarcem/SEAN/internal/version"
)

const sessionCookie = "sean_session"

type Server struct {
	Svc               *service.Service
	St                *store.Store
	Cfg               config.Config
	Auth              *auth.Enforcer
	Sessions          *auth.SessionStore
	Mux               *http.ServeMux
	Metrics           *metricSet
	Lifecycle         *lifecycle.Lifecycle
	BootstrapAdminKey string // only kept in memory for tests/first-run tooling, never serialized
	// RestartFunc, when set by the process supervisor in cmd/sean, requests a
	// seamless self-restart for config changes that cannot apply in place
	// (model providers, storage backend/paths). API tests leave it nil.
	RestartFunc func(reason string)

	// Adapters supervises the optional client compatibility adapter services
	// (Antigravity, Muse Code). They are started/stopped manually via the
	// admin API / Web console and are never auto-started.
	Adapters *clientadapters.Manager

	// Input-boundary controls (M1.1-A R-06). keyLimiter is shared by the
	// authenticated HTTP API and MCP; adminLimiter is the single per-IP budget
	// shared by every adminHandler route; loginGuard locks an IP out after
	// repeated failed admin logins.
	keyLimiter   *keyLimiter
	adminLimiter *ipLimiter
	loginGuard   *loginFailureGuard

	// Persisted runtime-monitor cumulative counters (design §4.9). The mutex
	// serializes increments, retries and reset so reset cannot race a write-through.
	monitorCounterMu     sync.Mutex
	monitorCounterDirty  map[string]bool
	monitorCounterLogged map[string]bool
}

type ctxKey string

const principalKey ctxKey = "principal"

type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string   { return e.Message }
func badRequest(msg string) error   { return &apiError{400, "E4001", msg} }
func unauthorized(msg string) error { return &apiError{401, "E4011", msg} }
func forbidden(msg string) error    { return &apiError{403, "E4031", msg} }
func notFound(msg string) error     { return &apiError{404, "E4041", msg} }
func conflict(msg string) error     { return &apiError{409, "E4091", msg} }
func tooManyRequests(msg string) error {
	return &apiError{http.StatusTooManyRequests, "E4291", msg}
}

func New(ctx context.Context, svc *service.Service, st *store.Store, cfg config.Config) (*Server, error) {
	// Keep direct Config literals (tests, tools) on the documented defaults;
	// config.Load already applies the same values from SEAN_* environment vars.
	cfg = cfg.WithDefaults()
	acls, err := st.ListACLs(ctx)
	if err != nil {
		return nil, err
	}
	if len(acls) == 0 {
		_, err = st.EnsureDefaultACL(ctx)
		if err != nil {
			return nil, err
		}
		acls, _ = st.ListACLs(ctx)
	}
	ids := make([]string, 0, len(acls))
	for _, a := range acls {
		ids = append(ids, a.ID)
	}
	enf, err := auth.NewEnforcerWithDefaults(ids...)
	if err != nil {
		return nil, fmt.Errorf("create enforcer: %w", err)
	}
	// Dynamic role_binding rows are loaded after the preset role matrix so
	// persisted bindings take effect immediately at startup. Incremental CRUD
	// updates keep the enforcer in sync afterwards.
	bindings, err := loadRoleBindingRows(ctx, st)
	if err != nil {
		return nil, fmt.Errorf("load role bindings: %w", err)
	}
	if err := enf.ReplaceRoleBindings(bindings); err != nil {
		return nil, fmt.Errorf("load role bindings into enforcer: %w", err)
	}
	s := &Server{
		Svc: svc, St: st, Cfg: cfg, Auth: enf, Sessions: auth.NewSessionStore(0), Mux: http.NewServeMux(), Metrics: newMetricSet(),
		Adapters:             clientadapters.FromConfig(cfg),
		keyLimiter:           newKeyLimiter(cfg.KeyRateLimitQPS, cfg.KeyRateLimitBurst, cfg.KeyMaxConcurrent),
		adminLimiter:         newIPLimiter(time.Minute, cfg.AdminRateLimitPerMin),
		loginGuard:           newLoginFailureGuard(cfg.LoginMaxFailures, time.Duration(cfg.LoginLockSeconds)*time.Second),
		monitorCounterDirty:  map[string]bool{},
		monitorCounterLogged: map[string]bool{},
	}
	s.loadMonitorCounters(ctx)
	s.register()
	if err := s.ensureBootstrapAdmin(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.bumpMonitorCounter(r.Context(), "http_requests_total")
		start := time.Now()
		sw := &statusRecorder{ResponseWriter: w, status: 200}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		s.Mux.ServeHTTP(sw, r)
		durMs := float64(time.Since(start).Milliseconds())
		labels := map[string]string{"method": r.Method, "route": routeLabel(r), "status": strconv.Itoa(sw.status)}
		s.Metrics.IncLabeled("http_requests_total", labels)
		s.Metrics.ObserveHistogram("http_request_duration_ms", labels, durMs)
	})
}

// routeLabel returns the matched ServeMux route pattern for metrics. ServeMux
// records the pattern on the request before invoking the handler (Go 1.22+),
// so untrusted URL segments never become metric label values. The method is
// already a separate label, so it is stripped from r.Pattern; requests that
// match no pattern (404/405) fall into a single "unmatched" bucket.
func routeLabel(r *http.Request) string {
	pat := r.Pattern
	if pat == "" {
		return "unmatched"
	}
	if i := strings.IndexByte(pat, ' '); i >= 0 {
		pat = pat[i+1:]
	}
	if pat == "" {
		return "unmatched"
	}
	return pat
}

func (s *Server) ensureBootstrapAdmin(ctx context.Context) error {
	n, err := s.St.CountAPIKeys(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	acl, err := s.St.EnsureDefaultACL(ctx)
	if err != nil {
		return err
	}
	raw := s.Cfg.BootstrapKey
	if raw == "" {
		k, err := auth.GenerateAPIKey()
		if err != nil {
			return err
		}
		raw = k.Raw
	}
	h, err := auth.HashAPIKey(raw)
	if err != nil {
		return err
	}
	k := domainKey("admin", acl.ID, h)
	if err := s.St.InsertAPIKey(ctx, k); err != nil {
		return err
	}
	s.BootstrapAdminKey = raw
	if s.Cfg.BootstrapKey == "" {
		path := filepath.Join(s.Cfg.DataDir, "bootstrap_admin_key.txt")
		if err := os.MkdirAll(s.Cfg.DataDir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(raw+"\n"), 0o600); err != nil {
			return err
		}
		log.Printf("sean: bootstrap admin key written to %s (shown once; protect this file)", path)
	}
	return nil
}

func (s *Server) register() {
	s.Mux.HandleFunc("GET /health", s.handleHealth)
	s.Mux.HandleFunc("GET /ready", s.handleReady)
	s.Mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.Mux.HandleFunc("POST /api/admin/session", s.rateLimit(20, time.Minute, s.handleLogin))
	s.Mux.HandleFunc("DELETE /api/admin/session", s.handleLogout)
	s.Mux.HandleFunc("GET /api/admin/me", s.adminHandler(adminIdentityScope, s.handleMe))
	s.Mux.HandleFunc("GET /api/admin/api-keys", s.adminHandler(adminIAMScope, s.handleListKeys))
	s.Mux.HandleFunc("POST /api/admin/api-keys", s.adminHandler(adminIAMScope, s.handleCreateKey))
	s.Mux.HandleFunc("POST /api/admin/api-keys/{id}/revoke", s.adminHandler(adminIAMScope, s.handleRevokeKey))
	s.Mux.HandleFunc("PATCH /api/admin/api-keys/{id}", s.adminHandler(adminIAMScope, s.handlePatchKey))
	s.Mux.HandleFunc("GET /api/admin/role-bindings", s.adminHandler(adminIAMScope, s.handleListRoleBindings))
	s.Mux.HandleFunc("POST /api/admin/role-bindings", s.adminHandler(adminIAMScope, s.handleUpsertRoleBinding))
	s.Mux.HandleFunc("DELETE /api/admin/role-bindings/{id}", s.adminHandler(adminIAMScope, s.handleDeleteRoleBinding))
	s.Mux.HandleFunc("GET /api/admin/acl-policies", s.adminHandler(adminIAMScope, s.handleListACLs))
	s.Mux.HandleFunc("POST /api/admin/acl-policies", s.adminHandler(adminIAMScope, s.handleCreateACL))
	s.Mux.HandleFunc("GET /api/sources", s.authHandler(s.handleListSources))
	s.Mux.HandleFunc("POST /api/sources/import", s.rateLimit(30, time.Minute, s.authHandler(s.handleImport)))
	s.Mux.HandleFunc("GET /api/sources/imports/{id}", s.authHandler(s.handleGetImportJob))
	s.Mux.HandleFunc("POST /api/sources/{id}/reindex", s.authHandler(s.handleReindex))
	s.Mux.HandleFunc("GET /api/knowledge", s.authHandler(s.handleListKnowledge))
	s.Mux.HandleFunc("GET /api/knowledge/{id}", s.authHandler(s.handleGetKnowledge))
	s.Mux.HandleFunc("POST /api/knowledge", s.authHandler(s.handlePropose))
	s.Mux.HandleFunc("DELETE /api/admin/knowledge/{id}", s.adminHandler(adminKnowledgePublishScope, s.handleDeleteKnowledge))
	s.Mux.HandleFunc("POST /api/knowledge/{id}", s.adminHandler(adminKnowledgePublishScope, s.handleCorrectKnowledge))
	s.Mux.HandleFunc("PATCH /api/admin/knowledge/{id}", s.adminHandler(adminKnowledgePublishScope, s.handleEditKnowledge))
	// R-04 knowledge version rollback: rollback is a publish-scoped mutation;
	// version history is a read-scoped admin read.
	s.Mux.HandleFunc("POST /api/admin/knowledge/{id}/rollback", s.adminHandler(adminKnowledgePublishScope, s.handleRollbackKnowledge))
	s.Mux.HandleFunc("GET /api/admin/knowledge/{id}/versions", s.adminHandler(adminKnowledgeReadScope, s.handleListKnowledgeVersions))
	s.Mux.HandleFunc("GET /api/config/update-check", s.adminHandler(adminConfigReadScope, s.handleGetUpdateCheckConfig))
	s.Mux.HandleFunc("POST /api/config/update-check", s.adminHandler(adminConfigWriteScope, s.handleSetUpdateCheckConfig))
	s.Mux.HandleFunc("GET /api/config/mvp", s.adminScopeIfAdmin(adminConfigReadScope, s.handleGetMVPConfig))
	s.Mux.HandleFunc("POST /api/config/mvp", s.adminHandler(adminConfigWriteScope, s.handleSetMVPConfig))
	s.Mux.HandleFunc("GET /api/config/activation", s.adminScopeIfAdmin(adminConfigReadScope, s.handleGetActivation))
	s.Mux.HandleFunc("POST /api/config/activation", s.adminHandler(adminConfigWriteScope, s.handleSetActivation))
	s.Mux.HandleFunc("GET /api/config/experiment", s.adminHandler(adminConfigReadScope, s.handleGetExperiment))
	s.Mux.HandleFunc("POST /api/config/experiment", s.adminHandler(adminConfigWriteScope, s.handleSetExperiment))
	s.Mux.HandleFunc("GET /api/config/models", s.adminHandler(adminConfigReadScope, s.handleGetModelConfig))
	s.Mux.HandleFunc("POST /api/config/models", s.adminHandler(adminConfigWriteScope, s.handleSetModelConfig))
	s.Mux.HandleFunc("GET /api/config/storage", s.adminHandler(adminConfigReadScope, s.handleGetStorageConfig))
	s.Mux.HandleFunc("POST /api/config/storage", s.adminHandler(adminConfigWriteScope, s.handleSetStorageConfig))
	s.Mux.HandleFunc("GET /api/config/governance", s.adminHandler(adminConfigReadScope, s.handleGetGovernanceConfig))
	s.Mux.HandleFunc("POST /api/config/governance", s.adminHandler(adminConfigWriteScope, s.handleSetGovernanceConfig))
	s.Mux.HandleFunc("GET /api/config/distill-consistency", s.adminHandler(adminConfigReadScope, s.handleGetDistillConsistencyConfig))
	s.Mux.HandleFunc("POST /api/config/distill-consistency", s.adminHandler(adminConfigWriteScope, s.handleSetDistillConsistencyConfig))
	s.Mux.HandleFunc("GET /api/config/taxonomy-replan", s.adminHandler(adminConfigReadScope, s.handleGetTaxonomyReplanConfig))
	s.Mux.HandleFunc("POST /api/config/taxonomy-replan", s.adminHandler(adminConfigWriteScope, s.handleSetTaxonomyReplanConfig))
	s.Mux.HandleFunc("GET /api/config/operations", s.adminHandler(adminConfigReadScope, s.handleGetOperationsConfig))
	s.Mux.HandleFunc("POST /api/config/operations", s.adminHandler(adminConfigWriteScope, s.handleSetOperationsConfig))
	s.Mux.HandleFunc("GET /api/config/archive", s.adminHandler(adminConfigReadScope, s.handleGetArchiveConfig))
	s.Mux.HandleFunc("POST /api/config/archive", s.adminHandler(adminConfigWriteScope, s.handleSetArchiveConfig))
	s.Mux.HandleFunc("GET /api/config/wiki-plans", s.adminHandler(adminConfigReadScope, s.handleGetWikiPlans))
	s.Mux.HandleFunc("POST /api/config/wiki-plans", s.adminHandler(adminConfigWriteScope, s.handleSetWikiPlan))
	s.Mux.HandleFunc("DELETE /api/config/wiki-plans/{domain}", s.adminHandler(adminConfigWriteScope, s.handleDeleteWikiPlan))
	s.Mux.HandleFunc("GET /api/audit", s.adminHandler(adminAuditReadScope, s.handleAudit))
	s.Mux.HandleFunc("GET /api/review/tickets", s.adminHandler(adminKnowledgeReadScope, s.handleListTickets))
	s.Mux.HandleFunc("GET /api/activation/traces", s.adminHandler(adminKnowledgeReadScope, s.handleListTraces))
	s.Mux.HandleFunc("GET /api/admin/monitor", s.adminHandler(adminKnowledgeReadScope, s.handleMonitor))
	s.Mux.HandleFunc("POST /api/admin/monitor/reset", s.adminHandler(adminSystemMaintainScope, s.handleMonitorReset))
	// Lightweight embedding index state for the WebUI global status banner.
	// Identity-only admin scope: any authenticated admin may read it.
	s.Mux.HandleFunc("GET /api/admin/system-status", s.adminHandler(adminIdentityScope, s.handleSystemStatus))
	s.Mux.HandleFunc("GET /api/admin/adapters", s.adminHandler(adminIdentityScope, s.handleListAdapters))
	s.Mux.HandleFunc("POST /api/admin/adapters/{name}/start", s.adminHandler(adminSystemMaintainScope, s.handleStartAdapter))
	s.Mux.HandleFunc("POST /api/admin/adapters/{name}/stop", s.adminHandler(adminSystemMaintainScope, s.handleStopAdapter))
	s.Mux.HandleFunc("POST /api/admin/backup", s.adminHandler(adminSystemMaintainScope, s.handleBackup))
	s.Mux.HandleFunc("DELETE /api/admin/sessions/{session_id}", s.adminHandler(adminSystemMaintainScope, s.handleDeleteSession))
	s.Mux.HandleFunc("GET /api/admin/wiki", s.adminHandler(adminKnowledgeReadScope, s.handleListWiki))
	s.Mux.HandleFunc("GET /api/admin/wiki/{id}", s.adminHandler(adminKnowledgeReadScope, s.handleGetWiki))
	s.Mux.HandleFunc("POST /api/admin/wiki/{id}/rollback", s.adminHandler(adminKnowledgePublishScope, s.handleRollbackWiki))
	s.Mux.HandleFunc("POST /api/admin/wiki/{id}/edit", s.adminHandler(adminKnowledgePublishScope, s.handleEditWiki))
	s.Mux.HandleFunc("POST /api/admin/wiki/reconcile", s.adminHandler(adminSystemMaintainScope, s.handleReconcileWiki))
	s.Mux.HandleFunc("GET /api/admin/wiki/drafts", s.adminHandler(adminKnowledgeReadScope, s.handleListWikiDrafts))
	s.Mux.HandleFunc("GET /api/admin/wiki/drafts/{id}", s.adminHandler(adminKnowledgeReadScope, s.handleGetWikiDraft))
	s.Mux.HandleFunc("POST /api/admin/wiki/drafts/{id}/apply", s.adminHandler(adminKnowledgePublishScope, s.handleApplyWikiDraft))
	s.Mux.HandleFunc("POST /api/admin/wiki/drafts/{id}/approve", s.adminHandler(adminKnowledgePublishScope, s.handleApproveWikiDraft))
	s.Mux.HandleFunc("POST /api/admin/wiki/drafts/{id}/reject", s.adminHandler(adminKnowledgePublishScope, s.handleRejectWikiDraft))
	// Wiki-M impact analysis and complete patch model. Impact is read-only;
	// patch generation accepts either the knowledge publish or system maintain
	// scope (design §10); patch rollback is a publish-scoped mutation.
	s.Mux.HandleFunc("GET /api/admin/wiki/impact", s.adminHandler(adminKnowledgeReadScope, s.handleWikiImpact))
	s.Mux.HandleFunc("POST /api/admin/wiki/impact", s.adminHandler(adminKnowledgeReadScope, s.handleWikiImpactPost))
	s.Mux.HandleFunc("POST /api/admin/wiki/patches/generate", s.adminHandlerAny([]adminScope{adminKnowledgePublishScope, adminSystemMaintainScope}, s.handleGenerateWikiPatch))
	s.Mux.HandleFunc("POST /api/admin/wiki/patches/{id}/rollback", s.adminHandler(adminKnowledgePublishScope, s.handleRollbackWikiPatch))
	s.Mux.HandleFunc("POST /api/admin/wiki/drafts/{id}/rollback", s.adminHandler(adminKnowledgePublishScope, s.handleRollbackWikiPatch))
	s.Mux.HandleFunc("POST /api/review/tickets/{id}/approve", s.adminHandler(adminKnowledgeApproveScope, s.handleDecideTicket))
	s.Mux.HandleFunc("GET /api/admin/activation/weights", s.adminHandler(adminKnowledgeReadScope, s.handleExportActivationWeights))
	// SNN-V2/V3: feedback learning config, manual knowledge links and graph health.
	s.Mux.HandleFunc("GET /api/config/activation-feedback", s.adminHandler(adminConfigReadScope, s.handleGetActivationFeedbackConfig))
	s.Mux.HandleFunc("POST /api/config/activation-feedback", s.adminHandler(adminConfigWriteScope, s.handleSetActivationFeedbackConfig))
	s.Mux.HandleFunc("POST /api/admin/knowledge/{id}/links", s.adminHandler(adminKnowledgePublishScope, s.handleAddKnowledgeLink))
	s.Mux.HandleFunc("DELETE /api/admin/knowledge/{id}/links/{target}", s.adminHandler(adminKnowledgePublishScope, s.handleRemoveKnowledgeLink))
	s.Mux.HandleFunc("GET /api/admin/knowledge/{id}/links", s.adminHandler(adminKnowledgeReadScope, s.handleListKnowledgeLinks))
	s.Mux.HandleFunc("GET /api/admin/activation/graph-health", s.adminHandler(adminKnowledgeReadScope, s.handleActivationGraphHealth))
	s.Mux.HandleFunc("POST /api/admin/activation/graph-health", s.adminHandler(adminKnowledgeReadScope, s.handleActivationGraphHealth))
	s.Mux.HandleFunc("POST /api/admin/activation/weights/import", s.adminHandler(adminSystemMaintainScope, s.handleImportActivationWeights))
	s.Mux.HandleFunc("GET /api/admin/conflicts", s.adminHandler(adminKnowledgeReadScope, s.handleListConflicts))
	s.Mux.HandleFunc("POST /api/admin/error-citation/reviews", s.adminHandler(adminKnowledgeApproveScope, s.handleSubmitErrorCitationReview))
	s.Mux.HandleFunc("GET /api/admin/error-citation/reviews", s.adminHandler(adminKnowledgeReadScope, s.handleListErrorCitationReviews))
	s.Mux.HandleFunc("GET /api/admin/knowledge/{id}/classification", s.adminHandler(adminKnowledgeReadScope, s.handleGetClassification))
	s.Mux.HandleFunc("POST /api/admin/knowledge/{id}/classification/replan", s.adminHandler(adminKnowledgePublishScope, s.handleReclassifyKnowledge))
	s.Mux.HandleFunc("PATCH /api/admin/knowledge/{id}/classification", s.adminHandler(adminKnowledgePublishScope, s.handleCorrectClassification))
	s.Mux.HandleFunc("POST /api/admin/conflicts/{id}/resolve", s.adminHandler(adminKnowledgeApproveScope, s.handleResolveConflict))
	s.Mux.HandleFunc("POST /api/admin/knowledge/{id}/conflict/recheck", s.adminHandler(adminKnowledgePublishScope, s.handleRecheckKnowledgeConflicts))
	s.Mux.HandleFunc("POST /api/review/tickets/{id}/reject", s.adminHandler(adminKnowledgeApproveScope, s.handleDecideTicket))
	s.Mux.HandleFunc("POST /api/events/turn-concluded", s.authHandler(s.handleTurnEvent))
	s.Mux.HandleFunc("POST /api/search/feedback", s.authHandler(s.handleSearchFeedback))
	s.Mux.HandleFunc("GET /api/agent/guide", s.handleAgentGuide)
	// Agent HTTP entrypoints: dedicated per-IP fixed-window limits on search,
	// recall and wiki-hint (E4291/429). Selftest and turn are not rate-limited.
	s.Mux.HandleFunc("POST /api/agent/search", s.rateLimit(AgentSearchRateLimitPerMinute, AgentRateLimitWindow, s.authHandler(s.handleAgentSearch)))
	s.Mux.HandleFunc("POST /api/agent/recall", s.rateLimit(AgentRecallRateLimitPerMinute, AgentRateLimitWindow, s.authHandler(s.handleAgentRecall)))
	s.Mux.HandleFunc("POST /api/agent/selftest", s.authHandler(s.handleAgentSelftest))
	s.Mux.HandleFunc("POST /api/agent/wiki-hint", s.rateLimit(AgentWikiHintRateLimitPerMinute, AgentRateLimitWindow, s.authHandler(s.handleWikiHint)))
	s.Mux.HandleFunc("POST /api/agent/turn", s.authHandler(s.handleAgentTurn))
	s.Mux.HandleFunc("GET /api/admin/experiments/report", s.adminHandler(adminKnowledgeReadScope, s.handleExperimentReport))
	s.registerMCP()
	s.registerWeb()
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"status": "ok", "service": "sean", "version": version.Version})
}
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	state := "READY"
	reason := ""
	if s.Lifecycle != nil {
		st, rsn, _, _ := s.Lifecycle.Snapshot()
		state = string(st)
		reason = rsn
		if !st.Ready() {
			writeJSON(w, 503, map[string]any{"status": "not_ready", "state": state, "reason": reason})
			return
		}
	}
	if err := s.St.DB.PingContext(r.Context()); err != nil {
		writeError(w, &apiError{503, "E5031", "database not ready"})
		return
	}
	schemaVersion, _ := s.St.SchemaVersion(r.Context())
	writeJSON(w, 200, map[string]any{"status": "ready", "state": state, "reason": reason, "db_backend": s.St.Backend, "search_backend": s.Cfg.SearchBackend, "schema_version": schemaVersion})
}

func (s *Server) authHandler(next func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(r)
		if err != nil {
			s.writeAuthError(w, err)
			return
		}
		// Per-key budget: authentication runs first so invalid credentials
		// never consume a valid key's tokens or concurrency slot.
		release, ok := s.acquireKeySlot(w, p)
		if !ok {
			return
		}
		defer release()
		next(w, r, p)
	}
}

// adminHandler wraps an admin-only handler with the shared per-IP admin budget
// and then the common authHandler. The per-key limiter is therefore applied
// exactly once (inside authHandler), never double-counted here.
func (s *Server) adminHandler(scope adminScope, next func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
	authed := s.authHandler(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		if !p.IsGlobalAdmin() {
			writeError(w, forbidden("admin role required"))
			return
		}
		if !s.allowsAdminScope(p, scope) {
			writeError(w, forbidden("api key scope does not permit this admin operation"))
			return
		}
		next(w, r, p)
	})
	if s.adminLimiter == nil {
		return authed
	}
	return s.withIPLimiter(s.adminLimiter, authed)
}
func (s *Server) writeAuthError(w http.ResponseWriter, err error) {
	writeError(w, unauthorized("invalid or missing credentials"))
	_ = err
}
func (s *Server) authenticate(r *http.Request) (auth.Principal, error) {
	if raw := bearer(r); raw != "" {
		return s.authenticateKey(r.Context(), raw)
	}
	if raw := strings.TrimSpace(r.Header.Get("X-API-Key")); raw != "" {
		return s.authenticateKey(r.Context(), raw)
	}
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		if sess, ok := s.Sessions.Get(c.Value); ok && !sess.Expired(time.Now()) && sess.Principal.IsActive(time.Now()) {
			return sess.Principal, nil
		}
	}
	return auth.Principal{}, errors.New("missing credentials")
}
func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}
func (s *Server) authenticateKey(ctx context.Context, raw string) (auth.Principal, error) {
	fp := auth.Fingerprint(raw)
	cands, err := s.St.FindAPIKeysByFingerprint(ctx, fp)
	if err != nil {
		return auth.Principal{}, err
	}
	for _, k := range cands {
		ok, err := auth.VerifyAPIKey(raw, k.KeyHash)
		if err != nil || !ok {
			continue
		}
		p := auth.PrincipalFromAPIKey(k)
		if !p.IsActive(time.Now()) {
			return auth.Principal{}, errors.New("inactive or expired key")
		}
		// Load the key's dynamic role_binding rows on every authentication so
		// bindings affect authorization immediately without a restart.
		bindings, err := s.St.ListRoleBindingsBySubject(ctx, p.Subject())
		if err != nil {
			return auth.Principal{}, err
		}
		p.Bindings = bindings
		_ = s.St.TouchAPIKey(ctx, k.ID)
		return p, nil
	}
	return auth.Principal{}, errors.New("invalid api key")
}
func (s *Server) can(p auth.Principal, obj, act, tool string) bool {
	if s.canInDomain(p, p.ACLPolicyID, obj, act, tool) {
		return true
	}
	// A dynamic role binding may be the only place the principal holds a role
	// in another ACL domain. Read/search/feedback callers filter each object
	// through allowedACLIDs (which honors bindings); other actions remain
	// scoped to the key's own ACL so a binding in another domain can never
	// authorize a write into the base ACL. Feedback follows search so a search
	// performed in a bound ACL can be fed back.
	if act == auth.ActionSearch || act == auth.ActionRead || act == auth.ActionFeedback {
		for _, dom := range p.BindingDomains() {
			if s.canInDomain(p, dom, obj, act, tool) {
				return true
			}
		}
	}
	return false
}

// canAnyDomain evaluates permission across the key's own ACL and every explicit
// binding domain without restricting the action to read/search. Callers that
// accept a target ACL (source import/reindex) use it as a coarse gate before
// checking the exact target with sourceACLAllowed; handlers that write to the
// key's own ACL keep using can() so a binding elsewhere can never authorize a
// write into the base ACL.
func (s *Server) canAnyDomain(p auth.Principal, obj, act, tool string) bool {
	if s.canInDomain(p, p.ACLPolicyID, obj, act, tool) {
		return true
	}
	for _, dom := range p.BindingDomains() {
		if s.canInDomain(p, dom, obj, act, tool) {
			return true
		}
	}
	return false
}

// canInDomain evaluates the scope ∩ Casbin authorization for exactly one ACL
// domain. For read/search operations it also requires a concrete readable ACL
// domain, matching the prefilter behavior of allowedACLIDs.
func (s *Server) canInDomain(p auth.Principal, dom, obj, act, tool string) bool {
	ok, err := s.Auth.Allowed(p, dom, obj, act, tool)
	if err != nil || !ok {
		return false
	}
	// Read/search operations must also resolve to a concrete allowed ACL
	// domain. Without this an unauthorized principal (or one whose ACL row is
	// missing) would pass an empty ACL filter to the search backend, which
	// LanceDB treats as "no ACL restriction". Write-only actions (propose,
	// etc.) are not gated here because they target the key's own ACL directly.
	if !p.IsGlobalAdmin() && (act == auth.ActionSearch || act == auth.ActionRead) {
		return len(s.allowedACLIDs(p)) > 0
	}
	return true
}

// allowedACLIDs returns the ACL policy domains whose knowledge p may read.
// Global admin principals (admin base role or a global admin binding) see
// every ACL. Non-admin principals are confined to their own ACL plus the
// explicit ACL domains named by their dynamic role bindings (AllowedDomains
// enforces both confinement and binding roles), and the result is fail-closed:
// on a lookup or authorization error, or when no ACL is authorized, it returns
// an empty list instead of falling back to the key's own ACLPolicyID (which
// could be empty and be stripped into an unfiltered LanceDB query). Callers
// must treat an empty list as "no readable ACL", never as "no ACL filter";
// search paths are additionally gated by can().
func (s *Server) allowedACLIDs(p auth.Principal) []string {
	acls, err := s.St.ListACLs(context.Background())
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(acls))
	for _, a := range acls {
		ids = append(ids, a.ID)
	}
	if p.IsGlobalAdmin() {
		return ids
	}
	allowed, err := s.Auth.AllowedDomains(p, "knowledge/*", []string{"search", "read"}, ids)
	if err != nil {
		return nil
	}
	return allowed
}
func containsString(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
func domainNow() string                { return domain.Now() }
func domainNewID(prefix string) string { return domain.NewID(prefix) }
func domainKey(name, aclID, hash string) domain.APIKey {
	now := domainNow()
	return domain.APIKey{ID: domainNewID("key"), KeyHash: hash, Name: name, Owner: "system", Role: "admin", ACLPolicyID: aclID, Status: "active", Scopes: []string{"*"}, CreatedAt: now}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, err error) {
	var ae *apiError
	if !errors.As(err, &ae) {
		ae = &apiError{500, "E5001", err.Error()}
	}
	writeJSON(w, ae.Status, map[string]any{"error": map[string]any{"code": ae.Code, "message": ae.Message}})
}
func readJSON(r *http.Request, dst any) error {
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return badRequest("Content-Type must be application/json")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		return badRequest("invalid JSON: " + err.Error())
	}
	return nil
}
