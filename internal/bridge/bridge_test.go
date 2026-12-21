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
