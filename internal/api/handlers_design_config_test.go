package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func getJSONWithToken(t *testing.T, url, token string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return resp.StatusCode, out
}

func TestDesignConfigEndpoints(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	status, gov := getJSONWithToken(t, ts.URL+"/api/config/governance", adminKey)
	if status != 200 || gov["dedup_threshold"] != float64(0.9) {
		t.Fatalf("governance defaults: status=%d body=%+v", status, gov)
	}
	gov["dedup_threshold"] = 0.8
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/config/governance", adminKey, gov)
	if resp.StatusCode != 200 {
		t.Fatalf("save governance = %d: %s", resp.StatusCode, body)
	}
	_, gov2 := getJSONWithToken(t, ts.URL+"/api/config/governance", adminKey)
	if gov2["dedup_threshold"] != float64(0.8) {
		t.Fatalf("governance not persisted: %+v", gov2)
	}
	bad := map[string]any{"dedup_threshold": 5.0}
	resp, _ = postJSON(t, http.DefaultClient, ts.URL+"/api/config/governance", adminKey, bad)
	if resp.StatusCode != 400 {
		t.Fatalf("invalid governance should be 400, got %d", resp.StatusCode)
	}

	// R-09 default gap policy is wait; skip remains explicitly selectable and
	// an explicitly saved skip value is preserved.
	status, dist := getJSONWithToken(t, ts.URL+"/api/config/distill-consistency", adminKey)
	if status != 200 || dist["gap_policy"] != "wait" || dist["gap_wait_timeout_sec"] != float64(300) ||
		dist["session_lease_minutes"] != float64(10) || dist["distill_max_retries"] != float64(3) {
		t.Fatalf("distill consistency defaults: status=%d body=%+v", status, dist)
	}
	dist["gap_policy"] = "skip"
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/distill-consistency", adminKey, dist)
	if resp.StatusCode != 200 {
		t.Fatalf("save explicit skip = %d: %s", resp.StatusCode, body)
	}
	_, dist2 := getJSONWithToken(t, ts.URL+"/api/config/distill-consistency", adminKey)
	if dist2["gap_policy"] != "skip" {
		t.Fatalf("explicit skip not persisted: %+v", dist2)
	}

	status, planResp := getJSONWithToken(t, ts.URL+"/api/config/wiki-plans", adminKey)
	if status != 200 {
		t.Fatalf("wiki-plans get = %d: %+v", status, planResp)
	}
	plan := map[string]any{"knowledge_domain": "domain-a", "enabled": true, "interval_minutes": 60, "merge_window_seconds": 60, "llm_enabled": true, "risk_policy": map[string]any{"auto_publish": true, "high_risk_categories": []string{"合同"}, "keywords": []string{}, "regex": "", "require_evidence": true, "min_confidence": 0.7}}
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/wiki-plans", adminKey, plan)
	if resp.StatusCode != 200 {
		t.Fatalf("wiki-plan save = %d: %s", resp.StatusCode, body)
	}
	_, planResp = getJSONWithToken(t, ts.URL+"/api/config/wiki-plans", adminKey)
	items, _ := planResp["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("wiki plan not persisted: %+v", planResp)
	}
}
