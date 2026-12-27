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

var latencyBuckets = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

type histogram struct {
	counts []int64 // per-bucket (non-cumulative) counts, aligned with latencyBuckets
	sum    float64
	count  int64
}

// metricSet is an in-process Prometheus-text registry with plain counters,
// gauges, labeled counters and latency histograms (R-12).
type metricSet struct {
	mu         sync.Mutex
	counters   map[string]int64
	gauges     map[string]int64
	labeled    map[string]map[string]int64
	histograms map[string]map[string]*histogram
}

func newMetricSet() *metricSet {
	return &metricSet{counters: map[string]int64{}, gauges: map[string]int64{}, labeled: map[string]map[string]int64{}, histograms: map[string]map[string]*histogram{}}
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

func (m *metricSet) IncLabeled(name string, labels map[string]string) {
	m.mu.Lock()
	byName, ok := m.labeled[name]
	if !ok {
		byName = map[string]int64{}
		m.labeled[name] = byName
	}
	byName[labelKey(labels)]++
	m.mu.Unlock()
}

func (m *metricSet) ObserveHistogram(name string, labels map[string]string, ms float64) {
	m.mu.Lock()
	byName, ok := m.histograms[name]
	if !ok {
		byName = map[string]*histogram{}
		m.histograms[name] = byName
	}
	k := labelKey(labels)
	h, ok := byName[k]
	if !ok {
		h = &histogram{counts: make([]int64, len(latencyBuckets))}
		byName[k] = h
	}
	h.sum += ms
	h.count++
	for i, b := range latencyBuckets {
		if ms <= b {
			h.counts[i]++
			break
		}
	}
	m.mu.Unlock()
}

func labelKey(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		// Prometheus text exposition requires label values to be quoted and
		// escaped; otherwise a value containing a quote/newline can corrupt the
		// scrape output.
		parts = append(parts, k+"=\""+escapeLabel(labels[k])+"\"")
	}
	return strings.Join(parts, ",")
}

func escapeLabel(v string) string {
	v = strings.ReplaceAll(v, "\\", "\\\\")
	v = strings.ReplaceAll(v, "\n", "\\n")
	v = strings.ReplaceAll(v, "\"", "\\\"")
	return v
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
	lines := []string{}
	for k, v := range m.counters {
		lines = append(lines, fmt.Sprintf("sean_%s %d", k, v))
	}
	for k, v := range m.gauges {
		lines = append(lines, fmt.Sprintf("sean_%s %d", k, v))
	}
	for name, byName := range m.labeled {
		for lk, v := range byName {
			lines = append(lines, fmt.Sprintf("sean_%s{%s} %d", name, lk, v))
		}
	}
	for name, byName := range m.histograms {
		for lk, h := range byName {
			// counts holds per-bucket observations; cumulative sums are
			// computed here so every exported _bucket is a true cumulative
			// count and le="+Inf" always equals the total observation count.
			prefix := ""
			if lk != "" {
				prefix = lk + ","
			}
			var cum int64
			for i, b := range latencyBuckets {
				cum += h.counts[i]
				lines = append(lines, fmt.Sprintf("sean_%s_bucket{%sle=\"%g\"} %d", name, prefix, b, cum))
			}
			lines = append(lines, fmt.Sprintf("sean_%s_bucket{%sle=\"+Inf\"} %d", name, prefix, h.count))
			lines = append(lines, fmt.Sprintf("sean_%s_sum{%s} %.3f", name, lk, h.sum))
			lines = append(lines, fmt.Sprintf("sean_%s_count{%s} %d", name, lk, h.count))
		}
	}
	m.mu.Unlock()
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

func (s *Server) collectGauges(ctx context.Context) {
	if raw, ok, err := s.St.GetSetting(ctx, "activation_weight_version"); err == nil && ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			s.Metrics.SetGauge("activation_weight_version", int64(n))
		}
	}
	schemaVersion, err := s.St.SchemaVersion(ctx)
	if err == nil {
		if n, perr := strconv.ParseInt(strings.TrimSpace(schemaVersion), 10, 64); perr == nil {
			s.Metrics.SetGauge("schema_version", n)
		}
	}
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
