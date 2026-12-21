package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

type fakeWorker struct {
	mu     sync.Mutex
	chunks map[string]fakeChunk
}

type fakeChunk struct {
	knowledgeID string
	text        string
	acl         string
}

func newFakeWorker() *fakeWorker { return &fakeWorker{chunks: map[string]fakeChunk{}} }

func (f *fakeWorker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/health":
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	case "/parse":
		_ = json.NewEncoder(w).Encode(map[string]any{"mime": "text/plain", "text": "Cross-agent shared memory improves delivery consistency.", "items": []map[string]any{{"page": 1, "text": "Cross-agent shared memory improves delivery consistency.", "locator": map[string]any{"page": 1}}}})
	case "/index":
		var req struct{ Chunks []map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		for _, c := range req.Chunks {
			id, _ := c["id"].(string)
			kid, _ := c["knowledge_id"].(string)
			text, _ := c["text"].(string)
			acl, _ := c["acl_policy_id"].(string)
			f.chunks[id] = fakeChunk{kid, text, acl}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"indexed": len(req.Chunks)})
	case "/search":
		f.mu.Lock()
		results := []map[string]any{}
		for _, c := range f.chunks {
			results = append(results, map[string]any{"id": c.knowledgeID, "knowledge_id": c.knowledgeID, "text": c.text, "score": 0.85, "vector_score": 0.9, "bm25_score": 0.8, "metadata": map[string]any{}})
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results, "total": len(results)})
	case "/delete":
		_ = json.NewEncoder(w).Encode(map[string]any{"deleted": 1})
	default:
		http.NotFound(w, r)
	}
}

func TestLanceDBBackendImportAndSearch(t *testing.T) {
	dir := t.TempDir()
	fsrv := httptest.NewServer(newFakeWorker())
	defer fsrv.Close()
	cfg := config.Config{DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"), ConfigSeed: 424242, EmbeddingDim: 8, SearchBackend: "lancedb", WorkerAddr: fsrv.URL, WorkerMode: "external"}
	st, err := store.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s, err := New(context.Background(), st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	acl, err := st.EnsureDefaultACL(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	doc, job, err := s.StartSourceImport(context.Background(), SourceImportInput{Filename: "note.txt", Data: []byte("x"), ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl.ID, Actor: "key:test"})
	if err != nil {
		t.Fatal(err)
	}
	_ = doc
	waitFor(t, "lancedb import", func() bool {
		j, e := st.GetImportJob(context.Background(), job.ID)
		return e == nil && (j.Status == "ready" || j.Status == "failed")
	})
	resp, err := s.SearchKnowledge(context.Background(), "cross-agent memory", SearchOptions{TopK: 5}, []string{acl.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 1 || !strings.Contains(strings.ToLower(resp.Results[0].Title), "note") {
		t.Fatalf("unexpected lancedb search result: %+v", resp.Results)
	}
}
