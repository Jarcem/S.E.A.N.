package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMVPConfigBudgetFieldsAPIAndMonitor(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	getConfig := func() map[string]any {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+"/api/config/mvp", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("get mvp config status %d: %s", resp.StatusCode, body)
		}
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	cfg := getConfig()
	if cfg["daily_token_limit"] != float64(0) {
		t.Fatalf("default daily_token_limit = %v, want 0", cfg["daily_token_limit"])
	}
	if cfg["daily_llm_call_limit"] != float64(0) {
		t.Fatalf("default daily_llm_call_limit = %v, want 0", cfg["daily_llm_call_limit"])
	}
	for _, key := range []string{"project_daily_distill_limits", "domain_daily_distill_limits", "project_daily_token_limits", "domain_daily_token_limits"} {
		if m, ok := cfg[key].(map[string]any); !ok || len(m) != 0 {
			t.Fatalf("default %s = %v, want empty object", key, cfg[key])
		}
	}

	// Start from the returned config so all required fields (weights, version, ...)
	// stay valid, then add the optional budget fields.
	cfg["daily_token_limit"] = 250000
	cfg["daily_llm_call_limit"] = 500
	cfg["project_daily_distill_limits"] = map[string]any{"proj-alpha": 25}
	cfg["domain_daily_distill_limits"] = map[string]any{"delivery": 40}
	cfg["project_daily_token_limits"] = map[string]any{"proj-alpha": 10000}
	cfg["domain_daily_token_limits"] = map[string]any{"delivery": 20000}
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, cfg)
	if resp.StatusCode != 200 {
		t.Fatalf("save mvp config status %d: %s", resp.StatusCode, body)
	}
	cfg = getConfig()
	if cfg["daily_token_limit"] != float64(250000) {
		t.Fatalf("saved daily_token_limit = %v, want 250000", cfg["daily_token_limit"])
	}
	if cfg["daily_llm_call_limit"] != float64(500) {
		t.Fatalf("saved daily_llm_call_limit = %v, want 500", cfg["daily_llm_call_limit"])
	}
	if m, _ := cfg["project_daily_distill_limits"].(map[string]any); m["proj-alpha"] != float64(25) {
		t.Fatalf("saved project_daily_distill_limits = %v", cfg["project_daily_distill_limits"])
	}
	if m, _ := cfg["domain_daily_distill_limits"].(map[string]any); m["delivery"] != float64(40) {
		t.Fatalf("saved domain_daily_distill_limits = %v", cfg["domain_daily_distill_limits"])
	}
	if m, _ := cfg["project_daily_token_limits"].(map[string]any); m["proj-alpha"] != float64(10000) {
		t.Fatalf("saved project_daily_token_limits = %v", cfg["project_daily_token_limits"])
	}
	if m, _ := cfg["domain_daily_token_limits"].(map[string]any); m["delivery"] != float64(20000) {
		t.Fatalf("saved domain_daily_token_limits = %v", cfg["domain_daily_token_limits"])
	}

	// Invalid budget fields must be rejected by the API.
	cfg["daily_token_limit"] = -1
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, cfg)
	if resp.StatusCode != 400 {
		t.Fatalf("negative daily_token_limit should be 400, got %d: %s", resp.StatusCode, body)
	}
	cfg["daily_token_limit"] = 250000
	cfg["daily_llm_call_limit"] = -1
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, cfg)
	if resp.StatusCode != 400 {
		t.Fatalf("negative daily_llm_call_limit should be 400, got %d: %s", resp.StatusCode, body)
	}
	cfg["daily_llm_call_limit"] = 500

	// The monitor surfaces token and per-scope limits alongside the count quota.
	req, _ := http.NewRequest("GET", ts.URL+"/api/admin/monitor", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer mresp.Body.Close()
	mbody, _ := io.ReadAll(mresp.Body)
	if mresp.StatusCode != 200 {
		t.Fatalf("monitor status %d: %s", mresp.StatusCode, mbody)
	}
	var mon struct {
		DistillBudget map[string]any `json:"distill_budget"`
	}
	if err := json.Unmarshal(mbody, &mon); err != nil {
		t.Fatal(err)
	}
	if mon.DistillBudget["token_limit"] != float64(250000) || mon.DistillBudget["token_unit"] != "tokens" {
		t.Fatalf("monitor token budget = %v", mon.DistillBudget)
	}
	if mon.DistillBudget["llm_call_limit"] != float64(500) || mon.DistillBudget["attempts"] != float64(0) ||
		mon.DistillBudget["failures"] != float64(0) || mon.DistillBudget["retries"] != float64(0) ||
		mon.DistillBudget["tokens_estimated"] != float64(0) || mon.DistillBudget["cache_hits"] != float64(0) {
		t.Fatalf("monitor unified budget fields = %v", mon.DistillBudget)
	}
	projects, _ := mon.DistillBudget["project_limits"].(map[string]any)
	if projects["proj-alpha"] == nil {
		t.Fatalf("monitor missing project_limits: %v", mon.DistillBudget)
	}
	domains, _ := mon.DistillBudget["domain_limits"].(map[string]any)
	if domains["delivery"] == nil {
		t.Fatalf("monitor missing domain_limits: %v", mon.DistillBudget)
	}
	projectTokens, _ := mon.DistillBudget["project_token_limits"].(map[string]any)
	if projectTokens["proj-alpha"] == nil {
		t.Fatalf("monitor missing project_token_limits: %v", mon.DistillBudget)
	}
	domainTokens, _ := mon.DistillBudget["domain_token_limits"].(map[string]any)
	if domainTokens["delivery"] == nil {
		t.Fatalf("monitor missing domain_token_limits: %v", mon.DistillBudget)
	}

	// Legacy API payloads without the new unified budget fields get zero/empty
	// defaults while preserving the existing limits.
	for _, key := range []string{"daily_llm_call_limit", "project_daily_token_limits", "domain_daily_token_limits"} {
		delete(cfg, key)
	}
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, cfg)
	if resp.StatusCode != 200 {
		t.Fatalf("legacy mvp payload without unified budget fields status %d: %s", resp.StatusCode, body)
	}
	cfg = getConfig()
	if cfg["daily_llm_call_limit"] != float64(0) {
		t.Fatalf("legacy daily_llm_call_limit = %v, want 0", cfg["daily_llm_call_limit"])
	}
	for _, key := range []string{"project_daily_token_limits", "domain_daily_token_limits"} {
		if m, ok := cfg[key].(map[string]any); !ok || len(m) != 0 {
			t.Fatalf("legacy %s = %v, want empty object", key, cfg[key])
		}
	}
	if cfg["daily_token_limit"] != float64(250000) || cfg["daily_distill_limit"] == nil {
		t.Fatalf("legacy payload lost existing budget fields: %v", cfg)
	}
}
