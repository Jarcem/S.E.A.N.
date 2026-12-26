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
	got, usage, err := c.Complete(context.Background(), "sys prompt", "user prompt")
	if err != nil {
		t.Fatal(err)
	}
	if got != "the answer" {
		t.Fatalf("got %q", got)
	}
	if gotAuth != "Bearer sk" || gotModel != "m" {
		t.Fatalf("auth/model = %q/%q", gotAuth, gotModel)
	}
	if usage.TotalTokens <= 0 {
		t.Fatalf("estimated usage should be positive: %+v", usage)
	}
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[0].Content != "sys prompt" ||
		msgs[1].Role != "user" || msgs[1].Content != "user prompt" {
		t.Fatalf("messages = %+v", msgs)
	}
}

func TestCompleteNotConfigured(t *testing.T) {
	c := NewClient(Config{})
	if _, _, err := c.Complete(context.Background(), "s", "u"); !errors.Is(err, ErrNotConfigured) {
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
	_, _, err := c.Complete(context.Background(), "s", "u")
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
	if _, _, err := c.Complete(context.Background(), "s", "u"); err == nil {
		t.Fatal("expected empty-content error")
	}
}

func TestCompleteParsesUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "ok"}}},
			"usage":   map[string]int{"prompt_tokens": 11, "completion_tokens": 22, "total_tokens": 33},
		})
	}))
	defer srv.Close()
	c := NewClient(Config{APIBase: srv.URL})
	_, usage, err := c.Complete(context.Background(), "s", "u")
	if err != nil {
		t.Fatal(err)
	}
	if usage.TotalTokens != 33 || usage.PromptTokens != 11 || usage.CompletionTokens != 22 {
		t.Fatalf("usage = %+v", usage)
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
	if _, _, err := c.Complete(ctx, "s", "u"); err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestCompleteSendsSessionAndUserAgent(t *testing.T) {
	t.Setenv("LLM_SESSION_ID", "ses_env")
	var gotUA, gotSession string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotSession = r.Header.Get("x-opencode-session")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "ok"}}},
		})
	}))
	defer srv.Close()
	c := NewClient(Config{APIBase: srv.URL})
	if _, _, err := c.Complete(context.Background(), "s", "u"); err != nil {
		t.Fatal(err)
	}
	if gotUA == "" {
		t.Fatal("missing User-Agent header")
	}
	if gotSession != "ses_env" {
		t.Fatalf("x-opencode-session = %q, want ses_env", gotSession)
	}
}

func TestCompleteSessionFromContext(t *testing.T) {
	t.Setenv("LLM_SESSION_ID", "")
	var gotSession string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSession = r.Header.Get("x-opencode-session")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "ok"}}},
		})
	}))
	defer srv.Close()
	c := NewClient(Config{APIBase: srv.URL})
	if _, _, err := c.Complete(WithSession(context.Background(), "ses_conv"), "s", "u"); err != nil {
		t.Fatal(err)
	}
	if gotSession != "ses_conv" {
		t.Fatalf("x-opencode-session = %q, want ses_conv", gotSession)
	}
}

func TestCompleteDefaultSessionIsStable(t *testing.T) {
	t.Setenv("LLM_SESSION_ID", "")
	var sessions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sessions = append(sessions, r.Header.Get("x-opencode-session"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "ok"}}},
		})
	}))
	defer srv.Close()
	c := NewClient(Config{APIBase: srv.URL})
	for i := 0; i < 2; i++ {
		if _, _, err := c.Complete(context.Background(), "s", "u"); err != nil {
			t.Fatal(err)
		}
	}
	if len(sessions) != 2 || sessions[0] == "" || sessions[0] != sessions[1] {
		t.Fatalf("default session not stable/non-empty: %q", sessions)
	}
}
