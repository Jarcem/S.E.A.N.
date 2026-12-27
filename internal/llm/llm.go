// Package llm is an OpenAI-compatible chat completions client. Complete
// posts a system/user message pair to POST {APIBase}/chat/completions and
// returns choices[0].message.content, with context-based cancellation, a
// client timeout and error/JSON handling.
package llm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrNotConfigured is returned by Complete when no API base is set.
var ErrNotConfigured = errors.New("llm: LLM_API_BASE is empty")

// DefaultModel is the chat model used when none is configured.
const DefaultModel = "gpt-4o-mini"

// Config configures the chat completions client.
type Config struct {
	APIBase string
	APIKey  string
	Model   string
	Timeout time.Duration
}

// Client calls an OpenAI-compatible /chat/completions endpoint.
type Client struct {
	apiBase string
	apiKey  string
	model   string
	client  *http.Client
	// sessionID is a stable identifier for providers that route chat traffic by
	// a per-conversation session header (OpenCode Go: x-opencode-session).
	sessionID string
}

// NewClient builds a Client. An empty APIBase yields a client whose Complete
// fails with ErrNotConfigured. A non-positive Timeout selects 30s.
func NewClient(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	sessionID := strings.TrimSpace(os.Getenv("LLM_SESSION_ID"))
	if sessionID == "" {
		sessionID = newSessionID()
	}
	return &Client{
		apiBase:   strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/"),
		apiKey:    strings.TrimSpace(cfg.APIKey),
		model:     strings.TrimSpace(cfg.Model),
		client:    &http.Client{Timeout: timeout},
		sessionID: sessionID,
	}
}

// newSessionID returns a process-scoped identifier used when a provider needs
// a stable chat session header and no conversation id is available.
func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("sean-%d", time.Now().UnixNano())
	}
	return "sean-" + hex.EncodeToString(b[:])
}

type sessionIDKey struct{}

// WithSession attaches a conversation identifier to ctx. Providers that route
// chat traffic by session (OpenCode Go: x-opencode-session) receive it on the
// next Complete call instead of the process-scoped default.
func WithSession(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, sessionIDKey{}, sessionID)
}

// NewFromEnv builds a Client from LLM_API_BASE, LLM_API_KEY and LLM_MODEL.
func NewFromEnv() *Client {
	return NewClient(Config{
		APIBase: strings.TrimSpace(os.Getenv("LLM_API_BASE")),
		APIKey:  strings.TrimSpace(os.Getenv("LLM_API_KEY")),
		Model:   strings.TrimSpace(os.Getenv("LLM_MODEL")),
	})
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *Usage `json:"usage,omitempty"`
}

// Usage carries token accounting for one completion. Providers that omit usage
// are estimated from rune counts so cost tracking still works. Estimated is set
// when PromptTokens/CompletionTokens/TotalTokens are derived from rune counts
// rather than reported by the provider, so callers can distinguish actual from
// estimated budget charges.
type Usage struct {
	PromptTokens     int  `json:"prompt_tokens"`
	CompletionTokens int  `json:"completion_tokens"`
	TotalTokens      int  `json:"total_tokens"`
	Estimated        bool `json:"estimated,omitempty"`
}

// Complete sends a system/user message pair and returns the assistant reply
// together with token usage (parsed from the provider, or estimated).
func (c *Client) Complete(ctx context.Context, system, user string) (string, Usage, error) {
	if c.apiBase == "" {
		return "", Usage{}, ErrNotConfigured
	}
	model := c.model
	if model == "" {
		model = DefaultModel
	}
	body, err := json.Marshal(chatRequest{
		Model: model,
		Messages: []chatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
	})
	if err != nil {
		return "", Usage{}, fmt.Errorf("llm: marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", Usage{}, fmt.Errorf("llm: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// Identify the client and provide the stable per-conversation session id
	// required by the OpenCode Go chat endpoint (x-opencode-session). Other
	// OpenAI-compatible providers ignore these headers.
	req.Header.Set("User-Agent", "sean-llm/1.0")
	sessionID := c.sessionID
	if v, ok := ctx.Value(sessionIDKey{}).(string); ok && strings.TrimSpace(v) != "" {
		sessionID = strings.TrimSpace(v)
	}
	if sessionID != "" {
		req.Header.Set("x-opencode-session", sessionID)
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", Usage{}, fmt.Errorf("llm: request: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", Usage{}, fmt.Errorf("llm: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", Usage{}, fmt.Errorf("llm: unexpected status %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	var parsed chatResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", Usage{}, fmt.Errorf("llm: decode response: %w", err)
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		return "", Usage{}, errors.New("llm: empty completion content")
	}
	content := parsed.Choices[0].Message.Content
	usage := Usage{}
	if parsed.Usage != nil {
		usage = *parsed.Usage
	}
	if usage.TotalTokens == 0 {
		usage = estimateUsage(system, user, content)
	}
	return content, usage, nil
}

// EstimateUsage approximates tokens as runes/4 when a provider omits usage.
// The returned Usage has Estimated set so budget accounting can report the
// estimated share of charged tokens.
func EstimateUsage(system, user, content string) Usage {
	in := utf8.RuneCountInString(system) + utf8.RuneCountInString(user)
	out := utf8.RuneCountInString(content)
	return Usage{PromptTokens: in/4 + 1, CompletionTokens: out/4 + 1, TotalTokens: (in+out)/4 + 1, Estimated: true}
}

// estimateUsage is retained as the internal alias used by Complete.
func estimateUsage(system, user, content string) Usage { return EstimateUsage(system, user, content) }
