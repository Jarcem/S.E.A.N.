package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMonitorCountersPersistResetAndAudit(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		srv.bumpMonitorCounter(ctx, "mcp_search_total")
	}
	srv.bumpMonitorCounter(ctx, "mcp_search_error_total")
	srv.bumpMonitorCounter(ctx, "mcp_propose_total")
	const gateSeed = `{"window":[true,false],"next":0}`
	if err := st.SetSetting(ctx, "gate_circuit_state", gateSeed); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Before reset: the persisted write-through values are visible on the monitor,
	// and no reset marker exists yet.
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", ts.URL+"/api/admin/monitor", adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET monitor = %d: %s", resp.StatusCode, body)
	}
	var before map[string]any
	if err := json.Unmarshal(body, &before); err != nil {
		t.Fatal(err)
	}
	metrics, _ := before["metrics"].(map[string]any)
	if metrics == nil || metrics["mcp_search_total"] != float64(2) || metrics["mcp_propose_total"] != float64(1) || metrics["mcp_search_error_total"] != float64(1) {
		t.Fatalf("monitor metrics before reset = %v", metrics)
	}
	if v, ok := before["metrics_reset_at"]; !ok || v != nil {
		t.Fatalf("metrics_reset_at before reset = %v (present=%v), want null", v, ok)
	}

	// Reset: the five counters return to zero at the reset instant.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", ts.URL+"/api/admin/monitor/reset", adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST monitor reset = %d: %s", resp.StatusCode, body)
	}
	var reset struct {
		OK       bool             `json:"ok"`
		ResetAt  string           `json:"reset_at"`
		Counters map[string]int64 `json:"counters"`
	}
	if err := json.Unmarshal(body, &reset); err != nil {
		t.Fatal(err)
	}
	if !reset.OK || reset.ResetAt == "" {
		t.Fatalf("reset response = %+v", reset)
	}
	for _, key := range persistedMonitorCounters {
		if v, ok := reset.Counters[key]; !ok || v != 0 {
			t.Fatalf("reset response counters[%s] = %d (present=%v), want 0", key, v, ok)
		}
	}
	stored, err := st.LoadMetricCounters(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range persistedMonitorCounters {
		if stored[key] != 0 {
			t.Fatalf("persisted counter %s after reset = %d, want 0", key, stored[key])
		}
	}
	marker, ok, err := st.GetSetting(ctx, "monitor_counters_reset_at")
	if err != nil || !ok || marker != reset.ResetAt {
		t.Fatalf("reset marker = %q (present=%v) err=%v, want %q", marker, ok, err, reset.ResetAt)
	}
	gate, ok, err := st.GetSetting(ctx, "gate_circuit_state")
	if err != nil || !ok || gate != gateSeed {
		t.Fatalf("gate_circuit_state changed by reset: %q (present=%v) err=%v", gate, ok, err)
	}
	events, err := st.ListAudit(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, e := range events {
		if e.Action == "monitor_counter_reset" {
			foundAudit = true
			if !strings.Contains(e.Detail, "mcp_search_total=2") || !strings.Contains(e.Detail, "http_requests_total=") {
				t.Fatalf("reset audit detail = %q, want previous counter values", e.Detail)
			}
		}
	}
	if !foundAudit {
		t.Fatal("monitor_counter_reset audit event missing")
	}

	// After reset, a monitor refresh is itself an HTTP request and starts the
	// HTTP counter again from zero; MCP counters stay at zero.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", ts.URL+"/api/admin/monitor", adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET monitor after reset = %d: %s", resp.StatusCode, body)
	}
	var after map[string]any
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatal(err)
	}
	metrics, _ = after["metrics"].(map[string]any)
	if metrics == nil || metrics["http_requests_total"] != float64(1) || metrics["mcp_search_total"] != float64(0) {
		t.Fatalf("monitor metrics after reset = %v, want http=1 mcp_search=0", metrics)
	}
	if after["metrics_reset_at"] != reset.ResetAt {
		t.Fatalf("metrics_reset_at after reset = %v, want %q", after["metrics_reset_at"], reset.ResetAt)
	}

	// A fresh Server over the same store restores the persisted counter values.
	srv2, err := New(ctx, srv.Svc, st, srv.Cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := srv2.Metrics.CounterValue("http_requests_total"); got != 1 {
		t.Fatalf("restored http_requests_total = %d, want 1", got)
	}
	if got := srv2.Metrics.CounterValue("mcp_search_total"); got != 0 {
		t.Fatalf("restored mcp_search_total = %d, want 0", got)
	}
}

func TestMonitorResetRequiresMaintainScope(t *testing.T) {
	f := newACLIsolationFixture(t)
	reader := createScopedAdminKey(t, f, "monitor-reader", []string{"knowledge:read"})
	resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/monitor/reset", reader, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "E4031") {
		t.Fatalf("knowledge:read admin POST monitor reset = %d: %s, want 403 E4031", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/monitor", reader, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("knowledge:read admin GET monitor = %d: %s, want 200", resp.StatusCode, body)
	}

	maintain := createScopedAdminKey(t, f, "monitor-maintain", []string{"system:maintain"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/monitor/reset", maintain, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("system:maintain admin POST monitor reset = %d: %s, want 200", resp.StatusCode, body)
	}
}
