package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Jarcem/SEAN/internal/config"
)

func TestMetricCountersPersistAcrossReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean-test.db")}
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetricCounter(ctx, "mcp_search_total", 8, "2026-12-31T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetricCounter(ctx, "http_requests_total", 3, "2026-12-31T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err := s2.LoadMetricCounters(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got["mcp_search_total"] != 8 || got["http_requests_total"] != 3 {
		t.Fatalf("counters after reopen = %v, want mcp=8 http=3", got)
	}
}

func TestMetricCountersResetIsAtomicAndIdempotent(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)

	empty, err := s.LoadMetricCounters(ctx)
	if err != nil || len(empty) != 0 {
		t.Fatalf("fresh metric counters = %v err=%v, want empty", empty, err)
	}
	if err := s.SetMetricCounter(ctx, "mcp_search_total", 7, "2026-12-31T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetricCounter(ctx, "mcp_search_total", 8, "2026-12-31T00:00:01Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetricCounter(ctx, "http_requests_total", 3, "2026-12-31T00:00:01Z"); err != nil {
		t.Fatal(err)
	}

	resetAt := "2026-12-31T01:00:00Z"
	names := []string{"mcp_search_total", "http_requests_total", "mcp_propose_total"}
	if err := s.ResetMetricCounters(ctx, names, resetAt); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadMetricCounters(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		v, ok := got[name]
		if !ok || v != 0 {
			t.Fatalf("counter %s after reset = %d (present=%v), want 0", name, v, ok)
		}
	}
	raw, ok, err := s.GetSetting(ctx, "monitor_counters_reset_at")
	if err != nil || !ok || raw != resetAt {
		t.Fatalf("reset marker = %q (present=%v) err=%v, want %q", raw, ok, err, resetAt)
	}

	// Repeated reset is idempotent and replaces the reset marker; unrelated
	// settings (e.g. the quality-gate window) are untouched.
	if err := s.SetSetting(ctx, "gate_circuit_state", "{\"window\":[true],\"next\":0}"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetricCounter(ctx, "mcp_propose_total", 4, "2026-12-31T01:00:01Z"); err != nil {
		t.Fatal(err)
	}
	secondReset := "2026-12-31T01:05:00Z"
	if err := s.ResetMetricCounters(ctx, names, secondReset); err != nil {
		t.Fatal(err)
	}
	got, err = s.LoadMetricCounters(ctx)
	if err != nil || got["mcp_propose_total"] != 0 {
		t.Fatalf("second reset counters = %v err=%v", got, err)
	}
	raw, ok, err = s.GetSetting(ctx, "monitor_counters_reset_at")
	if err != nil || !ok || raw != secondReset {
		t.Fatalf("second reset marker = %q (present=%v) err=%v, want %q", raw, ok, err, secondReset)
	}
	gate, ok, err := s.GetSetting(ctx, "gate_circuit_state")
	if err != nil || !ok || gate != "{\"window\":[true],\"next\":0}" {
		t.Fatalf("gate state changed by counter reset: %q (present=%v) err=%v", gate, ok, err)
	}
}
