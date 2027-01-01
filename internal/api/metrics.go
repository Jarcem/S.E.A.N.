package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var latencyBuckets = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

type histogram struct {
	counts []int64 // per-bucket (non-cumulative) counts, aligned with latencyBuckets
	sum    float64
	count  int64
}

// metricSet is an in-process Prometheus-text registry with plain counters,
// gauges, labeled counters, labeled gauges and latency histograms (R-12).
type metricSet struct {
	mu            sync.Mutex
	counters      map[string]int64
	gauges        map[string]int64
	labeled       map[string]map[string]int64
	labeledGauges map[string]map[string]int64
	histograms    map[string]map[string]*histogram
}

func newMetricSet() *metricSet {
	return &metricSet{
		counters:      map[string]int64{},
		gauges:        map[string]int64{},
		labeled:       map[string]map[string]int64{},
		labeledGauges: map[string]map[string]int64{},
		histograms:    map[string]map[string]*histogram{},
	}
}

func (m *metricSet) Inc(key string) {
	m.mu.Lock()
	m.counters[key]++
	m.mu.Unlock()
}

// IncAndGet increments a counter and returns its new value. The persisted
// monitor counters use the returned absolute value for their write-through.
func (m *metricSet) IncAndGet(key string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counters[key]++
	return m.counters[key]
}

// SetCounter sets one counter to an absolute value (startup restore).
func (m *metricSet) SetCounter(key string, v int64) {
	m.mu.Lock()
	m.counters[key] = v
	m.mu.Unlock()
}

// CounterValue returns one counter's current value.
func (m *metricSet) CounterValue(key string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counters[key]
}

