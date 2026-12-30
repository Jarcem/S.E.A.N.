package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// TestAllConfigGroupsPersistThroughAdminAPI walks every configuration group
// exposed by the admin Configuration page: each group is read, modified through
// the same endpoint the WebUI uses, and read back. Runtime behavior of the
// hot-reloadable groups is covered by the focused tests below and by the
// service-layer config tests; this test guards the full config surface from
// silently losing or rejecting a group.
func TestAllConfigGroupsPersistThroughAdminAPI(t *testing.T) {
	f := newACLIsolationFixture(t)
	base := f.ts.URL

	// MVP config
	_, mvp := getJSONWithToken(t, base+"/api/config/mvp", f.adminKey)
	mvp["observation_window_hours"] = float64(2)
	resp, body := postJSON(t, http.DefaultClient, base+"/api/config/mvp", f.adminKey, mvp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save MVP = %d: %s", resp.StatusCode, body)
	}
	_, got := getJSONWithToken(t, base+"/api/config/mvp", f.adminKey)
	if got["observation_window_hours"] != float64(2) {
		t.Fatalf("MVP not persisted: %+v", got)
	}

	// Activation config
	_, act := getJSONWithToken(t, base+"/api/config/activation", f.adminKey)
	act["activation_threshold"] = 0.4
	resp, body = postJSON(t, http.DefaultClient, base+"/api/config/activation", f.adminKey, act)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save activation = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/activation", f.adminKey)
	if got["activation_threshold"] != 0.4 {
		t.Fatalf("activation not persisted: %+v", got)
	}
	act["activation_threshold"] = 0.35
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/activation", f.adminKey, act); resp.StatusCode != http.StatusOK {
		t.Fatalf("restore activation = %d: %s", resp.StatusCode, body)
	}

	// Governance config
	_, gov := getJSONWithToken(t, base+"/api/config/governance", f.adminKey)
	gov["dedup_threshold"] = 0.85
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/governance", f.adminKey, gov); resp.StatusCode != http.StatusOK {
		t.Fatalf("save governance = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/governance", f.adminKey)
	if got["dedup_threshold"] != 0.85 {
		t.Fatalf("governance not persisted: %+v", got)
	}

	// Distillation consistency config
	_, dist := getJSONWithToken(t, base+"/api/config/distill-consistency", f.adminKey)
	dist["gap_policy"] = "skip"
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/distill-consistency", f.adminKey, dist); resp.StatusCode != http.StatusOK {
		t.Fatalf("save distill = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/distill-consistency", f.adminKey)
	if got["gap_policy"] != "skip" {
		t.Fatalf("distill config not persisted: %+v", got)
	}

	// Taxonomy config
	_, tax := getJSONWithToken(t, base+"/api/config/taxonomy-replan", f.adminKey)
	tax["min_confidence"] = 0.65
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/taxonomy-replan", f.adminKey, tax); resp.StatusCode != http.StatusOK {
		t.Fatalf("save taxonomy = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/taxonomy-replan", f.adminKey)
	if got["min_confidence"] != 0.65 {
		t.Fatalf("taxonomy config not persisted: %+v", got)
	}

	// SNN feedback learning config
	_, fb := getJSONWithToken(t, base+"/api/config/activation-feedback", f.adminKey)
	fb["window_days"] = float64(45)
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/activation-feedback", f.adminKey, fb); resp.StatusCode != http.StatusOK {
		t.Fatalf("save activation-feedback = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/activation-feedback", f.adminKey)
	if got["window_days"] != float64(45) {
		t.Fatalf("feedback config not persisted: %+v", got)
	}

	// Online A/B experiment config
	expBody := map[string]any{"id": "cfg-exp", "enabled": true, "ratio": 0.5, "salt": "cfg"}
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/experiment", f.adminKey, expBody); resp.StatusCode != http.StatusOK {
		t.Fatalf("save experiment = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/experiment", f.adminKey)
	if got["id"] != "cfg-exp" || got["enabled"] != true {
		t.Fatalf("experiment config not persisted: %+v", got)
	}
	expBody["enabled"] = false
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/experiment", f.adminKey, expBody); resp.StatusCode != http.StatusOK {
		t.Fatalf("disable experiment = %d: %s", resp.StatusCode, body)
	}

	// Update check config (keep disabled so this test never calls GitHub)
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/update-check", f.adminKey, map[string]any{
		"enabled": false, "interval_minutes": 15, "release_api_url": "", "token": "",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("save update-check = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/update-check", f.adminKey)
	if got["enabled"] != false || got["interval_minutes"] != float64(15) {
		t.Fatalf("update-check config not persisted: %+v", got)
	}

	// Operations config
	ops := map[string]any{
		"backup_interval_hours": 2, "backup_keep": 7, "log_retention_days": 14,
		"audit_retention_days": 30, "alert_eval_seconds": 60, "alert_webhook_url": "",
	}
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/operations", f.adminKey, ops); resp.StatusCode != http.StatusOK {
		t.Fatalf("save operations = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/operations", f.adminKey)
	if got["backup_interval_hours"] != float64(2) || got["alert_eval_seconds"] != float64(60) {
		t.Fatalf("operations config not persisted: %+v", got)
	}
	// The legacy payload above omitted every storage-governance field. The
	// handler must normalize them to the documented defaults (including the
	// true boolean) instead of rejecting or persisting zero values.
	if got["backup_max_total_mb"] != float64(0) || got["scheduler_retention_days"] != float64(7) ||
		got["scheduler_run_history_enabled"] != true || got["scheduler_run_retention_days"] != float64(7) ||
		got["vector_maintenance_interval_hours"] != float64(1) || got["vector_version_retention_hours"] != float64(1) ||
		got["vector_maintenance_wait_seconds"] != float64(30) {
		t.Fatalf("legacy operations payload did not receive storage defaults: %+v", got)
	}
	// Explicit values (false, unlimited 0 and a byte cap) must round-trip.
	ops["scheduler_run_history_enabled"] = false
	ops["backup_max_total_mb"] = 64
	ops["scheduler_retention_days"] = 14
	ops["vector_maintenance_wait_seconds"] = 120
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/operations", f.adminKey, ops); resp.StatusCode != http.StatusOK {
		t.Fatalf("save extended operations = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/operations", f.adminKey)
	if got["scheduler_run_history_enabled"] != false || got["backup_max_total_mb"] != float64(64) ||
		got["scheduler_retention_days"] != float64(14) || got["vector_maintenance_wait_seconds"] != float64(120) {
		t.Fatalf("extended operations config not persisted: %+v", got)
	}

	// Archive config (local; OSS is reserved only)
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/archive", f.adminKey, map[string]any{
		"backend": "local", "oss_prefix": "cfg/audit/",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("save archive = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/archive", f.adminKey)
	if got["backend"] != "local" || got["oss_prefix"] != "cfg/audit/" || got["oss_implemented"] != false {
		t.Fatalf("archive config not persisted/redacted: %+v", got)
	}

	// Wiki maintenance plan
	plan := map[string]any{
		"knowledge_domain": "cfg-domain", "enabled": true, "interval_minutes": 45,
		"merge_window_seconds": 45, "llm_enabled": false,
		"risk_policy": map[string]any{
			"auto_publish": true, "high_risk_categories": []string{}, "keywords": []string{},
			"regex": "", "require_evidence": true, "min_confidence": 0.6,
		},
	}
	if resp, body = postJSON(t, http.DefaultClient, base+"/api/config/wiki-plans", f.adminKey, plan); resp.StatusCode != http.StatusOK {
		t.Fatalf("save wiki plan = %d: %s", resp.StatusCode, body)
	}
	_, got = getJSONWithToken(t, base+"/api/config/wiki-plans", f.adminKey)
	items, _ := got["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("wiki plan not persisted: %+v", got)
	}

	// Model and storage config views are readable; model config changes are
	// persisted with restart_required (no process supervisor in API tests).
	_, got = getJSONWithToken(t, base+"/api/config/models", f.adminKey)
	if got["active"] == nil {
		t.Fatalf("model config view missing active: %+v", got)
	}
	_, got = getJSONWithToken(t, base+"/api/config/storage", f.adminKey)
	if got["active"] == nil || got["data_dir"] == "" {
		t.Fatalf("storage config view incomplete: %+v", got)
	}
}

