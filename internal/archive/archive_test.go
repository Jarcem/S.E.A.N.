package archive

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestNewSelectsBackend(t *testing.T) {
	a, err := New(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("default backend: %v", err)
	}
	if a.Backend() != BackendLocal {
		t.Fatalf("default backend = %q, want local", a.Backend())
	}
	a, err = New(Config{Backend: " OSS ", DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("oss backend: %v", err)
	}
	if a.Backend() != BackendOSS {
		t.Fatalf("oss backend = %q, want oss", a.Backend())
	}
	if _, err := New(Config{Backend: "s3"}); err == nil {
		t.Fatal("unknown backend should fail")
	}
}

func TestLocalArchiverWritesUnderDataDir(t *testing.T) {
	dir := t.TempDir()
	a := NewLocal(dir)
	if a.Backend() != BackendLocal {
		t.Fatalf("backend = %q, want local", a.Backend())
	}
	want := filepath.Join(dir, "audit-archive", "audit-1.ndjson")
	loc, err := a.Store(context.Background(), AuditKind, "audit-1.ndjson", []byte("{\"id\":\"a\"}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if loc != want {
		t.Fatalf("location = %q, want %q", loc, want)
	}
	raw, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "{\"id\":\"a\"}\n" {
		t.Fatalf("archive content = %q", raw)
	}
	// A second archive in the same directory must not clobber the first.
	if _, err := a.Store(context.Background(), AuditKind, "audit-2.ndjson", []byte("second")); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(want); string(raw) != "{\"id\":\"a\"}\n" {
		t.Fatalf("first archive changed: %q", raw)
	}
}

func TestLocalArchiverRejectsTraversalAndMissingInputs(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "data")
	a := NewLocal(dir)
	cases := []struct {
		name     string
		kind     string
		fileName string
	}{
		{"traversal name", AuditKind, "../escape.ndjson"},
		{"separator name", AuditKind, "nested/file.ndjson"},
		{"dotdot name", AuditKind, ".."},
		{"empty name", AuditKind, ""},
		{"empty kind", "", "audit.ndjson"},
		{"traversal kind", "../kind", "audit.ndjson"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if loc, err := a.Store(context.Background(), tc.kind, tc.fileName, []byte("x")); err == nil {
				t.Fatalf("Store(%q,%q) succeeded with %q", tc.kind, tc.fileName, loc)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(parent, "escape.ndjson")); !os.IsNotExist(err) {
		t.Fatalf("archive escaped data directory: %v", err)
	}
	if _, err := NewLocal("").Store(context.Background(), AuditKind, "audit.ndjson", []byte("x")); err == nil {
		t.Fatal("empty data dir should fail")
	}
}

func TestLocalArchiverHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	if _, err := NewLocal(dir).Store(ctx, AuditKind, "audit.ndjson", []byte("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "audit-archive")); !os.IsNotExist(err) {
		t.Fatalf("canceled store created archive dir: %v", err)
	}
}

func TestOSSStubFailsExplicitlyWithoutNetworkOrFiles(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	dir := t.TempDir()
	a, err := New(Config{
		Backend:            BackendOSS,
		DataDir:            dir,
		OSSEndpoint:        srv.URL,
		OSSBucket:          "bucket",
		OSSRegion:          "region",
		OSSAccessKeyID:     "ak",
		OSSAccessKeySecret: "sk",
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.Backend() != BackendOSS {
		t.Fatalf("backend = %q, want oss", a.Backend())
	}
	loc, err := a.Store(context.Background(), AuditKind, "audit.ndjson", []byte("data"))
	if !errors.Is(err, ErrOSSNotConnected) {
		t.Fatalf("error = %v, want ErrOSSNotConnected", err)
	}
	if loc != "" {
		t.Fatalf("location = %q, want empty on failure", loc)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("OSS stub made %d network request(s), want 0", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("OSS stub created files under data dir: %v", entries)
	}
}
