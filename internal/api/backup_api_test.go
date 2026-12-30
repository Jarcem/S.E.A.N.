package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Jarcem/SEAN/internal/service"
)

func backupRequest(t *testing.T, url, token string) (*http.Response, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("build POST backup: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST backup: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

// lockBackupMutexForTest holds Service.backupMu so the handler observes the
// in-progress path deterministically without starting a real backup.
func lockBackupMutexForTest(t *testing.T, svc *service.Service) func() {
	t.Helper()
	v := reflect.ValueOf(svc).Elem().FieldByName("backupMu")
	if !v.IsValid() {
		t.Fatal("Service.backupMu field is missing")
	}
	mu := (*sync.Mutex)(unsafe.Pointer(v.UnsafeAddr()))
	mu.Lock()
	return mu.Unlock
}

func TestAdminBackupEndpointCompressesAndAudits(t *testing.T) {
	f := newACLIsolationFixture(t)
	resp, body := backupRequest(t, f.ts.URL+"/api/admin/backup", f.adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/backup = %d: %s, want 200", resp.StatusCode, body)
	}
	var out struct {
		BackupPath string `json:"backup_path"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.BackupPath == "" {
		t.Fatalf("decode backup response: %v (%s)", err, body)
	}
	if !strings.HasSuffix(out.BackupPath, ".db.gz") {
		t.Fatalf("backup_path = %q, want .db.gz archive", out.BackupPath)
	}
	if _, err := os.Stat(out.BackupPath); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}
	ctx := context.Background()
	if raw, ok, err := f.st.GetSetting(ctx, "backup_last_success_at"); err != nil || !ok || raw == "" {
		t.Fatalf("backup_last_success_at not recorded after manual API backup: ok=%v err=%v", ok, err)
	}
	events, err := f.st.ListAudit(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.Action != "backup" {
			continue
		}
		found = true
		if e.ResourceID != out.BackupPath {
			t.Fatalf("backup audit resource = %q, want %q", e.ResourceID, out.BackupPath)
		}
		if e.Actor == "" || e.Actor == "system" {
			t.Fatalf("manual backup audit actor = %q, want caller subject", e.Actor)
		}
		for _, want := range []string{"original_bytes=", "compressed_bytes=", "sha256=", "duration_ms="} {
			if !strings.Contains(e.Detail, want) {
				t.Fatalf("backup audit detail %q missing %q", e.Detail, want)
			}
		}
	}
	if !found {
		t.Fatal("manual backup did not write a backup audit entry")
	}
}

func TestAdminBackupEndpointConflictWhenInProgress(t *testing.T) {
	f := newACLIsolationFixture(t)
	unlock := lockBackupMutexForTest(t, f.srv.Svc)
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()

	resp, body := backupRequest(t, f.ts.URL+"/api/admin/backup", f.adminKey)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("POST /api/admin/backup during backup = %d: %s, want 409", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "E4091") && !strings.Contains(string(body), "in progress") {
		t.Fatalf("409 response body = %s, want conflict code/message", body)
	}
	if raw, ok, _ := f.st.GetSetting(context.Background(), "backup_last_success_at"); ok && raw != "" {
		t.Fatalf("conflicting backup unexpectedly updated backup_last_success_at=%q", raw)
	}

	locked = false
	unlock()
	resp, body = backupRequest(t, f.ts.URL+"/api/admin/backup", f.adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/backup after lock release = %d: %s, want 200", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), ".db.gz") {
		t.Fatalf("backup response after lock release = %s, want .db.gz path", body)
	}
}
