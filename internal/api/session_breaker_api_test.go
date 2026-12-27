package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMVPConfigAutoPublishBreakerFieldsAPIAndMonitor(t *testing.T) {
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
	if cfg["auto_publish_breaker_enabled"] != true {
		t.Fatalf("default auto_publish_breaker_enabled = %v, want true", cfg["auto_publish_breaker_enabled"])
	}
	if cfg["auto_publish_breaker_threshold"] != float64(3) || cfg["auto_publish_breaker_window_minutes"] != float64(60) || cfg["auto_publish_breaker_cooldown_minutes"] != float64(60) {
		t.Fatalf("default breaker fields = %v/%v/%v, want 3/60/60",
			cfg["auto_publish_breaker_threshold"], cfg["auto_publish_breaker_window_minutes"], cfg["auto_publish_breaker_cooldown_minutes"])
	}

	// Save tuned values through the public API.
	cfg["auto_publish_breaker_threshold"] = 5
	cfg["auto_publish_breaker_window_minutes"] = 30
	cfg["auto_publish_breaker_cooldown_minutes"] = 15
	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, cfg)
	if resp.StatusCode != 200 {
		t.Fatalf("save mvp config status %d: %s", resp.StatusCode, body)
	}
	cfg = getConfig()
	if cfg["auto_publish_breaker_enabled"] != true || cfg["auto_publish_breaker_threshold"] != float64(5) || cfg["auto_publish_breaker_window_minutes"] != float64(30) || cfg["auto_publish_breaker_cooldown_minutes"] != float64(15) {
		t.Fatalf("saved breaker fields = %v/%v/%v/%v",
			cfg["auto_publish_breaker_enabled"], cfg["auto_publish_breaker_threshold"], cfg["auto_publish_breaker_window_minutes"], cfg["auto_publish_breaker_cooldown_minutes"])
	}

	// An explicit disable is preserved across save/load.
	cfg["auto_publish_breaker_enabled"] = false
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, cfg)
	if resp.StatusCode != 200 {
		t.Fatalf("disable breaker status %d: %s", resp.StatusCode, body)
	}
	cfg = getConfig()
	if cfg["auto_publish_breaker_enabled"] != false || cfg["auto_publish_breaker_threshold"] != float64(5) {
		t.Fatalf("disabled breaker fields = enabled %v threshold %v", cfg["auto_publish_breaker_enabled"], cfg["auto_publish_breaker_threshold"])
	}

	// Invalid breaker values must be rejected by the API.
	for _, tc := range []struct {
		key string
		val any
	}{
		{"auto_publish_breaker_threshold", 0},
		{"auto_publish_breaker_threshold", 101},
		{"auto_publish_breaker_window_minutes", 0},
		{"auto_publish_breaker_cooldown_minutes", 1441},
	} {
		bad := make(map[string]any, len(cfg))
		for k, v := range cfg {
			bad[k] = v
		}
		bad[tc.key] = tc.val
		resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, bad)
		if resp.StatusCode != 400 {
			t.Fatalf("invalid %s=%v should be 400, got %d: %s", tc.key, tc.val, resp.StatusCode, body)
		}
	}

	// The monitor surfaces the breaker configuration and open-session summary.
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
		AutoPublishBreaker map[string]any `json:"auto_publish_breaker"`
	}
	if err := json.Unmarshal(mbody, &mon); err != nil {
		t.Fatal(err)
	}
	if mon.AutoPublishBreaker == nil {
		t.Fatal("monitor missing auto_publish_breaker")
	}
	if mon.AutoPublishBreaker["enabled"] != false || mon.AutoPublishBreaker["threshold"] != float64(5) ||
		mon.AutoPublishBreaker["window_minutes"] != float64(30) || mon.AutoPublishBreaker["cooldown_minutes"] != float64(15) ||
		mon.AutoPublishBreaker["open_sessions"] != float64(0) {
		t.Fatalf("monitor auto_publish_breaker = %v", mon.AutoPublishBreaker)
	}
	if sessions, ok := mon.AutoPublishBreaker["sessions"].([]any); !ok || len(sessions) != 0 {
		t.Fatalf("monitor breaker sessions = %v, want empty array", mon.AutoPublishBreaker["sessions"])
	}

	// Legacy API payloads without the breaker fields get the safe defaults.
	for _, k := range []string{"auto_publish_breaker_enabled", "auto_publish_breaker_threshold", "auto_publish_breaker_window_minutes", "auto_publish_breaker_cooldown_minutes"} {
		delete(cfg, k)
	}
	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/config/mvp", adminKey, cfg)
	if resp.StatusCode != 200 {
		t.Fatalf("legacy mvp payload without breaker fields status %d: %s", resp.StatusCode, body)
	}
	cfg = getConfig()
	if cfg["auto_publish_breaker_enabled"] != true || cfg["auto_publish_breaker_threshold"] != float64(3) ||
		cfg["auto_publish_breaker_window_minutes"] != float64(60) || cfg["auto_publish_breaker_cooldown_minutes"] != float64(60) {
		t.Fatalf("legacy breaker defaults = %v/%v/%v/%v",
			cfg["auto_publish_breaker_enabled"], cfg["auto_publish_breaker_threshold"], cfg["auto_publish_breaker_window_minutes"], cfg["auto_publish_breaker_cooldown_minutes"])
	}
}
