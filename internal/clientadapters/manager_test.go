package clientadapters

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestManagerDoesNotAutoStartAndLifecycle(t *testing.T) {
	root := repoRoot()
	adaptersDir := filepath.Join(root, "integrations", "client-adapters")
	if !fileExists(filepath.Join(adaptersDir, "run_adapter.py")) {
		t.Skip("client adapter implementation not present")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	m := NewManager(Config{
		AdaptersDir:     adaptersDir,
		PythonCommand:   "python3",
		BaseURL:         "http://127.0.0.1:1",
		AntigravityAddr: freeAddr(t),
		MuseAddr:        freeAddr(t),
		AgentKey:        "test-key",
		ReadyTimeout:    10 * time.Second,
	})
	defer m.StopAll()

	ov := m.Overview()
	if ov.AutoStart {
		t.Fatal("adapters must not be auto-started")
	}
	if len(ov.Adapters) != 2 {
		t.Fatalf("adapters = %d, want 2", len(ov.Adapters))
	}
	for _, st := range ov.Adapters {
		if st.Status != StatusStopped {
			t.Fatalf("adapter %s initial status = %q, want stopped", st.Name, st.Status)
		}
	}

	st, err := m.Start(context.Background(), "antigravity", "")
	if err != nil {
		t.Fatalf("start antigravity: %v", err)
	}
	if st.Status != StatusRunning || !st.Healthy || st.PID == 0 {
		t.Fatalf("antigravity status = %+v", st)
	}
	if st.KeySource != "env" || !st.KeyConfigured {
		t.Fatalf("antigravity key source = %q configured=%v", st.KeySource, st.KeyConfigured)
	}

	// Starting an already running adapter is idempotent.
	again, err := m.Start(context.Background(), "antigravity", "")
	if err != nil || again.Status != StatusRunning {
		t.Fatalf("idempotent start = %+v, %v", again, err)
	}

	ov = m.Overview()
	if ov.Adapters[0].Status != StatusRunning || !ov.Adapters[0].Healthy {
		t.Fatalf("overview running = %+v", ov.Adapters[0])
	}
	if ov.Adapters[1].Status != StatusStopped {
		t.Fatalf("muse started unexpectedly: %+v", ov.Adapters[1])
	}

	stopped, err := m.Stop(context.Background(), "antigravity")
	if err != nil {
		t.Fatalf("stop antigravity: %v", err)
	}
	if stopped.Status != StatusStopped || stopped.PID != 0 {
		t.Fatalf("stopped status = %+v", stopped)
	}

	// Stopping a stopped adapter is idempotent.
	if _, err := m.Stop(context.Background(), "antigravity"); err != nil {
		t.Fatalf("idempotent stop: %v", err)
	}

	// A request-supplied key overrides the env key for that start only.
	st, err = m.Start(context.Background(), "muse", "request-key")
	if err != nil {
		t.Fatalf("start muse: %v", err)
	}
	if st.KeySource != "request" || !st.KeyConfigured || st.Status != StatusRunning {
		t.Fatalf("muse status = %+v", st)
	}
	if _, err := m.Stop(context.Background(), "muse"); err != nil {
		t.Fatalf("stop muse: %v", err)
	}

	// Overview after stop does not claim a request-only key is still configured.
	ov = m.Overview()
	if ov.Adapters[1].KeySource != "" {
		t.Fatalf("muse key_source after stop = %q", ov.Adapters[1].KeySource)
	}
}

func TestManagerErrors(t *testing.T) {
	m := NewManager(Config{
		AdaptersDir:     filepath.Join(t.TempDir(), "missing"),
		PythonCommand:   "python3",
		AntigravityAddr: freeAddr(t),
		MuseAddr:        freeAddr(t),
	})
	defer m.StopAll()

	if _, err := m.Start(context.Background(), "nope", "key"); !errors.Is(err, ErrUnknownAdapter) {
		t.Fatalf("unknown adapter error = %v", err)
	}
	if _, err := m.Stop(context.Background(), "nope"); !errors.Is(err, ErrUnknownAdapter) {
		t.Fatalf("unknown adapter stop error = %v", err)
	}
	if _, err := m.Start(context.Background(), "antigravity", "key"); err == nil {
		t.Fatal("start with missing adapter dir succeeded")
	}
	if st := m.Overview().Adapters[0]; st.Status != StatusError || st.LastError == "" {
		t.Fatalf("missing dir status = %+v", st)
	}
}

func TestManagerRequiresKeyBeforeStarting(t *testing.T) {
	root := repoRoot()
	adaptersDir := filepath.Join(root, "integrations", "client-adapters")
	if !fileExists(filepath.Join(adaptersDir, "run_adapter.py")) {
		t.Skip("client adapter implementation not present")
	}
	m := NewManager(Config{
		AdaptersDir:     adaptersDir,
		PythonCommand:   "python3",
		AntigravityAddr: freeAddr(t),
		MuseAddr:        freeAddr(t),
		AgentKey:        "",
	})
	defer m.StopAll()
	if _, err := m.Start(context.Background(), "antigravity", ""); err == nil {
		t.Fatal("start without a key succeeded")
	}
	if st := m.Overview().Adapters[0]; st.Status != StatusError {
		t.Fatalf("status without key = %+v", st)
	}
}
func TestManagerRejectsNonLoopbackListen(t *testing.T) {
	root := repoRoot()
	adaptersDir := filepath.Join(root, "integrations", "client-adapters")
	if !fileExists(filepath.Join(adaptersDir, "run_adapter.py")) {
		t.Skip("client adapter implementation not present")
	}
	m := NewManager(Config{
		AdaptersDir:     adaptersDir,
		PythonCommand:   "python3",
		AntigravityAddr: "0.0.0.0:18080",
		MuseAddr:        "127.0.0.1:18081",
		AgentKey:        "test-key",
	})
	if _, err := m.Start(context.Background(), "antigravity", ""); err == nil {
		t.Fatal("non-loopback listen address was accepted")
	}
	if st := m.Overview().Adapters[0]; st.Status != StatusError || st.LastError == "" {
		t.Fatalf("non-loopback status = %+v", st)
	}
}
