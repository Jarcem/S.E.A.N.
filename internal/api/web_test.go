package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAdminConsoleAssetsServed guards the redesigned admin console bundle: the
// HTML must only reference assets the server actually serves, and every asset
// must keep the same strict CSP/no-store headers as the original admin shell.
func TestAdminConsoleAssetsServed(t *testing.T) {
	srv, _, _, _ := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	assets := []struct {
		path        string
		contentType string
	}{
		{"/admin/", "text/html"},
		{"/admin/admin.css", "text/css"},
		{"/admin/admin.js", "application/javascript"},
		{"/admin/admin-monitor.js", "application/javascript"},
		{"/admin/admin-config.js", "application/javascript"},
		{"/admin/admin-console.css", "text/css"},
		{"/admin/admin-config.css", "text/css"},
	}
	for _, asset := range assets {
		resp, err := http.Get(ts.URL + asset.path)
		if err != nil {
			t.Fatalf("GET %s: %v", asset.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", asset.path, resp.StatusCode)
		}
		if len(body) == 0 {
			t.Fatalf("GET %s returned an empty body", asset.path)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, asset.contentType) {
			t.Fatalf("GET %s Content-Type = %q, want %q", asset.path, ct, asset.contentType)
		}
		if cache := resp.Header.Get("Cache-Control"); cache != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want no-store", asset.path, cache)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "style-src 'self'", "script-src 'self'"} {
			if !strings.Contains(csp, want) {
				t.Fatalf("GET %s CSP = %q, missing %q", asset.path, csp, want)
			}
		}
	}
}
