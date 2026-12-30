package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/version"
)

func updateCheckServer(t *testing.T, tag string, status *int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != nil {
			atomic.StoreInt32(status, 1)
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(tag, "HTTP500") {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"message":"error"}`))
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `","name":"SEAN ` + tag + `","html_url":"https://github.com/Jarcem/SEAN/releases/tag/` + tag + `","published_at":"2026-12-27T00:00:00Z"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRunUpdateCheckStoresStatusAndAuditsOnce(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	srv := updateCheckServer(t, "v9.9.9", nil)
	t.Setenv("SEAN_UPDATE_CHECK_URL", srv.URL)

	before, err := s.UpdateCheckStatus(ctx)
	if err != nil || before.Status != "not_checked" || before.CurrentVersion == "" {
		t.Fatalf("initial status = %+v err=%v", before, err)
	}

	res, err := s.RunUpdateCheck(ctx)
	if err != nil {
		t.Fatalf("RunUpdateCheck: %v", err)
	}
	if res.Status != "ok" || !res.UpdateAvailable || res.LatestVersion != "9.9.9" || res.LatestTag != "v9.9.9" {
		t.Fatalf("result = %+v", res)
	}
	stored, err := s.UpdateCheckStatus(ctx)
	if err != nil || stored.Status != "ok" || !stored.UpdateAvailable || stored.LatestURL == "" {
		t.Fatalf("stored status = %+v err=%v", stored, err)
	}
	// A second identical check must not duplicate the audit notification.
	if _, err := s.RunUpdateCheck(ctx); err != nil {
		t.Fatalf("second RunUpdateCheck: %v", err)
	}
	events, err := st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Action == "update_available" {
			n++
			if e.ResourceID != "9.9.9" || !strings.Contains(e.Detail, "current=") {
				t.Fatalf("update audit = %+v", e)
			}
		}
	}
	if n != 1 {
		t.Fatalf("update_available audit count = %d, want 1", n)
	}
}

func TestRunUpdateCheckUpToDate(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	srv := updateCheckServer(t, "v"+version.Version, nil)
	t.Setenv("SEAN_UPDATE_CHECK_URL", srv.URL)
	res, err := s.RunUpdateCheck(ctx)
	if err != nil {
		t.Fatalf("RunUpdateCheck: %v", err)
	}
	if res.UpdateAvailable || res.Status != "ok" || res.LatestVersion != version.Version {
		t.Fatalf("result = %+v", res)
	}
	events, _ := st.ListAudit(ctx, 100, 0)
	for _, e := range events {
		if e.Action == "update_available" {
			t.Fatalf("unexpected update audit when up to date: %+v", e)
		}
	}
}

func TestRunUpdateCheckErrorPersistsAndPreservesLastSuccess(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	okSrv := updateCheckServer(t, "v9.9.9", nil)
	t.Setenv("SEAN_UPDATE_CHECK_URL", okSrv.URL)
	if _, err := s.RunUpdateCheck(ctx); err != nil {
		t.Fatalf("initial check: %v", err)
	}
	badSrv := updateCheckServer(t, "HTTP500", nil)
	t.Setenv("SEAN_UPDATE_CHECK_URL", badSrv.URL)
	res, err := s.RunUpdateCheck(ctx)
	if err == nil {
		t.Fatal("expected error from HTTP 500")
	}
	if res.Status != "error" || res.Error == "" || res.CheckedAt == "" {
		t.Fatalf("error result = %+v", res)
	}
	// Last known release metadata is preserved for operators.
	if res.LatestVersion != "9.9.9" || !res.UpdateAvailable {
		t.Fatalf("last successful metadata lost: %+v", res)
	}
	stored, _ := s.UpdateCheckStatus(ctx)
	if stored.Status != "error" || stored.LatestVersion != "9.9.9" {
		t.Fatalf("stored error status = %+v", stored)
	}
}

func TestUpdateCheckEndpointOverrideFromEnv(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	var hit int32
	srv := updateCheckServer(t, "v9.9.9", &hit)
	t.Setenv("SEAN_UPDATE_CHECK_URL", srv.URL)
	if _, err := s.RunUpdateCheck(ctx); err != nil {
		t.Fatalf("RunUpdateCheck: %v", err)
	}
	if atomic.LoadInt32(&hit) == 0 {
		t.Fatal("SEAN_UPDATE_CHECK_URL override was not used")
	}
}

