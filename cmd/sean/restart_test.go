package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func TestRestartSessionHandoffAndStaleCleanup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := auth.NewSessionStore(time.Hour)
	if _, err := src.Create(auth.Principal{Kind: auth.ActorTypeUser, ID: "user_admin", Name: "Admin", Role: "admin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Create(auth.Principal{Kind: auth.ActorTypeUser, ID: "user_other", Name: "Other", Role: "reviewer"}); err != nil {
		t.Fatal(err)
	}
	nonce, err := newRestartNonce()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeRestartSessions(dir, nonce, src); err != nil {
		t.Fatalf("writeRestartSessions: %v", err)
	}
	path := restartSessionsPath(dir, nonce)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("handoff file: %v", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("handoff file mode = %v, want no group/other permissions", info.Mode().Perm())
	}
	// The replacement process needs a store for API-key session validation; user
	// principals are restored without touching it.
	st, err := store.Open(ctx, config.Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dst := auth.NewSessionStore(time.Hour)
	if n := restoreRestartSessions(ctx, st, dst, dir, nonce); n != 2 {
		t.Fatalf("restored sessions = %d, want 2", n)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("handoff file still exists after restore: %v", err)
	}
	if dst.Len() != 2 {
		t.Fatalf("session store len = %d, want 2", dst.Len())
	}
	// Stale handoff files are removed, fresh ones are preserved.
	stale := filepath.Join(dir, restartSessionsPrefix+"stale.json")
	if err := os.WriteFile(stale, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(dir, restartSessionsPrefix+"fresh.json")
	if err := os.WriteFile(fresh, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanupStaleRestartSessions(dir)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale handoff file was not removed: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh handoff file removed: %v", err)
	}
}

func TestRestartEnvReplacesKeys(t *testing.T) {
	t.Setenv(listenerFDEnv, "99")
	t.Setenv(restartHandoffEnv, "old")
	env := restartEnv(map[string]string{listenerFDEnv: "12", restartHandoffEnv: "new"})
	seen := map[string]string{}
	for _, kv := range env {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				seen[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	if seen[listenerFDEnv] != "12" || seen[restartHandoffEnv] != "new" {
		t.Fatalf("restart env = %v/%v", seen[listenerFDEnv], seen[restartHandoffEnv])
	}
}
