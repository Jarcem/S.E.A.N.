package api

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
)

// metricSet is a minimal in-process counter registry exposed at /metrics in
// Prometheus text exposition format.
type metricSet struct {
	mu       sync.Mutex
	counters map[string]int64
}

func newMetricSet() *metricSet { return &metricSet{counters: map[string]int64{}} }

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
	m.mu.Unlock()
	sort.Strings(keys)
	out := ""
	for _, k := range keys {
		out += fmt.Sprintf("sean_%s %d\n", k, values[k])
	}
	return out
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(s.Metrics.render()))
}
