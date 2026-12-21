package embedding

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestOpenAIEmbedder(t *testing.T) {
	var gotAuth, gotModel, gotInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/embeddings" {
			t.Errorf("got %s %s, want POST /embeddings", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		var req struct {
			Model string `json:"model"`
			Input string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		gotModel, gotInput = req.Model, req.Input
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"embedding": []float64{0.1, 0.2, 0.3}}},
		})
	}))
	defer srv.Close()

	e, err := NewOpenAIEmbedder(Config{APIBase: srv.URL, APIKey: "sk-test", Model: "custom-model"})
	if err != nil {
		t.Fatal(err)
	}
	got := e.Embed("hello")
	want := []float64{0.1, 0.2, 0.3}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if gotAuth != "Bearer sk-test" {
		t.Errorf("auth = %q", gotAuth)
	}
	if gotModel != "custom-model" || gotInput != "hello" {
		t.Errorf("model/input = %q/%q", gotModel, gotInput)
	}
	if e.Dimensions() != 3 {
		t.Errorf("dimensions = %d, want 3", e.Dimensions())
	}
}

func TestOpenAIEmbedderDefaultModel(t *testing.T) {
	var model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		model = req.Model
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"embedding": []float64{0, 0}}},
		})
	}))
	defer srv.Close()

	e, err := NewOpenAIEmbedder(Config{APIBase: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.Embed("x")
	if model != DefaultModel {
		t.Fatalf("model = %q, want %q", model, DefaultModel)
	}
}

func TestOpenAIEmbedderRequiresBase(t *testing.T) {
	if _, err := NewOpenAIEmbedder(Config{}); err == nil {
		t.Fatal("expected error for empty base")
	}
}

func TestOpenAIEmbedderHTTPErrorReturnsNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	e, err := NewOpenAIEmbedder(Config{APIBase: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Embed("x"); got != nil {
		t.Fatalf("got %v, want nil", got)
	}
}

func TestNewFromConfigFallsBackToHash(t *testing.T) {
	e, err := NewFromConfig(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.(*HashEmbedder); !ok {
		t.Fatalf("got %T, want *HashEmbedder", e)
	}
	if e.Dimensions() != 64 {
		t.Fatalf("dimensions = %d, want 64", e.Dimensions())
	}
	v := e.Embed("hello world")
	if len(v) != 64 {
		t.Fatalf("vector length = %d, want 64", len(v))
	}
}

func TestHashEmbedderDeterministic(t *testing.T) {
	h := NewHashEmbedder(32)
	a := h.Embed("same text")
	b := h.Embed("same text")
	if !reflect.DeepEqual(a, b) {
		t.Fatal("hash embedder is not deterministic")
	}
	if len(a) != 32 {
		t.Fatalf("length = %d, want 32", len(a))
	}
}
