package updatecheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func releaseServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if !strings.Contains(r.Header.Get("Accept"), "github") {
			t.Errorf("Accept = %q, want GitHub JSON media type", r.Header.Get("Accept"))
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("User-Agent is empty")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckUpdateAvailable(t *testing.T) {
	srv := releaseServer(t, 200, `{"tag_name":"v1.2.3","name":"SEAN v1.2.3","html_url":"https://github.com/Jarcem/SEAN/releases/tag/v1.2.3","published_at":"2026-12-27T00:00:00Z","prerelease":false,"draft":false}`)
	c := &Checker{ReleaseAPI: srv.URL, CurrentVersion: "1.0.2", Client: srv.Client(), Now: func() time.Time { return time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC) }}
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if res.Status != "ok" || !res.UpdateAvailable || res.LatestVersion != "1.2.3" || res.LatestTag != "v1.2.3" || res.CurrentVersion != "1.0.2" {
		t.Fatalf("result = %+v", res)
	}
	if res.CheckedAt != "2026-12-27T10:00:00Z" || res.Source != Source || res.LatestURL == "" {
		t.Fatalf("metadata = %+v", res)
	}
}

func TestCheckUpToDateAndPrefixes(t *testing.T) {
	for _, tag := range []string{"v1.0.2", "1.0.2", "v1.0.2+build.5"} {
		srv := releaseServer(t, 200, `{"tag_name":"`+tag+`","name":"SEAN","html_url":"https://example.test/release"}`)
		c := &Checker{ReleaseAPI: srv.URL, CurrentVersion: "1.0.2", Client: srv.Client()}
		res, err := c.Check(context.Background())
		if err != nil {
			t.Fatalf("tag %q: %v", tag, err)
		}
		if res.UpdateAvailable || res.Status != "ok" || res.LatestVersion != "1.0.2" {
			t.Fatalf("tag %q result = %+v", tag, res)
		}
	}
}

func TestCheckErrorsAreReported(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"http_404", 404, `{"message":"Not Found"}`, "HTTP 404"},
		{"invalid_json", 200, `not-json`, "decode GitHub release JSON"},
		{"empty_tag", 200, `{"tag_name":""}`, "no tag_name"},
		{"invalid_tag", 200, `{"tag_name":"nightly"}`, "invalid GitHub release tag"},
		{"prerelease", 200, `{"tag_name":"v9.9.9","prerelease":true}`, "draft or pre-release"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := releaseServer(t, tc.status, tc.body)
			c := &Checker{ReleaseAPI: srv.URL, CurrentVersion: "1.0.2", Client: srv.Client()}
			res, err := c.Check(context.Background())
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if res.Status != "error" || !strings.Contains(res.Error, tc.want) || res.UpdateAvailable {
				t.Fatalf("result = %+v (want error containing %q)", res, tc.want)
			}
			if res.CurrentVersion != "1.0.2" || res.CheckedAt == "" || res.ReleaseAPI != srv.URL {
				t.Fatalf("error result metadata = %+v", res)
			}
		})
	}
}

func TestCheckHTTPTimeoutOrContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			w.WriteHeader(200)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	c := &Checker{ReleaseAPI: srv.URL, CurrentVersion: "1.0.2", Client: srv.Client()}
	res, err := c.Check(ctx)
	if err == nil || res.Status != "error" {
		t.Fatalf("expected context error, got %+v err=%v", res, err)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.2", "1.0.2", 0},
		{"v1.0.2", "1.0.2", 0},
		{"1.0.3", "1.0.2", 1},
		{"1.0.2", "1.0.3", -1},
		{"1.10.0", "1.9.9", 1},
		{"2.0", "1.9.9", 1},
		{"1.0.0", "1.0.0-rc1", 1},
		{"1.0.0-rc1", "1.0.0", -1},
	}
	for _, tc := range cases {
		got, err := CompareVersions(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareVersions(%q,%q): %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Fatalf("CompareVersions(%q,%q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	for _, bad := range []string{"", "nightly", "1.x.3", "1.2.3.4"} {
		if _, err := CompareVersions(bad, "1.0.2"); err == nil {
			t.Fatalf("CompareVersions(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestNewUsesEnvOverrides(t *testing.T) {
	t.Setenv("SEAN_UPDATE_CHECK_URL", "https://mirror.example/releases/latest")
	t.Setenv("SEAN_UPDATE_CHECK_TOKEN", "tok")
	c := New("1.0.2")
	if c.ReleaseAPI != "https://mirror.example/releases/latest" || c.Token != "tok" || c.CurrentVersion != "1.0.2" {
		t.Fatalf("checker = %+v", c)
	}
}

func TestDefaultReleaseAPIUsesRenamedRepository(t *testing.T) {
	const want = "https://api.github.com/repos/Jarcem/SEAN/releases/latest"
	if DefaultReleaseAPI != want {
		t.Fatalf("DefaultReleaseAPI = %q, want %q", DefaultReleaseAPI, want)
	}
}
