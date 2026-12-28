package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

func TestModelAndStorageConfigRequestAutoRestart(t *testing.T) {
	f := newACLIsolationFixture(t)
	reasons := make(chan string, 4)
	f.srv.RestartFunc = func(reason string) { reasons <- reason }

	// A no-op model save does not require or trigger a restart.
	resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/models", f.adminKey, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op model save = %d: %s", resp.StatusCode, body)
	}
	select {
	case r := <-reasons:
		t.Fatalf("no-op model save unexpectedly requested restart: %s", r)
	default:
	}

	// A model change requires a new process: return auto_restart=true and ask
	// the host supervisor to perform it.
	resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/models", f.adminKey, map[string]any{"llm_model": "gpt-restart-test"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("model save = %d: %s", resp.StatusCode, body)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode model save response: %v (%s)", err, body)
	}
	if out["restart_required"] != true || out["auto_restart"] != true {
		t.Fatalf("model save response = %+v, want restart_required/auto_restart true", out)
	}
	select {
	case r := <-reasons:
		if r != "model_config" {
			t.Fatalf("restart reason = %q, want model_config", r)
		}
	default:
		t.Fatal("model change did not request auto restart")
	}
	// Reading the pending config must not request another restart.
	req, _ := http.NewRequest(http.MethodGet, f.ts.URL+"/api/config/models", nil)
	req.Header.Set("Authorization", "Bearer "+f.adminKey)
	gresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	gresp.Body.Close()
	if gresp.StatusCode != http.StatusOK {
		t.Fatalf("GET model config = %d", gresp.StatusCode)
	}
	select {
	case r := <-reasons:
		t.Fatalf("GET model config unexpectedly requested restart: %s", r)
	default:
	}

	// A storage change (LanceDB path) does the same with reason storage_config.
	newPath := filepath.Join(t.TempDir(), "lancedb-restart")
	resp, body = postJSON(t, http.DefaultClient, f.ts.URL+"/api/config/storage", f.adminKey, map[string]any{"lancedb_path": newPath})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("storage save = %d: %s", resp.StatusCode, body)
	}
	out = nil
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode storage save response: %v (%s)", err, body)
	}
	if out["restart_required"] != true || out["auto_restart"] != true {
		t.Fatalf("storage save response = %+v, want restart_required/auto_restart true", out)
	}
	select {
	case r := <-reasons:
		if r != "storage_config" {
			t.Fatalf("restart reason = %q, want storage_config", r)
		}
	default:
		t.Fatal("storage change did not request auto restart")
	}
}
