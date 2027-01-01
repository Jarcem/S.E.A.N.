package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/store"
	"github.com/Jarcem/SEAN/internal/version"
)

func nameCountMap(list []store.NameCount) map[string]int {
	m := make(map[string]int, len(list))
	for _, c := range list {
		m[c.Name] = c.Count
	}
	return m
}

func sumCounts(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// rateDivPtr returns n/d, or nil when the denominator is empty. Monitor
// payloads encode nil as JSON null so an empty denominator is never presented
// as a misleading 0% rate.
func rateDivPtr(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

// buildUsagePayload renders the AUC usage dashboard payload. Explicit raw
// counts and a denominators map are included so every rate is recomputable
// from the response; empty denominators become JSON null.
func buildUsagePayload(u domain.UsageStats, wh domain.WikiHintStats, whErr error, since string) map[string]any {
	whPayload := map[string]any{
		"window_days":                30,
		"window_since":               since,
		"search_lookahead_minutes":   wh.SearchLookaheadMinutes,
		"agent_turns":                wh.AgentTurns,
		"hint_events":                wh.HintEvents,
		"hinted_turns":               wh.HintedTurns,
		"hint_exposure_count":        wh.HintExposureCount,
		"hinted_turns_with_search":   wh.HintedTurnsWithSearch,
		"hint_adopted_exposures":     wh.HintAdoptedExposures,
		"adopted_knowledge":          wh.AdoptedKnowledge,
		"active_knowledge":           wh.ActiveKnowledge,
		"hint_id_linked_searches":    wh.HintIDLinkedSearches,
		"exact_attributed_turns":     wh.ExactAttributedTurns,
		"approx_fallback_turns":      wh.ApproxFallbackTurns,
		"attribution_mode":           wh.AttributionMode,
		"wiki_hint_turn_coverage":    rateDivPtr(wh.HintedTurns, wh.AgentTurns),
		"hint_to_search_rate":        rateDivPtr(wh.HintedTurnsWithSearch, wh.HintedTurns),
		"hint_to_adoption_rate":      rateDivPtr(wh.HintAdoptedExposures, wh.HintExposureCount),
		"knowledge_utilization_rate": rateDivPtr(wh.AdoptedKnowledge, wh.ActiveKnowledge),
		"attribution":                "exact-first: hint→search uses search_event.hint_id -> wiki_hint_event.id for the same session; hint→adoption uses hint_id -> search_event.id -> adopted search_feedback for knowledge in the hint. Same-session 30-minute lookahead fallback is approximate and applies only to hint events with no exact hint_id link (see attribution_mode/exact_attributed_turns/approx_fallback_turns).",
		"denominators": map[string]any{
			"wiki_hint_turn_coverage":    wh.AgentTurns,
			"hint_to_search_rate":        wh.HintedTurns,
			"hint_to_adoption_rate":      wh.HintExposureCount,
			"knowledge_utilization_rate": wh.ActiveKnowledge,
		},
	}
	if whErr != nil {
		whPayload["error"] = whErr.Error()
	}
	return map[string]any{
		"window_days":               30,
		"window_since":              since,
		"exclusion_rule":            "case-insensitive prefix exclusion: smoke-*, selftest*, eval-*",
		"excluded_session_prefixes": domain.ExcludedSessionPrefixes,
		"turn_conclusions":          u.TurnConclusions,
		"searches":                  u.Searches,
		"searches_with_session":     u.SearchesWithSession,
		"searches_without_session":  u.SearchesWithoutSession,
		"searches_with_results":     u.SearchesWithResults,
		"feedback_searches":         u.FeedbackSearches,
		"sessions_total":            u.SessionsWithTurn,
		"sessions_with_turn":        u.SessionsWithTurn,
		"sessions_with_search":      u.SessionsWithSearchAndTurn,
		"session_id_coverage":       rateDivPtr(u.SearchesWithSession, u.Searches),
		"search_task_coverage":      rateDivPtr(u.SessionsWithSearchAndTurn, u.SessionsWithTurn),
		"search_calls_per_turn":     rateDivPtr(u.Searches, u.TurnConclusions),
		"feedback_coverage_rate":    rateDivPtr(u.FeedbackSearches, u.SearchesWithResults),
		"denominators": map[string]any{
			"search_task_coverage":   u.SessionsWithTurn,
			"search_calls_per_turn":  u.TurnConclusions,
			"feedback_coverage_rate": u.SearchesWithResults,
			"session_id_coverage":    u.Searches,
		},
		"wiki_hint": whPayload,
	}
}

func (s *Server) handleMonitor(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ctx := r.Context()
	now := time.Now().UTC()
	out := map[string]any{"generated_at": now.Format(time.RFC3339)}

	// Service / lifecycle / worker readiness.
	svc := map[string]any{
		"db_backend":     s.St.Backend,
		"search_backend": s.Cfg.SearchBackend,
		"version":        version.Version,
	}
	if s.Lifecycle != nil {
		st, reason, _, started := s.Lifecycle.Snapshot()
		svc["state"] = string(st)
		svc["reason"] = reason
		svc["started_at"] = started.Format(time.RFC3339)
		svc["uptime_seconds"] = int64(time.Since(started).Seconds())
	}
	if v, err := s.St.SchemaVersion(ctx); err == nil {
		svc["schema_version"] = v
	}
	mc := s.Svc.ActiveModelConfig()
	embeddingProvider := "hash-fallback"
	if strings.TrimSpace(mc.EmbeddingAPIBase) != "" {
		embeddingProvider = "openai-compatible"
	}
	llmProvider := "deterministic"
	if strings.TrimSpace(mc.LLMAPIBase) != "" {
		llmProvider = "openai-compatible"
	}
	svc["embedding_provider"] = embeddingProvider
	svc["embedding_model"] = mc.EmbeddingModel
	svc["embedding_dim"] = mc.EmbeddingDim
	svc["llm_provider"] = llmProvider
	svc["llm_model"] = mc.LLMModel
	if s.Svc.Search != nil {
		if err := s.Svc.Search.Health(ctx); err != nil {
			svc["worker_ok"] = false
			svc["worker_error"] = err.Error()
		} else {
			svc["worker_ok"] = true
		}
	}
	out["service"] = svc

	// Embedding index state (design §5.2.5/§5.5.3): the same EmbeddingState
	// payload returned by GET /api/admin/system-status.
	if est, err := s.Svc.EmbeddingState(ctx); err == nil {
		out["system"] = map[string]any{"index": est}
	} else {
		out["system"] = map[string]any{"index": nil, "error": err.Error()}
	}

	out["metrics"] = s.Metrics.snapshot()
	out["metrics_reset_at"] = s.monitorCountersResetAt(ctx)

	// Knowledge asset counts.
	byStatus, _ := s.St.CountKnowledgeByStatus(ctx)
	byDomain, _ := s.St.CountKnowledgeByDomain(ctx)
	byProject, _ := s.St.CountKnowledgeByProject(ctx)
	chunks, _ := s.St.CountChunks(ctx)
	evidence, _ := s.St.CountEvidence(ctx)
	statusMap := nameCountMap(byStatus)
	out["knowledge"] = map[string]any{
		"total":      sumCounts(statusMap),
		"by_status":  statusMap,
		"by_domain":  nameCountMap(byDomain),
		"by_project": nameCountMap(byProject),
		"chunks":     chunks,
		"evidence":   evidence,
	}

	// LLM-Wiki published nodes (separate bare-Git store).
	if s.Svc.Wiki != nil {
		if nodes, err := s.Svc.Wiki.List(); err == nil {
			out["wiki"] = map[string]any{"nodes": len(nodes)}
		}
	}

	// Sources / import jobs.
	docs, _ := s.St.CountSourceDocuments(ctx)
	importJobs, _ := s.St.CountImportJobsByStatus(ctx)
	out["sources"] = map[string]any{"documents": docs, "jobs_by_status": nameCountMap(importJobs)}

	// Scheduler queue (optional table). Every scheduler read is best-effort so a
	// legacy database without the scheduler tables still renders the monitor
	// page instead of failing with a 500.
	schedJobs, schedErr := s.St.CountSchedulerJobsByStatus(ctx)
	pendingChains := map[string]int{}
	terminalRows := int64(0)
	periodicJobs := []map[string]any{}
	recentRuns := []map[string]any{}
	if s.Svc != nil {
		if m, err := s.Svc.SchedulerPendingChains(ctx); err == nil && m != nil {
			pendingChains = m
		}
		if n, err := s.Svc.SchedulerTerminalRows(ctx); err == nil {
			terminalRows = n
		}
		if jobs, err := s.Svc.SchedulerPeriodicJobs(ctx); err == nil {
			periodicJobs = schedulerPeriodicJobPayloads(jobs)
		}
		if runs, err := s.Svc.SchedulerRecentRuns(ctx, 50); err == nil {
			recentRuns = schedulerRunPayloads(runs)
		}
	}
	out["scheduler"] = map[string]any{
		"available":      schedErr == nil,
		"jobs_by_status": nameCountMap(schedJobs),
		"pending_chains": pendingChains,
		"periodic_jobs":  periodicJobs,
		"recent_runs":    recentRuns,
		"terminal_rows":  terminalRows,
	}

	// Storage observability (design §5.5.3): DB/backup/scheduler/index/LanceDB.
	out["storage"] = s.buildStoragePayload(ctx, now, pendingChains, terminalRows, recentRuns)

	// Quality gate review queue.
	review, _ := s.St.CountReviewTicketsByStatus(ctx)
	reviewMap := nameCountMap(review)
	out["review"] = map[string]any{"by_status": reviewMap, "open": reviewMap["open"]}

	// Observation window.
	due, _ := s.St.CountObservationDue(ctx, domainNow())
	out["observation"] = map[string]any{"observed": statusMap["observed"], "due": due}

	// SNN activation configuration, graph size and recent traces.
	act := map[string]any{}
	if acfg, err := s.St.GetActivationConfig(ctx, "global", "global"); err == nil {
		s.enrichActivation(&acfg)
		act["enabled"] = acfg.Enabled
		act["alpha"] = acfg.Alpha
		act["max_hops"] = acfg.MaxHops
		act["activation_threshold"] = acfg.Threshold
		act["edge_weight_scale"] = acfg.EdgeScale
		act["self_reinforcement_guard"] = acfg.SelfReinforcementGuard
		act["single_hop_reachable"] = acfg.SingleHopReachable
		act["reachability_warning"] = acfg.ReachabilityWarning
	}
	nodes, _ := s.St.CountActivationNodes(ctx)
	edges, _ := s.St.CountActivationEdges(ctx)
	act["nodes"] = nodes
	act["edges"] = edges
	act["traces"] = s.monitorTraces(ctx, 20)
	out["activation"] = act

	// Auto-publish circuit breaker.
	attempts, failures, open := s.Svc.GateState()
	out["gate"] = map[string]any{"attempts": attempts, "failures": failures, "open": open, "threshold": s.Svc.MVP.CircuitBreakerPct}

	// Same-session auto-publish circuit breakers (R-08).
	out["auto_publish_breaker"] = s.Svc.SessionBreakerMonitor(ctx)

	// Daily LLM distillation count/token/scope budgets (UTC day).
	out["distill_budget"] = s.Svc.DistillBudgetStatus(ctx)

	// API key statuses.
	keys, _ := s.St.CountAPIKeysByStatus(ctx)
	out["api_keys"] = map[string]any{"by_status": nameCountMap(keys)}

	// Last index reconciliation audit event.
	var reconcile any = nil
	if events, err := s.St.ListAudit(ctx, 200, 0); err == nil {
		for _, e := range events {
			if e.Action == "index_reconcile" {
				reconcile = map[string]any{"last_at": e.TS, "detail": e.Detail, "actor": e.Actor}
				break
			}
		}
	}
	out["reconcile"] = reconcile

	// Recent audit events for the overview timeline.
	audit := []map[string]any{}
	if events, err := s.St.ListAudit(ctx, 12, 0); err == nil {
		for _, e := range events {
			audit = append(audit, map[string]any{
				"ts": e.TS, "actor": e.Actor, "actor_type": e.ActorType, "action": e.Action,
				"resource_type": e.ResourceType, "resource_id": e.ResourceID, "decision": e.Decision, "detail": e.Detail,
			})
		}
	}
	out["recent_audit"] = audit

	// Search adoption feedback (last 30 days): adoption, activation-only noise,
	// feedback coverage and task outcomes.
	if fb, err := s.Svc.SearchFeedbackSummary(ctx, 30); err == nil {
		out["feedback"] = fb
	}

	// AUC usage dashboard (last 30 days; same window as feedback).
	since := now.AddDate(0, 0, -30).Format(time.RFC3339)
	if u, err := s.St.UsageStats(ctx, since); err == nil {
		wh, whErr := s.St.WikiHintStats(ctx, since, store.DefaultHintSearchLookahead)
		out["usage"] = buildUsagePayload(u, wh, whErr, since)
	} else {
		out["usage"] = map[string]any{"error": err.Error()}
	}

	// GitHub Release update-check status (startup + hourly background check).
	if upd, err := s.Svc.UpdateCheckStatus(ctx); err == nil {
		out["update"] = upd
	} else {
		out["update"] = map[string]any{"status": "error", "error": err.Error(), "current_version": version.Version}
	}

	writeJSON(w, 200, out)
}

func (s *Server) monitorTraces(ctx context.Context, limit int) []map[string]any {
	trs, err := s.St.ListActivationTraces(ctx, limit)
	if err != nil {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(trs))
	for _, t := range trs {
		var seeds, lits []string
		var pathSteps []json.RawMessage
		_ = json.Unmarshal([]byte(t.SeedIDs), &seeds)
		_ = json.Unmarshal([]byte(t.LitIDs), &lits)
		_ = json.Unmarshal([]byte(t.Path), &pathSteps)
		out = append(out, map[string]any{
			"trace_id": t.TraceID, "query": t.Query, "project_id": t.ProjectID,
			"knowledge_domain": t.KnowledgeDomain, "seed_count": len(seeds),
			"lit_count": len(lits), "path_count": len(pathSteps), "duration_ms": t.DurationMS,
			"weight_version": t.WeightVersion, "params": t.Params, "created_at": t.CreatedAt,
		})
	}
	return out
}

// schedulerPeriodicJobPayloads renders periodic scheduler rows for monitoring.
// The API field is job_type (the persisted scheduler column) so it matches the
// rest of the scheduler payloads (pending_chains, recent_runs).
func schedulerPeriodicJobPayloads(jobs []scheduler.Job) []map[string]any {
	out := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		leaseUntil := ""
		if j.LeaseUntil != nil {
			leaseUntil = j.LeaseUntil.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, map[string]any{
			"id":          j.ID,
			"job_type":    j.Type,
			"kind":        j.Kind,
			"status":      string(j.Status),
			"attempt":     j.Attempt,
			"last_error":  j.LastError,
			"next_run_at": formatSchedulerTimestamp(j.NextRunAt),
			"lease_until": leaseUntil,
			"created_at":  formatSchedulerTimestamp(j.CreatedAt),
			"updated_at":  formatSchedulerTimestamp(j.UpdatedAt),
		})
	}
	return out
}

// schedulerRunPayloads renders scheduler_run history rows newest-first as
// returned by the scheduler store.
func schedulerRunPayloads(runs []scheduler.Run) []map[string]any {
	out := make([]map[string]any, 0, len(runs))
	for _, r := range runs {
		finishedAt := ""
		if r.FinishedAt != nil {
			finishedAt = r.FinishedAt.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, map[string]any{
			"id":          r.ID,
			"job_type":    r.JobType,
			"kind":        r.Kind,
			"started_at":  formatSchedulerTimestamp(r.StartedAt),
			"finished_at": finishedAt,
			"status":      r.Status,
			"attempt":     r.Attempt,
			"error":       r.Error,
			"duration_ms": r.DurationMS,
		})
	}
	return out
}

func formatSchedulerTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// buildStoragePayload assembles the monitor `storage` block (design §5.5.3).
// Field names are part of the admin UI contract; keep them stable.
func (s *Server) buildStoragePayload(ctx context.Context, now time.Time, pendingChains map[string]int, terminalRows int64, recentRuns []map[string]any) map[string]any {
	if s.Svc == nil {
		return map[string]any{
			"db":        map[string]any{"backend": "", "path": "", "size_bytes": int64(0), "wal_bytes": int64(0), "shm_bytes": int64(0), "freelist_bytes": int64(0)},
			"backups":   map[string]any{"count": 0, "total_bytes": int64(0), "last_success_at": "", "keep": 0, "max_total_mb": 0},
			"scheduler": map[string]any{"pending_chains": pendingChains, "terminal_rows": terminalRows, "recent_runs": recentRuns},
			"index":     map[string]any{"dirty": 0, "stale": 0, "last_reconcile_at": ""},
			"lancedb":   s.lanceStoragePayload(ctx),
		}
	}
	db := s.Svc.DBFileStats(ctx)
	backups := s.Svc.BackupStorageStats(ctx)
	idx := s.Svc.IndexStorageStats(ctx, now)
	return map[string]any{
		"db":      db,
		"backups": backups,
		"scheduler": map[string]any{
			"pending_chains": pendingChains,
			"terminal_rows":  terminalRows,
			"recent_runs":    recentRuns,
		},
		"index": map[string]any{
			"dirty":             idx.Dirty,
			"stale":             idx.Stale,
			"last_reconcile_at": idx.LastReconcileAt,
		},
		"lancedb": s.lanceStoragePayload(ctx),
	}
}

// lanceStoragePayload maps the persisted LanceDB maintenance snapshot into the
// monitor payload. Missing/corrupt snapshots return zero values (and an error
// string when the stored snapshot cannot be parsed) with indices always [].
func (s *Server) lanceStoragePayload(ctx context.Context) map[string]any {
	out := map[string]any{
		"version":          int64(0),
		"rows":             int64(0),
		"deleted_rows":     int64(0),
		"fragments":        int64(0),
		"small_fragments":  int64(0),
		"total_bytes":      int64(0),
		"indices":          []string{},
		"fts_ready":        false,
		"last_maintenance": map[string]any{"at": "", "ok": false, "error": ""},
		"state":            "",
		"checked_at":       "",
		"error":            "",
	}
	if s.Svc == nil {
		return out
	}
	stats, found, err := s.Svc.VectorMaintenanceStats(ctx)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	if !found {
		return out
	}
	indices := stats.Indices
	if indices == nil {
		indices = []string{}
	}
	out["version"] = stats.Version
	out["rows"] = stats.Rows
	out["deleted_rows"] = stats.DeletedRows
	out["fragments"] = stats.Fragments
	out["small_fragments"] = stats.SmallFragments
	out["total_bytes"] = stats.TotalBytes
	out["indices"] = indices
	out["fts_ready"] = stats.FTSReady
	out["last_maintenance"] = map[string]any{
		"at":    stats.LastMaintenance.At,
		"ok":    stats.LastMaintenance.OK,
		"error": stats.LastMaintenance.Error,
	}
	out["state"] = stats.State
	out["checked_at"] = stats.CheckedAt
	out["error"] = stats.Error
	return out
}
