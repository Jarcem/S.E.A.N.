package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/auth"
)

// persistedMonitorCounters are the runtime monitor's cumulative counters that
// survive restarts (design §4.9). /metrics exposes the same five scalar totals
// through the shared metricSet; labeled counters and histograms stay in-process.
var persistedMonitorCounters = []string{
	"mcp_search_total",
	"mcp_propose_total",
	"mcp_search_error_total",
	"mcp_propose_error_total",
	"http_requests_total",
}

var persistedMonitorCounterSet = func() map[string]bool {
	m := make(map[string]bool, len(persistedMonitorCounters))
	for _, k := range persistedMonitorCounters {
		m[k] = true
	}
	return m
}()

const monitorCountersResetAtSetting = "monitor_counters_reset_at"

// monitorCounterRetryInterval is a variable so tests can shorten the retry loop.
var monitorCounterRetryInterval = 5 * time.Second

// loadMonitorCounters restores persisted cumulative counters into the in-memory
// metricSet at startup. A missing/corrupt row must never prevent the server
// from booting: unknown keys are ignored and load errors leave counters at 0.
func (s *Server) loadMonitorCounters(ctx context.Context) {
	values, err := s.St.LoadMetricCounters(ctx)
	if err != nil {
		log.Printf("sean: load persisted monitor counters: %v (starting from 0)", err)
		return
	}
	for _, key := range persistedMonitorCounters {
		if v, ok := values[key]; ok {
			s.Metrics.SetCounter(key, v)
		}
	}
}

// bumpMonitorCounter increments one cumulative counter. The five persisted
// monitor counters are written through to metric_counter synchronously so a
// graceful restart does not lose them; write failures keep the in-memory value
// and mark the key dirty for the background retry loop. Other keys (none are
// used on the monitor today) stay purely in-process.
func (s *Server) bumpMonitorCounter(ctx context.Context, key string) {
	if !persistedMonitorCounterSet[key] {
		s.Metrics.Inc(key)
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.monitorCounterMu.Lock()
	defer s.monitorCounterMu.Unlock()
	value := s.Metrics.IncAndGet(key)
	s.persistMonitorCounterLocked(ctx, key, value)
}

// persistMonitorCounterLocked writes the absolute counter value. Callers must
// hold monitorCounterMu so increments, retries and reset are serialized.
func (s *Server) persistMonitorCounterLocked(ctx context.Context, key string, value int64) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Counter persistence is observability: a canceled request or a slow DB must
	// not fail the business request, so use a bounded context detached from
	// cancellation and retry on the next flush.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.St.SetMetricCounter(pctx, key, value, time.Now().UTC().Format(time.RFC3339)); err != nil {
		if s.monitorCounterDirty == nil {
			s.monitorCounterDirty = map[string]bool{}
		}
		if s.monitorCounterLogged == nil {
			s.monitorCounterLogged = map[string]bool{}
		}
		s.monitorCounterDirty[key] = true
		if !s.monitorCounterLogged[key] {
			log.Printf("sean: persist monitor counter %s: %v (will retry)", key, err)
			s.monitorCounterLogged[key] = true
		}
		return
	}
	delete(s.monitorCounterDirty, key)
	delete(s.monitorCounterLogged, key)
}

// FlushMonitorCounters retries pending counter writes and is called on graceful
// shutdown / before an auto-restart handoff. It is also safe to call when
// nothing is dirty.
func (s *Server) FlushMonitorCounters(ctx context.Context) {
	if s == nil || s.St == nil || s.Metrics == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.monitorCounterMu.Lock()
	defer s.monitorCounterMu.Unlock()
	for _, key := range persistedMonitorCounters {
		if !s.monitorCounterDirty[key] {
			continue
		}
		s.persistMonitorCounterLocked(ctx, key, s.Metrics.CounterValue(key))
	}
}

// RunMonitorCounterRetry retries pending counter writes every 5 seconds until
// ctx is canceled. Production starts it from cmd/sean; tests may call
// FlushMonitorCounters directly.
func (s *Server) RunMonitorCounterRetry(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	ticker := time.NewTicker(monitorCounterRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.FlushMonitorCounters(ctx)
		}
	}
}

// resetMonitorCounters zeroes the five cumulative counters in memory and in the
// DB atomically with respect to increments. The quality-gate window is deliberately
// untouched: reset is not a circuit-breaker release. It returns the reset time
// and the pre-reset values for the audit detail.
func (s *Server) resetMonitorCounters(ctx context.Context) (string, map[string]int64, error) {
	resetAt := time.Now().UTC().Format(time.RFC3339)
	s.monitorCounterMu.Lock()
	defer s.monitorCounterMu.Unlock()
	previous := make(map[string]int64, len(persistedMonitorCounters))
	for _, key := range persistedMonitorCounters {
		previous[key] = s.Metrics.CounterValue(key)
	}
	if err := s.St.ResetMetricCounters(ctx, persistedMonitorCounters, resetAt); err != nil {
		return "", nil, err
	}
	s.Metrics.ResetCounters(persistedMonitorCounters)
	for _, key := range persistedMonitorCounters {
		delete(s.monitorCounterDirty, key)
		delete(s.monitorCounterLogged, key)
	}
	return resetAt, previous, nil
}

// monitorCountersResetAt returns the last reset time (RFC3339) or nil so the
// monitor payload can expose it as metrics_reset_at.
func (s *Server) monitorCountersResetAt(ctx context.Context) any {
	raw, ok, err := s.St.GetSetting(ctx, monitorCountersResetAtSetting)
	if err != nil || !ok {
		return nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	return raw
}

// handleMonitorReset implements POST /api/admin/monitor/reset. Permission
// (admin + system/* maintain) is enforced by the adminHandler route wrapper.
func (s *Server) handleMonitorReset(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	resetAt, previous, err := s.resetMonitorCounters(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	parts := make([]string, 0, len(persistedMonitorCounters))
	for _, key := range persistedMonitorCounters {
		parts = append(parts, fmt.Sprintf("%s=%d", key, previous[key]))
	}
	detail := "previous: " + strings.Join(parts, ", ")
	_ = s.St.InsertAudit(r.Context(), s.actorAuditAtIP(r, p, "monitor_counter_reset", "monitor", "counters", "", "allow", detail))
	counters := make(map[string]int64, len(persistedMonitorCounters))
	for _, key := range persistedMonitorCounters {
		counters[key] = 0
	}
	writeJSON(w, 200, map[string]any{"ok": true, "reset_at": resetAt, "counters": counters})
}
