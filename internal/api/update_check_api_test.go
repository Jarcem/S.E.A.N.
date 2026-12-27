package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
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
