package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// Self-restart handoff helpers. The current process writes active admin
// sessions to a short-lived 0600 file in the data dir, passes its random nonce
// (and, on Unix, the duplicated HTTP listener fd) through the environment, and
// replaces itself with the same executable. The next process imports the
// sessions, removes the file and adopts the listener so in-flight clients are
// not refused while the new process initializes.
const (
	restartHandoffEnv     = "SEAN_RESTART_HANDOFF"
	listenerFDEnv         = "SEAN_LISTENER_FD"
	restartSessionsPrefix = ".sean-restart-sessions-"
)

func newRestartNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// consumeRestartNonce returns the handoff nonce inherited from a self-restart
// and removes it from the environment so it cannot leak to child processes.
func consumeRestartNonce() string {
	v := strings.TrimSpace(os.Getenv(restartHandoffEnv))
	if v != "" {
		_ = os.Unsetenv(restartHandoffEnv)
	}
	return v
}

func listenerFDValue(f *os.File) string {
	if f == nil {
		return ""
	}
	return strconv.Itoa(int(f.Fd()))
}

func restartSessionsPath(dataDir, nonce string) string {
	return filepath.Join(dataDir, restartSessionsPrefix+nonce+".json")
}

func writeRestartSessions(dataDir, nonce string, sessions *auth.SessionStore) error {
	exported := sessions.ExportSessions()
	if len(exported) == 0 {
		return nil
	}
	raw, err := json.Marshal(exported)
	if err != nil {
		return fmt.Errorf("marshal restart sessions: %w", err)
	}
	if err := os.WriteFile(restartSessionsPath(dataDir, nonce), raw, 0o600); err != nil {
		return fmt.Errorf("write restart sessions: %w", err)
	}
	return nil
}

// cleanupStaleRestartSessions removes leftover handoff files from a failed
// replacement startup. Fresh handoff files (including the one being restored)
// are left alone.
func cleanupStaleRestartSessions(dataDir string) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), restartSessionsPrefix) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		if time.Since(info.ModTime()) > 10*time.Minute {
			_ = os.Remove(filepath.Join(dataDir, e.Name()))
		}
	}
}

// restoreRestartSessions imports sessions handed off by a self-restart. API
// key sessions are only restored when the key still exists and is active in
// the newly opened database (so switching to another database never carries
// old credentials across). User principals are restored if unexpired.
func restoreRestartSessions(ctx context.Context, st *store.Store, sessions *auth.SessionStore, dataDir, nonce string) int {
	path := restartSessionsPath(dataDir, nonce)
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	_ = os.Remove(path)
	var stored []auth.Session
	if err := json.Unmarshal(raw, &stored); err != nil {
		log.Printf("sean: ignoring malformed self-restart session handoff: %v", err)
		return 0
	}
	now := time.Now()
	valid := make([]auth.Session, 0, len(stored))
	for _, sess := range stored {
		if sess.Token == "" || sess.Expired(now) {
			continue
		}
		if sess.Principal.Kind == auth.ActorTypeAPIKey {
			key, kerr := st.GetAPIKey(ctx, sess.Principal.ID)
			if kerr != nil || !auth.PrincipalFromAPIKey(key).IsActive(now) {
				continue
			}
		}
		valid = append(valid, sess)
	}
	n := sessions.ImportSessions(valid)
	if n > 0 {
		log.Printf("sean: restored %d admin session(s) across self-restart", n)
	}
	return n
}

// openHTTPListener adopts the inherited listener fd during a self-restart, or
// binds a fresh TCP listener on normal startup. The inherited fd keeps the
// kernel accept queue open while the new process initializes, avoiding
// connection-refused gaps between restarts.
func openHTTPListener(addr string) (net.Listener, error) {
	if raw := strings.TrimSpace(os.Getenv(listenerFDEnv)); raw != "" {
		_ = os.Unsetenv(listenerFDEnv)
		if fd, err := strconv.Atoi(raw); err == nil && fd >= 3 {
			f := os.NewFile(uintptr(fd), "sean-listener")
			if f != nil {
				ln, lerr := net.FileListener(f)
				_ = f.Close()
				if lerr == nil {
					log.Printf("sean: inherited HTTP listener fd %d (%s)", fd, ln.Addr())
					return ln, nil
				}
				log.Printf("sean: inherited listener fd %d unusable: %v; binding %s", fd, lerr, addr)
			}
		}
	}
	return net.Listen("tcp", addr)
}

// restartEnv returns the current environment with the given keys replaced or
// appended. Handoff/restart vars are always replaced so a stale value cannot
// leak into a later restart.
func restartEnv(extra map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra))
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if _, replace := extra[key]; replace {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}
