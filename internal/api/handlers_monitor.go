package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/store"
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

func rateDiv(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func (s *Server) handleMonitor(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ctx := r.Context()
	now := time.Now().UTC()
	out := map[string]any{"generated_at": now.Format(time.RFC3339)}

	// Service / lifecycle / worker readiness.
	svc := map[string]any{
		"db_backend":     s.St.Backend,
		"search_backend": s.Cfg.SearchBackend,
		"version":        "1.0.0",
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

	out["metrics"] = s.Metrics.snapshot()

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

	// Scheduler queue (optional table).
	schedJobs, schedErr := s.St.CountSchedulerJobsByStatus(ctx)
	out["scheduler"] = map[string]any{"available": schedErr == nil, "jobs_by_status": nameCountMap(schedJobs)}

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

	// Daily LLM distillation count quota (UTC day).
	date := now.Format("2006-01-02")
	used := 0
	if raw, ok, err := s.St.GetSetting(ctx, "distill_daily_count_"+date); err == nil && ok {
		_, _ = fmt.Sscanf(raw, "%d", &used)
	}
	tokens := 0
	if raw, ok, err := s.St.GetSetting(ctx, "distill_daily_tokens_"+date); err == nil && ok {
		_, _ = fmt.Sscanf(raw, "%d", &tokens)
	}
	limit := s.Svc.MVP.DailyDistillLimit
	remaining := limit - used
	if remaining < 0 {
		remaining = 0
	}
	out["distill_budget"] = map[string]any{"date": date, "used": used, "limit": limit, "remaining": remaining, "unit": "distillations", "tokens_used": tokens}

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
		out["usage"] = map[string]any{
			"window_days":            30,
			"turn_conclusions":       u.TurnConclusions,
			"searches":               u.Searches,
			"sessions_total":         u.SessionsWithTurn,
			"sessions_with_search":   u.SessionsWithSearchAndTurn,
			"search_task_coverage":   rateDiv(u.SessionsWithSearchAndTurn, u.SessionsWithTurn),
			"search_calls_per_turn":  rateDiv(u.Searches, u.TurnConclusions),
			"feedback_coverage_rate": rateDiv(u.FeedbackSearches, u.SearchesWithResults),
		}
	} else {
		out["usage"] = map[string]any{"error": err.Error()}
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
