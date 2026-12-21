package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestComplete(t *testing.T) {
	var gotAuth, gotModel string
	var msgs []chatMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		gotModel = req.Model
		msgs = req.Messages
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "the answer"}}},
		})
	}))
	defer srv.Close()

	c := NewClient(Config{APIBase: srv.URL, APIKey: "sk", Model: "m"})
	got, err := c.Complete(context.Background(), "sys prompt", "user prompt")
	if err != nil {
		t.Fatal(err)
	}
	if got != "the answer" {
		t.Fatalf("got %q", got)
	}
	if gotAuth != "Bearer sk" || gotModel != "m" {
		t.Fatalf("auth/model = %q/%q", gotAuth, gotModel)
	}
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[0].Content != "sys prompt" ||
		msgs[1].Role != "user" || msgs[1].Content != "user prompt" {
		t.Fatalf("messages = %+v", msgs)
	}
}

func TestCompleteNotConfigured(t *testing.T) {
	c := NewClient(Config{})
	if _, err := c.Complete(context.Background(), "s", "u"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v, want ErrNotConfigured", err)
	}
}

func TestCompleteHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream down"))
	}))
	defer srv.Close()
	c := NewClient(Config{APIBase: srv.URL})
	_, err := c.Complete(context.Background(), "s", "u")
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("got %v", err)
	}
}

func TestCompleteEmptyContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "  "}}},
		})
	}))
	defer srv.Close()
	c := NewClient(Config{APIBase: srv.URL})
	if _, err := c.Complete(context.Background(), "s", "u"); err == nil {
		t.Fatal("expected empty-content error")
	}
}

func TestCompleteContextTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()
	c := NewClient(Config{APIBase: srv.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Complete(ctx, "s", "u"); err == nil {
		t.Fatal("expected timeout error")
	}
}
