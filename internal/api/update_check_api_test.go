package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMonitorUpdateCheckStatus(t *testing.T) {
	f := newACLIsolationFixture(t)
	fetchUpdate := func() map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, f.ts.URL+"/api/admin/monitor", nil)
		req.Header.Set("Authorization", "Bearer "+f.adminKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("monitor = %d: %s", resp.StatusCode, raw)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		upd, ok := out["update"].(map[string]any)
		if !ok {
			t.Fatalf("monitor missing update block: %s", raw)
		}
		return upd
	}

	// Before any check has run, the monitor reports an explicit not_checked state.
	initial := fetchUpdate()
	if got := initial["status"]; got != "not_checked" {
		t.Fatalf("initial update.status = %v, want not_checked", got)
	}
	if got := initial["current_version"]; got == "" || got == nil {
		t.Fatalf("initial update.current_version missing: %+v", initial)
	}

	// A successful background check result is visible through the monitor API.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","name":"SEAN v9.9.9","html_url":"https://github.com/Jarcem/S.E.A.N./releases/tag/v9.9.9","published_at":"2026-12-27T00:00:00Z"}`))
	}))
	defer srv.Close()
	t.Setenv("SEAN_UPDATE_CHECK_URL", srv.URL)
	if _, err := f.srv.Svc.RunUpdateCheck(context.Background()); err != nil {
		t.Fatalf("RunUpdateCheck: %v", err)
	}
	upd := fetchUpdate()
	if upd["status"] != "ok" || upd["update_available"] != true || upd["latest_version"] != "9.9.9" {
		t.Fatalf("monitor update block = %+v", upd)
	}
	if upd["latest_url"] == "" || upd["latest_url"] == nil || upd["checked_at"] == "" || upd["checked_at"] == nil {
		t.Fatalf("monitor update metadata missing: %+v", upd)
	}
}

func TestUpdateCheckConfigAPI(t *testing.T) {
	f := newACLIsolationFixture(t)
	ctx := context.Background()
	base := f.ts.URL + "/api/config/update-check"

	do := func(method string, body any) (*http.Response, map[string]any, []byte) {
		t.Helper()
		var resp *http.Response
		var raw []byte
		if body == nil {
			req, _ := http.NewRequest(method, base, nil)
			req.Header.Set("Authorization", "Bearer "+f.adminKey)
			var err error
			resp, err = http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
		} else {
			resp, raw = postJSON(t, http.DefaultClient, base, f.adminKey, body)
		}
		defer resp.Body.Close()
		if len(raw) == 0 {
			raw, _ = io.ReadAll(resp.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp, out, raw
	}

	resp, out, raw := do(http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET update-check config = %d: %s", resp.StatusCode, raw)
	}
	if out["enabled"] != true || out["interval_minutes"] != float64(60) {
		t.Fatalf("initial update-check config = %+v", out)
	}
	if _, hasToken := out["token"]; hasToken {
		t.Fatalf("GET must not expose token: %s", raw)
	}

	// Validation failures.
	for _, bad := range []map[string]any{
		{"enabled": true, "interval_minutes": 0},
		{"enabled": true, "interval_minutes": 10081},
		{"enabled": true, "interval_minutes": 60, "release_api_url": "ftp://example.test/latest"},
	} {
		resp, _, _ := do(http.MethodPost, bad)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST invalid update-check config %+v = %d, want 400", bad, resp.StatusCode)
		}
	}

	// Save disabled config with a token: token must not be echoed.
	resp, out, raw = do(http.MethodPost, map[string]any{"enabled": false, "interval_minutes": 15, "release_api_url": "https://example.test/releases/latest", "token": "super-secret-token"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST update-check config = %d: %s", resp.StatusCode, raw)
	}
	if out["enabled"] != false || out["interval_minutes"] != float64(15) || out["token_set"] != true {
		t.Fatalf("saved update-check config = %+v", out)
	}
	if strings.Contains(string(raw), "super-secret-token") {
		t.Fatalf("POST response leaked token: %s", raw)
	}
	loaded, err := f.srv.Svc.LoadUpdateCheckConfig(ctx)
	if err != nil || loaded.Token != "super-secret-token" || loaded.Enabled || loaded.IntervalMinutes != 15 {
		t.Fatalf("stored update-check config = %+v err=%v", loaded, err)
	}
	// Empty token on a later save preserves the stored token.
	_, _, _ = do(http.MethodPost, map[string]any{"enabled": false, "interval_minutes": 20, "release_api_url": "", "token": ""})
	loaded, _ = f.srv.Svc.LoadUpdateCheckConfig(ctx)
	if loaded.Token != "super-secret-token" || loaded.IntervalMinutes != 20 {
		t.Fatalf("token preservation after empty save = %+v", loaded)
	}

	// Enabling with a mock release endpoint triggers an immediate background
	// check and the result becomes visible in the monitor.
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","name":"SEAN v9.9.9","html_url":"https://example.test/releases/v9.9.9","published_at":"2026-12-27T00:00:00Z"}`))
	}))
	defer release.Close()
	resp, out, raw = do(http.MethodPost, map[string]any{"enabled": true, "interval_minutes": 60, "release_api_url": release.URL, "token": ""})
	if resp.StatusCode != http.StatusOK || out["enabled"] != true {
		t.Fatalf("enable update-check = %d: %s", resp.StatusCode, raw)
	}
	// Wait for the async check to write monitor-visible status.
	deadline := time.Now().Add(4 * time.Second)
	for {
		req, _ := http.NewRequest(http.MethodGet, f.ts.URL+"/api/admin/monitor", nil)
		req.Header.Set("Authorization", "Bearer "+f.adminKey)
		mresp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		mraw, _ := io.ReadAll(mresp.Body)
		mresp.Body.Close()
		var monitor map[string]any
		_ = json.Unmarshal(mraw, &monitor)
		upd, _ := monitor["update"].(map[string]any)
		if upd != nil && upd["status"] == "ok" && upd["update_available"] == true && upd["latest_version"] == "9.9.9" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("monitor did not show async update check result: %s", mraw)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
