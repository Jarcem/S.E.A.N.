package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// metricSet is a minimal in-process counter registry exposed at /metrics in
// Prometheus text exposition format.
type metricSet struct {
	mu       sync.Mutex
	counters map[string]int64
	gauges   map[string]int64
}

func newMetricSet() *metricSet {
	return &metricSet{counters: map[string]int64{}, gauges: map[string]int64{}}
}

func (m *metricSet) Inc(key string) {
	m.mu.Lock()
	m.counters[key]++
	m.mu.Unlock()
}

func (m *metricSet) Add(key string, delta int64) {
	m.mu.Lock()
	m.counters[key] += delta
	m.mu.Unlock()
}

func (m *metricSet) SetGauge(key string, v int64) {
	m.mu.Lock()
	m.gauges[key] = v
	m.mu.Unlock()
}

func (m *metricSet) snapshot() map[string]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]int64, len(m.counters))
	for k, v := range m.counters {
		out[k] = v
	}
	return out
}

func (m *metricSet) render() string {
	m.mu.Lock()
	keys := make([]string, 0, len(m.counters))
	for k := range m.counters {
		keys = append(keys, k)
	}
	values := make(map[string]int64, len(m.counters))
	for k, v := range m.counters {
		values[k] = v
	}
	gauges := make(map[string]int64, len(m.gauges))
	for k, v := range m.gauges {
		gauges[k] = v
	}
	m.mu.Unlock()
	all := make(map[string]bool, len(keys)+len(gauges))
	for _, k := range keys {
		all[k] = true
	}
	for k := range gauges {
		all[k] = true
	}
	names := make([]string, 0, len(all))
	for k := range all {
		names = append(names, k)
	}
	sort.Strings(names)
	out := ""
	for _, k := range names {
		if v, ok := gauges[k]; ok {
			out += fmt.Sprintf("sean_%s %d\n", k, v)
		} else {
			out += fmt.Sprintf("sean_%s %d\n", k, values[k])
		}
	}
	return out
}

func (s *Server) collectGauges(ctx context.Context) {
	if raw, ok, err := s.St.GetSetting(ctx, "activation_weight_version"); err == nil && ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			s.Metrics.SetGauge("activation_weight_version", int64(n))
		}
	}
	s.Metrics.SetGauge("schema_version", 1)
	dbBackend := int64(0)
	if s.Cfg.DBBackend == "postgres" {
		dbBackend = 1
	}
	s.Metrics.SetGauge("db_backend", dbBackend)
	searchBackend := int64(0)
	if s.Cfg.SearchBackend == "lancedb" {
		searchBackend = 1
	}
	s.Metrics.SetGauge("search_backend", searchBackend)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	s.collectGauges(r.Context())
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(s.Metrics.render()))
}