// TestMVPAndExperimentHotReload covers two runtime paths that are commonly
// changed from the Configuration page: MVP fields read per request, and the
// online experiment override applied per search without a restart.
func TestMVPAndExperimentHotReload(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_cfg_a", f.aclA, "Config alpha record", "hint alpha config token")
	f.seedKnowledge(t, "kn_cfg_b", f.aclB, "Config beta record", "hint beta config token")

	// MVP: wiki hint limit/summary length and enabled flag are read on every
	// Wiki-Hint request.
	_, mvp := getJSONWithToken(t, f.ts.URL+"/api/config/mvp", f.adminKey)
	mvp["wiki_hint_enabled"] = true
	mvp["wiki_hint_limit"] = float64(1)
	mvp["wiki_hint_summary_chars"] = float64(20)
	resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/mvp", f.adminKey, mvp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save MVP hint settings = %d: %s", resp.StatusCode, body)
	}
	resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/agent/wiki-hint", f.adminKey, map[string]any{
		"query": "hint config token", "session_id": "cfg-hint", "turn_id": "t1",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("wiki-hint after MVP update = %d: %s", resp.StatusCode, body)
	}
	var hintResp struct {
		Hints []struct {
			SummaryShort string `json:"summary_short"`
		} `json:"hints"`
	}
	if err := json.Unmarshal(body, &hintResp); err != nil {
		t.Fatal(err)
	}
	if len(hintResp.Hints) > 1 {
		t.Fatalf("wiki_hint_limit=1 not applied: %d hints", len(hintResp.Hints))
	}
	for _, h := range hintResp.Hints {
		if len([]rune(h.SummaryShort)) > 21 {
			t.Fatalf("wiki_hint_summary_chars=20 not applied: %q", h.SummaryShort)
		}
	}
	mvp["wiki_hint_enabled"] = false
	if resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/mvp", f.adminKey, mvp); resp.StatusCode != http.StatusOK {
		t.Fatalf("disable wiki hints = %d: %s", resp.StatusCode, body)
	}
	resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/agent/wiki-hint", f.adminKey, map[string]any{
		"query": "hint config token", "session_id": "cfg-hint-2", "turn_id": "t2",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("wiki-hint after disable = %d: %s", resp.StatusCode, body)
	}
	var disabledResp struct {
		Hints []any `json:"hints"`
	}
	if err := json.Unmarshal(body, &disabledResp); err != nil || len(disabledResp.Hints) != 0 {
		t.Fatalf("wiki_hint_enabled=false not applied: %s (%v)", body, err)
	}
	mvp["wiki_hint_enabled"] = true
	mvp["wiki_hint_limit"] = float64(3)
	mvp["wiki_hint_summary_chars"] = float64(120)
	_, _ = postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/mvp", f.adminKey, mvp)

	// Experiment: enabling with ratio=1 assigns on/hash for the next search;
	// disabling returns the search to the non-experiment path.
	exp := map[string]any{"id": "cfg-live-exp", "enabled": true, "ratio": 1.0, "salt": "cfg-salt"}
	if resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/experiment", f.adminKey, exp); resp.StatusCode != http.StatusOK {
		t.Fatalf("enable experiment = %d: %s", resp.StatusCode, body)
	}
	resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/agent/search", f.adminKey, map[string]any{
		"query": "hint config token", "session_id": "cfg-exp-session",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search with experiment = %d: %s", resp.StatusCode, body)
	}
	var searchResp struct {
		SearchID string `json:"search_id"`
	}
	if err := json.Unmarshal(body, &searchResp); err != nil || searchResp.SearchID == "" {
		t.Fatalf("search response missing search_id: %s", body)
	}
	ev, err := f.st.GetSearchEvent(context.Background(), searchResp.SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ExperimentID != "cfg-live-exp" || ev.ExperimentArm != "on" || ev.AssignmentSource != "hash" || !ev.ActivationEnabled {
		t.Fatalf("experiment assignment not applied hot: %+v", ev)
	}
	exp["enabled"] = false
	if resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/experiment", f.adminKey, exp); resp.StatusCode != http.StatusOK {
		t.Fatalf("disable experiment = %d: %s", resp.StatusCode, body)
	}
	resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/agent/search", f.adminKey, map[string]any{
		"query": "hint config token", "session_id": "cfg-exp-off",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search after experiment disable = %d: %s", resp.StatusCode, body)
	}
	searchResp.SearchID = ""
	if err := json.Unmarshal(body, &searchResp); err != nil || searchResp.SearchID == "" {
		t.Fatalf("search response missing search_id after disable: %s", body)
	}
	ev, err = f.st.GetSearchEvent(context.Background(), searchResp.SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ExperimentID != "" || ev.ExperimentArm != "" || ev.AssignmentSource != "" {
		t.Fatalf("experiment config still applied after disable: %+v", ev)
	}
}
