package snneval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// EndpointPath is the real HTTP agent search entrypoint (AUC-3) used for every
// eval call. The evaluation CLI never calls MCP or any mutating admin route.
const EndpointPath = "/api/agent/search"

// SearchRequest is the POST /api/agent/search body (mirrors the MCP
// search_knowledge arguments).
type SearchRequest struct {
	Query             string `json:"query"`
	ProjectID         string `json:"project_id,omitempty"`
	KnowledgeDomain   string `json:"knowledge_domain,omitempty"`
	PostID            string `json:"post_id,omitempty"`
	SessionID         string `json:"session_id,omitempty"`
	TopK              int    `json:"top_k,omitempty"`
	ActivationEnabled bool   `json:"activation_enabled"`
}

// SearchResult is the subset of a returned search item recorded in calls.jsonl.
type SearchResult struct {
	KnowledgeID     string  `json:"knowledge_id"`
	ActivationOnly  bool    `json:"activation_only"`
	Score           float64 `json:"score,omitempty"`
	ActivationScore float64 `json:"activation_score,omitempty"`
}

// SearchResponse is the subset of the search response the harness consumes.
type SearchResponse struct {
	SearchID        string         `json:"search_id"`
	Results         []SearchResult `json:"results"`
	ServerElapsedMS float64        `json:"server_elapsed_ms,omitempty"`
}

// Client calls POST /api/agent/search over real HTTP.
type Client struct {
	BaseURL    string
	APIKey     string
	TopK       int
	HTTPClient *http.Client
}

// NewClient validates the base URL and builds an HTTP client. The API key is
// kept only in memory and never written to artifacts.
func NewClient(baseURL, apiKey string, topK int, timeout time.Duration) (*Client, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return nil, errors.New("base URL is required")
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("base URL must use http or https, got scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("base URL must include a host")
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("API key is required (pass -api-key or set SEAN_API_KEY)")
	}
	if topK < 1 || topK > 50 {
		return nil, fmt.Errorf("top-k must be between 1 and 50, got %d", topK)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		APIKey:     apiKey,
		TopK:       topK,
		HTTPClient: &http.Client{Timeout: timeout},
	}, nil
}

// endpoint joins the configured base URL path with EndpointPath so reverse
// proxy prefixes are preserved.
func (c *Client) endpoint() (string, error) {
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return "", err
	}
	u.Path = strings.TrimRight(u.Path, "/") + EndpointPath
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// Search performs one HTTP POST /api/agent/search call and returns the parsed
// response plus the client-observed latency in milliseconds. Latency covers the
// complete request/response round trip including body read.
func (c *Client) Search(ctx context.Context, req SearchRequest) (SearchResponse, float64, error) {
	var resp SearchResponse
	endpoint, err := c.endpoint()
	if err != nil {
		return resp, 0, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return resp, 0, fmt.Errorf("marshal search request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return resp, 0, fmt.Errorf("build search request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	if req.SessionID != "" {
		httpReq.Header.Set("X-SEAN-Session-Id", req.SessionID)
	}
	start := time.Now()
	httpResp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return resp, 0, fmt.Errorf("POST %s: %w", EndpointPath, err)
	}
	defer httpResp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(httpResp.Body, 16<<20))
	latencyMS := float64(time.Since(start)) / float64(time.Millisecond)
	if readErr != nil {
		return resp, latencyMS, fmt.Errorf("read search response: %w", readErr)
	}
	if httpResp.StatusCode != http.StatusOK {
		return resp, latencyMS, fmt.Errorf("POST %s returned HTTP %d: %s", EndpointPath, httpResp.StatusCode, truncateForError(string(raw), 400))
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return resp, latencyMS, fmt.Errorf("decode search response: %w", err)
	}
	if strings.TrimSpace(resp.SearchID) == "" {
		return resp, latencyMS, errors.New("search response did not include search_id")
	}
	if resp.Results == nil {
		resp.Results = []SearchResult{}
	}
	return resp, latencyMS, nil
}

func truncateForError(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// CallResultItem is one returned knowledge item persisted to calls.jsonl.
type CallResultItem struct {
	KnowledgeID     string  `json:"knowledge_id"`
	ActivationOnly  bool    `json:"activation_only"`
	Score           float64 `json:"score,omitempty"`
	ActivationScore float64 `json:"activation_score,omitempty"`
}

// CallRecord is one line of calls.jsonl: one query/arm call with its search_id,
// returned results, activation-only ids and client-observed latency.
type CallRecord struct {
	CaseID            string  `json:"case_id"`
	Stratum           string  `json:"stratum"`
	Query             string  `json:"query"`
	ProjectID         string  `json:"project_id,omitempty"`
	KnowledgeDomain   string  `json:"knowledge_domain,omitempty"`
	SessionID         string  `json:"session_id,omitempty"`
	PostID            string  `json:"post_id,omitempty"`
	Arm               string  `json:"arm"`
	ActivationEnabled bool    `json:"activation_enabled"`
	CallOrder         int     `json:"call_order"`
	SearchID          string  `json:"search_id"`
	LatencyMS         float64 `json:"latency_ms"`
	// ServerElapsedMS is the server-internal retrieval + activation duration
	// returned by the API. When present it is the design's latency metric; the
	// client round-trip LatencyMS remains recorded for context.
	ServerElapsedMS   float64          `json:"server_elapsed_ms,omitempty"`
	Results           []CallResultItem `json:"results"`
	ActivationOnlyIDs []string         `json:"activation_only_ids"`
}

// NewCallRecord converts a search response into a calls.jsonl record for one
// eval case and arm. Latency is rounded to microseconds of millisecond
// precision for stable, readable artifacts.
func NewCallRecord(c EvalCase, arm string, activationEnabled bool, callOrder int, resp SearchResponse, latencyMS float64) CallRecord {
	items := make([]CallResultItem, 0, len(resp.Results))
	aoIDs := make([]string, 0)
	for _, r := range resp.Results {
		items = append(items, CallResultItem{
			KnowledgeID:     r.KnowledgeID,
			ActivationOnly:  r.ActivationOnly,
			Score:           r.Score,
			ActivationScore: r.ActivationScore,
		})
		if r.ActivationOnly {
			aoIDs = append(aoIDs, r.KnowledgeID)
		}
	}
	return CallRecord{
		CaseID:            c.CaseID,
		Stratum:           c.Stratum,
		Query:             c.Query,
		ProjectID:         c.ProjectID,
		KnowledgeDomain:   c.KnowledgeDomain,
		SessionID:         c.Context.SessionID,
		PostID:            c.Context.PostID,
		Arm:               arm,
		ActivationEnabled: activationEnabled,
		CallOrder:         callOrder,
		SearchID:          resp.SearchID,
		LatencyMS:         math.Round(latencyMS*1000) / 1000,
		ServerElapsedMS:   math.Round(resp.ServerElapsedMS*1000) / 1000,
		Results:           items,
		ActivationOnlyIDs: aoIDs,
	}
}