// ResetCounters zeroes the named counters (manual monitor reset).
func (m *metricSet) ResetCounters(keys []string) {
	m.mu.Lock()
	for _, key := range keys {
		m.counters[key] = 0
	}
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

// SetLabeledGauge sets one labeled gauge series. The label set is identified
// by its sorted, escaped key so repeated calls update the same series.
func (m *metricSet) SetLabeledGauge(name string, labels map[string]string, v int64) {
	m.mu.Lock()
	byName, ok := m.labeledGauges[name]
	if !ok {
		byName = map[string]int64{}
		m.labeledGauges[name] = byName
	}
	byName[labelKey(labels)] = v
	m.mu.Unlock()
}

// clearLabeledGauge removes every series of a labeled gauge family. Collectors
// call it before repopulating a group-by gauge so vanished groups (deleted
// jobs, pruned rows) do not linger across scrapes.
func (m *metricSet) clearLabeledGauge(name string) {
	m.mu.Lock()
	delete(m.labeledGauges, name)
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
	for name, byName := range m.labeledGauges {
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
	s.collectStorageGauges(ctx)
}

// collectStorageGauges collects the storage-governance gauges (design §5.5.1).
// Every query is best-effort and bounded by a short timeout; a missing
// scheduler table, old schema or corrupt setting never fails the /metrics
// scrape and never hides gauges that can still be computed.
func (s *Server) collectStorageGauges(ctx context.Context) {
	if s.Svc == nil || s.St == nil {
		return
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Embedding rebuild state (0=ok, 1=required, 2=rebuilding, 3=failed).
	if est, err := s.Svc.EmbeddingState(qctx); err == nil {
		s.Metrics.SetGauge("embedding_status", int64(s.Svc.EmbeddingStatusValue(est)))
		required := int64(0)
		if est.Required {
			required = 1
		}
		s.Metrics.SetGauge("embedding_rebuild_required", required)
		progress := int64(0)
		if est.Progress.Total > 0 {
			progress = int64(float64(est.Progress.Done) / float64(est.Progress.Total) * 100)
			if progress < 0 {
				progress = 0
			}
			if progress > 100 {
				progress = 100
			}
		}
		s.Metrics.SetGauge("embedding_rebuild_progress_percent", progress)
	}

	// SQLite database and sidecar sizes (PostgreSQL has no file labels).
	db := s.Svc.DBFileStats(qctx)
	if db.Backend == "sqlite" {
		s.Metrics.clearLabeledGauge("db_size_bytes")
		s.Metrics.SetLabeledGauge("db_size_bytes", map[string]string{"file": "db"}, db.SizeBytes)
		s.Metrics.SetLabeledGauge("db_size_bytes", map[string]string{"file": "wal"}, db.WALBytes)
		s.Metrics.SetLabeledGauge("db_size_bytes", map[string]string{"file": "shm"}, db.SHMBytes)
	}

	// Backup archives and last successful backup time (Unix seconds).
	backups := s.Svc.BackupStorageStats(qctx)
	s.Metrics.SetGauge("backup_count", int64(backups.Count))
	s.Metrics.SetGauge("backup_size_bytes", backups.TotalBytes)
	lastSuccess := int64(0)
	if raw := strings.TrimSpace(backups.LastSuccessAt); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			lastSuccess = t.Unix()
		}
	}
	s.Metrics.SetGauge("backup_last_success_timestamp_seconds", lastSuccess)

	// Scheduler table shape. Group-by gauges are reset first so removed rows do
	// not leave stale series; a missing table simply yields no series.
	if counts, err := s.Svc.SchedulerJobsByTypeStatus(qctx); err == nil {
		s.Metrics.clearLabeledGauge("scheduler_job_rows")
		for _, c := range counts {
			s.Metrics.SetLabeledGauge("scheduler_job_rows", map[string]string{
				"job_type": c.JobType,
				"status":   string(c.Status),
			}, c.Count)
		}
	}
	if pending, err := s.Svc.SchedulerPendingChains(qctx); err == nil {
		s.Metrics.clearLabeledGauge("scheduler_pending_chains")
		for jobType, n := range pending {
			s.Metrics.SetLabeledGauge("scheduler_pending_chains", map[string]string{"job_type": jobType}, int64(n))
		}
	}
	if runs, err := s.Svc.SchedulerRunsByTypeStatus(qctx); err == nil {
		s.Metrics.clearLabeledGauge("scheduler_runs_total")
		for _, rc := range runs {
			s.Metrics.SetLabeledGauge("scheduler_runs_total", map[string]string{
				"job_type": rc.JobType,
				"status":   rc.Status,
			}, rc.Count)
		}
	}
	terminal := int64(0)
	if n, err := s.Svc.SchedulerTerminalRows(qctx); err == nil {
		terminal = n
	}
	s.Metrics.SetGauge("scheduler_terminal_rows", terminal)

	// Index reconciliation backlog.
	idx := s.Svc.IndexStorageStats(qctx, time.Now().UTC())
	s.Metrics.SetGauge("index_dirty_count", int64(idx.Dirty))
	s.Metrics.SetGauge("index_stale_count", int64(idx.Stale))

	// Cumulative retention deletions per table (0 for tables without deletions).
	totals := s.Svc.RetentionDeletedTotals(qctx)
	tables := make([]string, 0, len(totals))
	for table := range totals {
		tables = append(tables, table)
	}
	sort.Strings(tables)
	s.Metrics.clearLabeledGauge("retention_deleted_total")
	for _, table := range tables {
		s.Metrics.SetLabeledGauge("retention_deleted_total", map[string]string{"table": table}, totals[table])
	}

	// LanceDB snapshot persisted by the maintenance job (never scans the
	// directory at scrape time). Zero values when no snapshot exists.
	lanceVersions, lanceFragments, lanceBytes := int64(0), int64(0), int64(0)
	if stats, found, err := s.Svc.VectorMaintenanceStats(qctx); err == nil && found {
		lanceVersions = stats.Version
		lanceFragments = stats.Fragments
		lanceBytes = stats.TotalBytes
	}
	s.Metrics.SetGauge("lancedb_versions", lanceVersions)
	s.Metrics.SetGauge("lancedb_fragments", lanceFragments)
	s.Metrics.SetGauge("lancedb_size_bytes", lanceBytes)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	s.collectGauges(r.Context())
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(s.Metrics.render()))
}
