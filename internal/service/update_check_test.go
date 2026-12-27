package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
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
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `","name":"SEAN ` + tag + `","html_url":"https://github.com/Jarcem/S.E.A.N./releases/tag/` + tag + `","published_at":"2026-12-27T00:00:00Z"}`))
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
	srv := updateCheckServer(t, "v1.0.2", nil)
	t.Setenv("SEAN_UPDATE_CHECK_URL", srv.URL)
	res, err := s.RunUpdateCheck(ctx)
	if err != nil {
		t.Fatalf("RunUpdateCheck: %v", err)
	}
	if res.UpdateAvailable || res.Status != "ok" || res.LatestVersion != "1.0.2" {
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
