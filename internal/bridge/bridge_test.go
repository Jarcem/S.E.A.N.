package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/parse" {
			t.Errorf("got %s %s, want POST /parse", r.Method, r.URL.Path)
		}
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Path != "/tmp/notes.md" {
			t.Errorf("path = %q, want /tmp/notes.md", req.Path)
		}
		_ = json.NewEncoder(w).Encode(ParseResult{
			Text:     "hello world",
			MIME:     "text/markdown",
			Items:    []ParseItem{{Page: 1, Text: "hello", Locator: map[string]any{"page": "1"}}},
			Metadata: map[string]any{"lang": "en"},
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	got, err := c.Parse(context.Background(), "/tmp/notes.md")
	if err != nil {
		t.Fatal(err)
	}
	want := ParseResult{
		Text:     "hello world",
		MIME:     "text/markdown",
		Items:    []ParseItem{{Page: 1, Text: "hello", Locator: map[string]any{"page": "1"}}},
		Metadata: map[string]any{"lang": "en"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestIndex(t *testing.T) {
	var got []IndexChunk
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/index" {
			t.Errorf("got %s %s, want POST /index", r.Method, r.URL.Path)
		}
		var req struct {
			Chunks []IndexChunk `json:"chunks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		got = req.Chunks
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	in := []IndexChunk{{
		ID:          "c1",
		KnowledgeID: "k1",
		Text:        "alpha",
		Embedding:   []float64{0.1, 0.2},
		ACLPolicyID: "acl-a",
		Page:        1,
		Metadata:    map[string]any{"k": "v"},
	}}
	if err := c.Index(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("got %+v, want %+v", got, in)
	}
}

func TestSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/search" {
			t.Errorf("got %s %s, want POST /search", r.Method, r.URL.Path)
		}
		var req SearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Query != "needle" || req.TopK != 3 {
			t.Errorf("req = %+v", req)
		}
		if !reflect.DeepEqual(req.Vector, []float64{1, 2}) {
			t.Errorf("vector = %v", req.Vector)
		}
		if !reflect.DeepEqual(req.ACLPolicyIDs, []string{"acl-a"}) {
			t.Errorf("acl = %v", req.ACLPolicyIDs)
		}
		_ = json.NewEncoder(w).Encode(SearchResponse{Results: []SearchHit{{
			ID:          "c1",
			KnowledgeID: "k1",
			Score:       0.9,
			VectorScore: 0.8,
			BM25Score:   0.6,
		}}})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	got, err := c.Search(context.Background(), SearchRequest{Query: "needle", TopK: 3, Vector: []float64{1, 2}, ACLPolicyIDs: []string{"acl-a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 1 || got.Results[0].ID != "c1" || got.Results[0].KnowledgeID != "k1" ||
		got.Results[0].Score != 0.9 || got.Results[0].VectorScore != 0.8 || got.Results[0].BM25Score != 0.6 {
		t.Fatalf("got %+v", got)
	}
}

func TestDeleteKnowledge(t *testing.T) {
	var ids []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/delete" {
			t.Errorf("got %s %s, want POST /delete", r.Method, r.URL.Path)
		}
		var req struct {
			IDs []string `json:"knowledge_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		ids = req.IDs
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if err := c.DeleteKnowledge(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []string{"a", "b"}) {
		t.Fatalf("got %v", ids)
	}
}

func TestHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/health" {
			t.Errorf("got %s %s, want GET /health", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := NewClient(srv.URL).Health(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestNon2xxStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if _, err := c.Parse(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected 500 error, got %v", err)
	}
	if err := c.Health(context.Background()); err == nil {
		t.Fatal("expected health error")
	}
}

func TestDefaultURL(t *testing.T) {
	c := NewClient("")
	if c.BaseURL != DefaultURL {
		t.Fatalf("BaseURL = %q, want %q", c.BaseURL, DefaultURL)
	}
}

func TestReplaceIndex(t *testing.T) {
	var gotChunks []IndexChunk
	var gotReplace []string
	var sawReplaceField bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/index" {
			t.Errorf("got %s %s, want POST /index", r.Method, r.URL.Path)
		}
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw["chunks"], &gotChunks); err != nil {
			t.Fatal(err)
		}
		if value, ok := raw["replace_knowledge_ids"]; ok {
			sawReplaceField = true
			if err := json.Unmarshal(value, &gotReplace); err != nil {
				t.Fatal(err)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"indexed":                2,
			"version":                7,
			"replaced_knowledge_ids": []string{"k1"},
			"removed_chunks":         1,
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	chunks := []IndexChunk{
		{ID: "c1", KnowledgeID: "k1", Text: "alpha", Embedding: []float64{0.1, 0.2}},
		{ID: "c2", KnowledgeID: "k1", Text: "beta", Embedding: []float64{0.3, 0.4}},
	}
	got, err := c.ReplaceIndex(context.Background(), chunks, []string{"k1"})
	if err != nil {
		t.Fatal(err)
	}
	if !sawReplaceField || !reflect.DeepEqual(gotReplace, []string{"k1"}) {
		t.Fatalf("replace_knowledge_ids = %v (present=%t), want [k1]", gotReplace, sawReplaceField)
	}
	if !reflect.DeepEqual(gotChunks, chunks) {
		t.Fatalf("chunks = %+v, want %+v", gotChunks, chunks)
	}
	want := IndexResult{Indexed: 2, Version: 7, ReplacedKnowledgeIDs: []string{"k1"}, RemovedChunks: 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
}

func TestReplaceIndexWithoutReplaceIDsAndLegacyResponse(t *testing.T) {
	var raw map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		// An older worker responds with only the legacy "indexed" field.
		_ = json.NewEncoder(w).Encode(map[string]any{"indexed": 1})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	got, err := c.ReplaceIndex(context.Background(), []IndexChunk{{ID: "c1", KnowledgeID: "k1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["replace_knowledge_ids"]; ok {
		t.Fatal("replace_knowledge_ids must be omitted when empty")
	}
	if got.Indexed != 1 || got.Version != 0 || len(got.ReplacedKnowledgeIDs) != 0 || got.RemovedChunks != 0 {
		t.Fatalf("legacy result = %+v", got)
	}
}

func TestMaintain(t *testing.T) {
	var got MaintainRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/maintain" {
			t.Errorf("got %s %s, want POST /maintain", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(MaintainResponse{JobID: "mnt-1", Status: "running"})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	cleanup := 3600
	resp, err := c.Maintain(context.Background(), MaintainRequest{
		CleanupOlderThanSeconds: &cleanup,
		DeleteUnverified:        true,
		Compact:                 true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.JobID != "mnt-1" || resp.Status != "running" {
		t.Fatalf("response = %+v", resp)
	}
	if got.CleanupOlderThanSeconds == nil || *got.CleanupOlderThanSeconds != 3600 || !got.DeleteUnverified || !got.Compact {
		t.Fatalf("request = %+v", got)
	}
}

func TestMaintainOmitsNilCleanupWindow(t *testing.T) {
	var raw map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"job_id": "mnt-2"})
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	resp, err := c.Maintain(context.Background(), MaintainRequest{Compact: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.JobID != "mnt-2" {
		t.Fatalf("job id = %q", resp.JobID)
	}
	if _, ok := raw["cleanup_older_than_seconds"]; ok {
		t.Fatal("cleanup_older_than_seconds must be omitted when nil")
	}
}

func TestStats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/stats" {
			t.Errorf("got %s %s, want GET /stats", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":          12,
			"rows":             59,
			"deleted_rows":     3,
			"fragments":        4,
			"small_fragments":  2,
			"total_bytes":      123456,
			"indices":          []string{"acl_policy_id_idx", "id_idx", "knowledge_id_idx", "text_idx"},
			"fts_ready":        true,
			"embedding_dim":    4096,
			"last_maintenance": map[string]any{"at": "2026-12-31T00:00:00Z", "ok": true, "error": ""},
			"error":            "",
		})
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL).Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 12 || got.Rows != 59 || got.DeletedRows != 3 || got.Fragments != 4 || got.SmallFragments != 2 || got.TotalBytes != 123456 {
		t.Fatalf("stats = %+v", got)
	}
	if !got.FTSReady || got.EmbeddingDim != 4096 {
		t.Fatalf("stats flags = %+v", got)
	}
	if !reflect.DeepEqual(got.Indices, []string{"acl_policy_id_idx", "id_idx", "knowledge_id_idx", "text_idx"}) {
		t.Fatalf("indices = %v", got.Indices)
	}
	wantLast := MaintenanceStatus{At: "2026-12-31T00:00:00Z", OK: true}
	if got.LastMaintenance != wantLast {
		t.Fatalf("last_maintenance = %+v, want %+v", got.LastMaintenance, wantLast)
	}
}
