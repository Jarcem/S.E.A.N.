// Package metrics defines the minimal collector interface shared by the HTTP API
// and the service layer so search/activation/queue/permission metrics can be
// recorded without an import cycle (R-12).
package metrics

// Collector is the subset of a Prometheus registry used by the service layer.
type Collector interface {
	IncLabeled(name string, labels map[string]string)
	ObserveHistogram(name string, labels map[string]string, ms float64)
	SetGauge(name string, v int64)
}
