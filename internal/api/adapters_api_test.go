package api

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Jarcem/SEAN/internal/config"
)

func adapterTestRepoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func adapterTestFreeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func adapterTestGetJSON(t *testing.T, url, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestAdminAdaptersManualLifecycle(t *testing.T) {
	adaptersDir := filepath.Join(adapterTestRepoRoot(), "integrations", "client-adapters")
	if _, err := os.Stat(filepath.Join(adaptersDir, "run_adapter.py")); err != nil {
		t.Skip("client adapter implementation not present")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	antAddr := adapterTestFreeAddr(t)
	srv, _, _, adminKey := testAPIServer(t, func(cfg *config.Config) {
		cfg.ClientAdaptersDir = adaptersDir
		cfg.PythonCommand = "python3"
		cfg.AdapterAntigravityAddr = antAddr
		cfg.AdapterMuseAddr = adapterTestFreeAddr(t)
		cfg.AdapterAgentKey = "test-adapter-key"
		cfg.AdapterBaseURL = "http://127.0.0.1:1"
	})
	defer srv.Adapters.StopAll()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, body := adapterTestGetJSON(t, ts.URL+"/api/admin/adapters", adminKey)
	if resp.StatusCode != 200 {
		t.Fatalf("list adapters = %d %s", resp.StatusCode, body)
	}
	var overview struct {
		Adapters []struct {
			Name          string `json:"name"`
			Status        string `json:"status"`
			Healthy       bool   `json:"healthy"`
			Listen        string `json:"listen"`
			KeySource     string `json:"key_source"`
			LastError     string `json:"last_error"`
			KeyConfigured bool   `json:"key_configured"`
		} `json:"adapters"`
		AutoStart        bool `json:"auto_start"`
		KeyEnvConfigured bool `json:"key_env_configured"`
	}
	if err := json.Unmarshal(body, &overview); err != nil {
		t.Fatalf("decode overview: %v (%s)", err, body)
	}
	if overview.AutoStart || len(overview.Adapters) != 2 {
		t.Fatalf("overview = %s", body)
	}
	for _, a := range overview.Adapters {
		if a.Status != "stopped" {
			t.Fatalf("adapter %s initial status = %q", a.Name, a.Status)
		}
	}

	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/admin/adapters/antigravity/start", adminKey, map[string]any{})
	if resp.StatusCode != 200 {
		t.Fatalf("start antigravity = %d %s", resp.StatusCode, body)
	}
	resp, body = adapterTestGetJSON(t, ts.URL+"/api/admin/adapters", adminKey)
	if resp.StatusCode != 200 {
		t.Fatalf("list after start = %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &overview); err != nil {
		t.Fatalf("decode overview after start: %v (%s)", err, body)
	}
	if overview.Adapters[0].Status != "running" || !overview.Adapters[0].Healthy {
		t.Fatalf("antigravity after start = %s", body)
	}
	if overview.Adapters[1].Status != "stopped" {
		t.Fatalf("muse started unexpectedly: %s", body)
	}

	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/admin/adapters/antigravity/stop", adminKey, map[string]any{})
	if resp.StatusCode != 200 {
		t.Fatalf("stop antigravity = %d %s", resp.StatusCode, body)
	}
	resp, body = adapterTestGetJSON(t, ts.URL+"/api/admin/adapters", adminKey)
	if resp.StatusCode != 200 {
		t.Fatalf("list after stop = %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &overview); err != nil {
		t.Fatalf("decode overview after stop: %v (%s)", err, body)
	}
	if overview.Adapters[0].Status != "stopped" {
		t.Fatalf("antigravity after stop = %s", body)
	}

	resp, body = postJSON(t, http.DefaultClient, ts.URL+"/api/admin/adapters/unknown/start", adminKey, map[string]any{})
	if resp.StatusCode != 404 {
		t.Fatalf("unknown adapter start = %d %s", resp.StatusCode, body)
	}
}

func TestAdminAdapterStartRequiresMaintainScope(t *testing.T) {
	f := newACLIsolationFixture(t)
	token := createScopedAdminKey(t, f, "narrow-adapter-admin", []string{"knowledge/*:read"})
	resp, _ := adminScopedRequest(t, http.DefaultClient, http.MethodPost, f.ts.URL+"/api/admin/adapters/antigravity/start", token, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("narrow admin start status = %d, want 403", resp.StatusCode)
	}
	resp, _ = adminScopedRequest(t, http.DefaultClient, http.MethodPost, f.ts.URL+"/api/admin/adapters/antigravity/stop", token, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("narrow admin stop status = %d, want 403", resp.StatusCode)
	}
	resp, _ = adminScopedRequest(t, http.DefaultClient, http.MethodGet, f.ts.URL+"/api/admin/adapters", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("narrow admin list status = %d, want 200", resp.StatusCode)
	}
}
