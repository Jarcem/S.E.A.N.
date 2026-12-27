package snneval

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientSearchSendsExpectedRequest(t *testing.T) {
	var gotPath string
	var gotAuth string
	var gotSessionHeader string
	var gotReq SearchRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotSessionHeader = r.Header.Get("X-SEAN-Session-Id")
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content-type = %q", r.Header.Get("Content-Type"))
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotReq); err != nil {
			t.Errorf("request body invalid: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"search_id": "srch_123",
			"results": []map[string]any{
				{"knowledge_id": "k1", "activation_only": false, "score": 0.9},
				{"knowledge_id": "k2", "activation_only": true, "score": 0.4, "activation_score": 0.8},
			},
		})
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL+"/prefix/", "secret-key", 7, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req := SearchRequest{Query: "how to recover", ProjectID: "p1", KnowledgeDomain: "d1", PostID: "post1", SessionID: "sess-1", TopK: 7, ActivationEnabled: true}
	resp, latency, err := c.Search(context.Background(), req)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotPath != "/prefix/api/agent/search" {
		t.Fatalf("path = %q, want /prefix/api/agent/search", gotPath)
	}
	if gotAuth != "Bearer secret-key" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotSessionHeader != "sess-1" {
		t.Fatalf("X-SEAN-Session-Id = %q", gotSessionHeader)
	}
	if gotReq.SessionID != "sess-1" || gotReq.Query != "how to recover" || gotReq.ProjectID != "p1" || gotReq.KnowledgeDomain != "d1" || gotReq.PostID != "post1" || gotReq.TopK != 7 || !gotReq.ActivationEnabled {
		t.Fatalf("request = %+v", gotReq)
	}
	if resp.SearchID != "srch_123" || len(resp.Results) != 2 || !resp.Results[1].ActivationOnly || resp.Results[1].KnowledgeID != "k2" {
		t.Fatalf("response = %+v", resp)
	}
	if latency < 0 {
		t.Fatalf("latency = %v", latency)
	}
}

func TestClientSearchOffAndOmittedSession(t *testing.T) {
	var gotReq SearchRequest
	var gotSessionHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSessionHeader = r.Header.Get("X-SEAN-Session-Id")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotReq)
		// Ensure activation_enabled is serialized even when false.
		if !strings.Contains(string(body), `"activation_enabled":false`) {
			t.Errorf("activation_enabled=false missing from body: %s", body)
		}
		_, _ = w.Write([]byte(`{"search_id":"srch_off","results":[]}`))
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, "k", 10, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, _, err := c.Search(context.Background(), SearchRequest{Query: "q", ActivationEnabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if gotSessionHeader != "" {
		t.Fatalf("unexpected session header %q", gotSessionHeader)
	}
	if gotReq.ActivationEnabled {
		t.Fatal("expected activation_enabled=false")
	}
	if resp.Results == nil || len(resp.Results) != 0 {
		t.Fatalf("results = %#v, want empty non-nil", resp.Results)
	}
}

func TestClientSearchErrors(t *testing.T) {
	if _, err := NewClient("", "k", 10, time.Second); err == nil {
		t.Fatal("empty base URL should fail")
	}
	if _, err := NewClient("ftp://example.com", "k", 10, time.Second); err == nil {
		t.Fatal("non-http scheme should fail")
	}
	if _, err := NewClient("http://example.com", "", 10, time.Second); err == nil {
		t.Fatal("empty API key should fail")
	}
	if _, err := NewClient("http://example.com", "k", 0, time.Second); err == nil {
		t.Fatal("top-k 0 should fail")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("mode") {
		case "badstatus":
			http.Error(w, "boom", http.StatusInternalServerError)
		case "nosearchid":
			_, _ = w.Write([]byte(`{"results":[]}`))
		default:
			_, _ = w.Write([]byte(`{"search_id":"ok","results":[]}`))
		}
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, "secret-key", 10, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Search(context.Background(), SearchRequest{Query: "q"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Bad status: use a dedicated server so the mode query is not needed.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()
	bc, _ := NewClient(bad.URL, "secret-key", 10, time.Second)
	_, _, err = bc.Search(context.Background(), SearchRequest{Query: "q"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("bad status err = %v", err)
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("error leaked API key: %v", err)
	}
	noID := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer noID.Close()
	nc, _ := NewClient(noID.URL, "k", 10, time.Second)
	if _, _, err := nc.Search(context.Background(), SearchRequest{Query: "q"}); err == nil || !strings.Contains(err.Error(), "search_id") {
		t.Fatalf("missing search_id err = %v", err)
	}
}

func TestNewCallRecordSeparatesActivationOnlyIDs(t *testing.T) {
	c := EvalCase{CaseID: "c1", Stratum: StratumSNNWin, Query: "q", ProjectID: "p", KnowledgeDomain: "d", Context: EvalContext{SessionID: "s", PostID: "post"}}
	resp := SearchResponse{SearchID: "srch", Results: []SearchResult{
		{KnowledgeID: "k1", ActivationOnly: false, Score: 1.2},
		{KnowledgeID: "k2", ActivationOnly: true, ActivationScore: 0.8},
	}, ServerElapsedMS: 5.4321}
	rec := NewCallRecord(c, "on", true, 1, resp, 12.34567)
	if rec.CaseID != "c1" || rec.Arm != "on" || !rec.ActivationEnabled || rec.SearchID != "srch" || rec.CallOrder != 1 {
		t.Fatalf("record = %+v", rec)
	}
	if len(rec.Results) != 2 || rec.Results[1].KnowledgeID != "k2" || !rec.Results[1].ActivationOnly {
		t.Fatalf("results = %+v", rec.Results)
	}
	if len(rec.ActivationOnlyIDs) != 1 || rec.ActivationOnlyIDs[0] != "k2" {
		t.Fatalf("activation_only_ids = %+v", rec.ActivationOnlyIDs)
	}
	if rec.LatencyMS != 12.346 {
		t.Fatalf("latency = %v, want 12.346", rec.LatencyMS)
	}
	if rec.ServerElapsedMS != 5.432 {
		t.Fatalf("server latency = %v, want 5.432", rec.ServerElapsedMS)
	}
	if rec.SessionID != "s" || rec.PostID != "post" {
		t.Fatalf("context not copied: %+v", rec)
	}
}