func TestUpdateCheckConfigDefaultsAndEnvFallback(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	t.Setenv("SEAN_UPDATE_CHECK_ENABLED", "false")
	t.Setenv("SEAN_UPDATE_CHECK_INTERVAL", "15m")
	t.Setenv("SEAN_UPDATE_CHECK_URL", "https://mirror.example/releases/latest")
	t.Setenv("SEAN_UPDATE_CHECK_TOKEN", "env-token")
	cfg, err := s.LoadUpdateCheckConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Enabled || cfg.IntervalMinutes != 15 || cfg.ReleaseAPIURL != "https://mirror.example/releases/latest" || cfg.Token != "env-token" || !cfg.TokenSet {
		t.Fatalf("env fallback config = %+v", cfg)
	}
}

func TestUpdateCheckConfigSaveValidationAndTokenPreservation(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	// Stored config overrides env for enabled/interval, while empty URL/token
	// still fall back to the environment.
	t.Setenv("SEAN_UPDATE_CHECK_ENABLED", "true")
	t.Setenv("SEAN_UPDATE_CHECK_INTERVAL", "5m")
	t.Setenv("SEAN_UPDATE_CHECK_URL", "https://env.example/releases/latest")
	t.Setenv("SEAN_UPDATE_CHECK_TOKEN", "env-token")
	saved, err := s.SaveUpdateCheckConfig(ctx, UpdateCheckConfig{Enabled: false, IntervalMinutes: 30, ReleaseAPIURL: "", Token: "stored-token"}, "admin")
	if err != nil {
		t.Fatalf("SaveUpdateCheckConfig: %v", err)
	}
	if saved.Enabled || saved.IntervalMinutes != 30 || !saved.TokenSet {
		t.Fatalf("saved config = %+v", saved)
	}
	loaded, err := s.LoadUpdateCheckConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Enabled || loaded.IntervalMinutes != 30 {
		t.Fatalf("stored config did not override env: %+v", loaded)
	}
	if loaded.ReleaseAPIURL != "https://env.example/releases/latest" || loaded.Token != "stored-token" {
		t.Fatalf("fallback/preservation config = %+v", loaded)
	}
	// Saving with an empty token preserves the stored token (and does not
	// persist the environment token when none was stored).
	saved2, err := s.SaveUpdateCheckConfig(ctx, UpdateCheckConfig{Enabled: true, IntervalMinutes: 45, ReleaseAPIURL: "https://saved.example/latest", Token: ""}, "admin")
	if err != nil {
		t.Fatalf("second save: %v", err)
	}
	if saved2.Token != "stored-token" || !saved2.TokenSet || saved2.IntervalMinutes != 45 {
		t.Fatalf("token preservation = %+v", saved2)
	}
	// Validation errors.
	for _, bad := range []UpdateCheckConfig{
		{Enabled: true, IntervalMinutes: 0},
		{Enabled: true, IntervalMinutes: 10081},
		{Enabled: true, IntervalMinutes: 60, ReleaseAPIURL: "ftp://example.test/latest"},
		{Enabled: true, IntervalMinutes: 60, ReleaseAPIURL: "not-a-url"},
	} {
		if _, err := s.SaveUpdateCheckConfig(ctx, bad, "admin"); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
	// Config change audit is written.
	events, _ := st.ListAudit(ctx, 100, 0)
	found := false
	for _, e := range events {
		if e.Action == "config_change" && e.ResourceType == "update_check_config" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("update_check_config config_change audit not found")
	}
}

func TestRunUpdateCheckUsesPersistedConfig(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	srv := updateCheckServer(t, "v9.9.9", nil)
	// Persist the mock URL in config; env URL points elsewhere to prove the
	// stored config wins.
	t.Setenv("SEAN_UPDATE_CHECK_URL", "http://127.0.0.1:1/unreachable")
	if _, err := s.SaveUpdateCheckConfig(ctx, UpdateCheckConfig{Enabled: true, IntervalMinutes: 60, ReleaseAPIURL: srv.URL}, "admin"); err != nil {
		t.Fatal(err)
	}
	res, err := s.RunUpdateCheck(ctx)
	if err != nil {
		t.Fatalf("RunUpdateCheck: %v", err)
	}
	if !res.UpdateAvailable || res.LatestVersion != "9.9.9" {
		t.Fatalf("result = %+v", res)
	}
}

// TestSaveUpdateCheckConfigSignalsWake verifies that the background checker is
// notified whenever the persisted config changes, so enabled/disabled and
// interval changes take effect without waiting for the previous timer or a
// restart.
func TestSaveUpdateCheckConfigSignalsWake(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	// Drain any startup signal.
	select {
	case <-s.UpdateCheckConfigChanged():
	default:
	}
	if _, err := s.SaveUpdateCheckConfig(ctx, UpdateCheckConfig{Enabled: false, IntervalMinutes: 15}, "admin"); err != nil {
		t.Fatalf("SaveUpdateCheckConfig: %v", err)
	}
	select {
	case <-s.UpdateCheckConfigChanged():
	case <-time.After(time.Second):
		t.Fatal("saving update-check config did not signal the background checker")
	}
}
