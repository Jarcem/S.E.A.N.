// Package bridge is an HTTP/JSON client for the local knowledge worker. The
// wire types mirror the internal/backend boundaries so the service layer can
// adapt to them directly. The worker is expected to expose the following
// routes relative to BaseURL:
//
//	POST /parse  {"path": "..."}          -> ParseResult
//	POST /index  {"chunks": [IndexChunk...]} -> (no body)
//	POST /search SearchRequest               -> SearchResponse
//	POST /delete {"knowledge_ids": ["..."]}  -> (no body)
//	GET  /health                             -> (200 OK)
//
// When no base URL is supplied the client defaults to http://127.0.0.1:8765.
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultURL is the worker base URL used when none is supplied.
const DefaultURL = "http://127.0.0.1:8765"

// ParseResult is the normalized output of the parse worker.
type ParseResult struct {
	Text     string         `json:"text"`
	MIME     string         `json:"mime,omitempty"`
	Items    []ParseItem    `json:"items,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// ParseItem is one page/table/audio segment extracted by the worker. Locator
// keeps page, cell range or time-range evidence coordinates as string values.
type ParseItem struct {
	Page    int            `json:"page"`
	Text    string         `json:"text"`
	Locator map[string]any `json:"locator,omitempty"`
}

// IndexChunk is a chunk that must be indexed and persisted.
type IndexChunk struct {
	ID          string         `json:"id"`
	KnowledgeID string         `json:"knowledge_id"`
	Text        string         `json:"text"`
	Embedding   []float64      `json:"embedding,omitempty"`
	ACLPolicyID string         `json:"acl_policy_id,omitempty"`
	Page        int            `json:"page,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// SearchRequest describes a hybrid retrieval request.
type SearchRequest struct {
	Query        string    `json:"query"`
	TopK         int       `json:"top_k,omitempty"`
	Vector       []float64 `json:"vector,omitempty"`
	ACLPolicyIDs []string  `json:"acl_policy_ids,omitempty"`
}

// SearchHit is one ranked result of a search.
type SearchHit struct {
	ID          string         `json:"id"`
	KnowledgeID string         `json:"knowledge_id"`
	Text        string         `json:"text,omitempty"`
	Score       float64        `json:"score"`
	VectorScore float64        `json:"vector_score"`
	BM25Score   float64        `json:"bm25_score"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// SearchResponse collects the ranked hits for one query.
type SearchResponse struct {
	Results []SearchHit `json:"results"`
}

// Client talks to the local knowledge worker over HTTP/JSON.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// NewClient returns a Client for baseURL. An empty baseURL selects DefaultURL.
// A trailing slash on baseURL is trimmed so route paths join cleanly.
func NewClient(baseURL string) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultURL
	}
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

// doJSON issues method to path with a JSON-encoded body, then decodes a 2xx
// JSON response into out (when out is non-nil). A non-2xx status or a decode
// failure is reported as an error.
func (c *Client) doJSON(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("bridge: marshal request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rd)
	if err != nil {
		return fmt.Errorf("bridge: build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("bridge: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("bridge: %s %s: unexpected status %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("bridge: decode response: %w", err)
	}
	return nil
}

// Parse asks the worker to parse the file at path into text.
func (c *Client) Parse(ctx context.Context, path string) (ParseResult, error) {
	var out ParseResult
	err := c.doJSON(ctx, http.MethodPost, "/parse", map[string]string{"path": path}, &out)
	return out, err
}

// Index adds chunks to the knowledge index.
func (c *Client) Index(ctx context.Context, chunks []IndexChunk) error {
	return c.doJSON(ctx, http.MethodPost, "/index", map[string]any{"chunks": chunks}, nil)
}

// Search runs a hybrid search and returns the ranked hits.
func (c *Client) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	var out SearchResponse
	err := c.doJSON(ctx, http.MethodPost, "/search", req, &out)
	return out, err
}

// DeleteKnowledge removes the knowledge items with the given ids.
func (c *Client) DeleteKnowledge(ctx context.Context, ids []string) error {
	return c.doJSON(ctx, http.MethodPost, "/delete", map[string]any{"knowledge_ids": ids}, nil)
}

// Health reports whether the worker is reachable and healthy.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("bridge: build request: %w", err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("bridge: health: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("bridge: health: unexpected status %s", resp.Status)
	}
	return nil
}
