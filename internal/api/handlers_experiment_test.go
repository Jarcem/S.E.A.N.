package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExperimentConfigEndpoint(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	get := func() map[string]any {
		req, _ := http.NewRequest("GET", ts.URL+"/api/config/experiment", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("get experiment = %d: %s", resp.StatusCode, body)
		}
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if cfg := get(); cfg["id"] != "" {
		t.Fatalf("empty experiment expected, got %+v", cfg)
	}

	resp, body := postJSON(t, http.DefaultClient, ts.URL+"/api/config/experiment", adminKey, map[string]any{"id": "exp-http", "enabled": true, "ratio": 0.5, "salt": "s"})
	if resp.StatusCode != 200 {
		t.Fatalf("set experiment = %d: %s", resp.StatusCode, body)
	}
	cfg := get()
	if cfg["id"] != "exp-http" || cfg["enabled"] != true {
		t.Fatalf("experiment not persisted: %+v", cfg)
	}
}
