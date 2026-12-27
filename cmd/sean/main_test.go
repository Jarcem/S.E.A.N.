package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// cleanEnv removes SEAN-related variables from the parent environment so the
// subprocess test controls its own config/data directory.
func cleanEnv() []string {
	out := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if strings.HasPrefix(key, "SEAN_") || strings.HasPrefix(key, "EMBEDDING_") || strings.HasPrefix(key, "LLM_") ||
			key == "DB_BACKEND" || key == "SQLITE_PATH" || key == "POSTGRES_DSN" ||
			key == "SEARCH_BACKEND" || key == "LANCEDB_PATH" || key == "MVP_CONFIG_SEED" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// TestStdioDoesNotStartScheduler guards the stdio bridge startup path: it must
// serve MCP without creating or enqueueing the scheduler-owned job table. An
// invalid API key stops the process right after authentication so the test can
// inspect the database state it would have created.
func TestStdioDoesNotStartScheduler(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "sean")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Env = os.Environ()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build sean binary: %v\n%s", err, out)
	}

	dataDir := filepath.Join(dir, "data")
	dbPath := filepath.Join(dataDir, "sean.db")
	cmd := exec.Command(bin, "-stdio")
	cmd.Env = append(cleanEnv(),
		"SEAN_DATA_DIR="+dataDir,
		"SEARCH_BACKEND=embedded",
		"SEAN_API_KEY=invalid-for-test",
		"MVP_CONFIG_SEED=1",
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("-stdio with an invalid API key unexpectedly succeeded:\n%s", out)
	}
	if !strings.Contains(string(out), "stdio authentication") {
		t.Fatalf("-stdio did not reach MCP authentication: %v\n%s", err, out)
	}

	st, err := store.Open(context.Background(), config.Config{DBBackend: "sqlite", SQLitePath: dbPath})
	if err != nil {
		t.Fatalf("open data dir database: %v", err)
	}
	defer st.Close()
	var tables int
	if err := st.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='scheduler_job'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatal("-stdio created the scheduler_job table; scheduler/maintenance jobs must not start in stdio mode")
	}
}
