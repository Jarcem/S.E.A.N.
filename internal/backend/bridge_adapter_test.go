package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Jarcem/SEAN/internal/bridge"
)

func TestBridgeSearchIndexKeepsLegacyContract(t *testing.T) {
	var raw map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/index" {
			t.Errorf("got %s %s, want POST /index", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	b := NewBridgeSearch(srv.URL)
	chunks := []IndexChunk{{ID: "c1", KnowledgeID: "k1", Text: "alpha", Embedding: []float64{0.1, 0.2}, ACLPolicyID: "acl", Page: 1, Metadata: map[string]any{"k": "v"}}}
	if err := b.Index(context.Background(), chunks); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["replace_knowledge_ids"]; ok {
		t.Fatal("old Index must not send replace_knowledge_ids")
	}
	var got []bridge.IndexChunk
	if err := json.Unmarshal(raw["chunks"], &got); err != nil {
		t.Fatal(err)
	}
	want := []bridge.IndexChunk{{ID: "c1", KnowledgeID: "k1", Text: "alpha", Embedding: []float64{0.1, 0.2}, ACLPolicyID: "acl", Page: 1, Metadata: map[string]any{"k": "v"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("chunks = %+v, want %+v", got, want)
	}
}

func TestBridgeSearchImplementsReplacingIndexerAndMaintenanceBackend(t *testing.T) {
	var indexCalls, maintainCalls, statsCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index":
			indexCalls++
			var req struct {
				Chunks              []bridge.IndexChunk `json:"chunks"`
				ReplaceKnowledgeIDs []string            `json:"replace_knowledge_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(req.ReplaceKnowledgeIDs, []string{"k1", "k2"}) {
				t.Errorf("replace ids = %v", req.ReplaceKnowledgeIDs)
			}
			if len(req.Chunks) != 1 || req.Chunks[0].ID != "c1" || req.Chunks[0].KnowledgeID != "k1" {
				t.Errorf("chunks = %+v", req.Chunks)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"indexed":                1,
				"version":                9,
				"replaced_knowledge_ids": []string{"k1", "k2"},
				"removed_chunks":         2,
			})
		case "/maintain":
			maintainCalls++
			var req struct {
				CleanupOlderThanSeconds *int `json:"cleanup_older_than_seconds"`
				DeleteUnverified        bool `json:"delete_unverified"`
				Compact                 bool `json:"compact"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if req.CleanupOlderThanSeconds == nil || *req.CleanupOlderThanSeconds != 0 {
				t.Errorf("cleanup window = %v, want explicit 0", req.CleanupOlderThanSeconds)
			}
			if !req.DeleteUnverified || !req.Compact {
				t.Errorf("maintain flags = %+v", req)
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"job_id": "mnt-9", "status": "running"})
		case "/stats":
			statsCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":         9,
				"rows":            42,
				"deleted_rows":    1,
				"fragments":       3,
				"small_fragments": 1,
				"total_bytes":     9000,
				"indices":         []string{"id_idx", "text_idx"},
				"fts_ready":       true,
				"embedding_dim":   4096,
				"last_maintenance": map[string]any{
					"at": "2026-12-31T01:02:03Z", "ok": true, "error": "",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := NewBridgeSearch(srv.URL)
	replacer, ok := interface{}(b).(ReplacingIndexer)
	if !ok {
		t.Fatal("BridgeSearch must implement ReplacingIndexer")
	}
	res, err := replacer.IndexWithReplace(context.Background(), []IndexChunk{{ID: "c1", KnowledgeID: "k1"}}, []string{"k1", "k2"})
	if err != nil {
		t.Fatal(err)
	}
	want := IndexResult{Indexed: 1, Version: 9, ReplacedKnowledgeIDs: []string{"k1", "k2"}, RemovedChunks: 2}
	if !reflect.DeepEqual(res, want) {
		t.Fatalf("result = %+v, want %+v", res, want)
	}

	maintainer, ok := interface{}(b).(MaintenanceBackend)
	if !ok {
		t.Fatal("BridgeSearch must implement MaintenanceBackend")
	}
	jobID, err := maintainer.Maintain(context.Background(), MaintenanceRequest{CleanupOlderThanSeconds: 0, DeleteUnverified: true, Compact: true})
	if err != nil {
		t.Fatal(err)
	}
	if jobID != "mnt-9" {
		t.Fatalf("job id = %q", jobID)
	}

	stats, err := maintainer.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Version != 9 || stats.Rows != 42 || stats.DeletedRows != 1 || stats.Fragments != 3 ||
		stats.SmallFragments != 1 || stats.TotalBytes != 9000 || !stats.FTSReady {
		t.Fatalf("stats = %+v", stats)
	}
	if !reflect.DeepEqual(stats.Indices, []string{"id_idx", "text_idx"}) {
		t.Fatalf("indices = %v", stats.Indices)
	}
	if stats.LastMaintenance.At != "2026-12-31T01:02:03Z" || !stats.LastMaintenance.OK || stats.LastMaintenance.Error != "" {
		t.Fatalf("last maintenance = %+v", stats.LastMaintenance)
	}
	if indexCalls != 1 || maintainCalls != 1 || statsCalls != 1 {
		t.Fatalf("calls index=%d maintain=%d stats=%d", indexCalls, maintainCalls, statsCalls)
	}
}

func TestBridgeSearchStatsWithNullLastMaintenance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":          1,
			"rows":             0,
			"indices":          nil,
			"last_maintenance": nil,
		})
	}))
	defer srv.Close()

	stats, err := NewBridgeSearch(srv.URL).Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.LastMaintenance.At != "" || stats.LastMaintenance.OK {
		t.Fatalf("last maintenance = %+v, want zero value", stats.LastMaintenance)
	}
	if stats.Indices != nil {
		// nil and empty are both acceptable for a fresh worker; ensure no panic.
		t.Logf("indices = %#v", stats.Indices)
	}
}
