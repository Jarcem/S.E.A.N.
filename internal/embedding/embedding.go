// Package embedding produces dense text vectors. It offers two Embedder
// implementations: an OpenAI-compatible HTTP embedder driven by
// EMBEDDING_API_BASE / EMBEDDING_API_KEY / EMBEDDING_MODEL, and a
// dependency-free HashEmbedder used as a development fallback when no API
// base is configured. NewFromConfig selects between them.
package embedding

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/search"
)

// Embedder maps text to a dense float vector and reports its dimension.
type Embedder interface {
	Embed(text string) []float64
	Dimensions() int
}

// HashEmbedder is the deterministic, dependency-free development fallback.
// It wraps search.HashEmbedder so its vectors match the rest of the system.
type HashEmbedder struct {
	search.HashEmbedder
}

// NewHashEmbedder returns a HashEmbedder with the given dimension. A
// non-positive dim selects the search package default (64).
func NewHashEmbedder(dim int) *HashEmbedder {
	return &HashEmbedder{HashEmbedder: *search.NewHashEmbedder(dim)}
}

// Config configures the OpenAI-compatible embedder.
type Config struct {
	APIBase string
	APIKey  string
	Model   string
	Dim     int
}

// NewFromConfig returns an OpenAI-compatible HTTP embedder when APIBase is
// set, and the development HashEmbedder otherwise.
func NewFromConfig(cfg Config) (Embedder, error) {
	if strings.TrimSpace(cfg.APIBase) == "" {
		return NewHashEmbedder(cfg.Dim), nil
	}
	return NewOpenAIEmbedder(cfg)
}

// NewFromEnv builds a Config from EMBEDDING_API_BASE, EMBEDDING_API_KEY and
// EMBEDDING_MODEL, then delegates to NewFromConfig.
func NewFromEnv() (Embedder, error) {
	return NewFromConfig(Config{
		APIBase: strings.TrimSpace(os.Getenv("EMBEDDING_API_BASE")),
		APIKey:  strings.TrimSpace(os.Getenv("EMBEDDING_API_KEY")),
		Model:   strings.TrimSpace(os.Getenv("EMBEDDING_MODEL")),
	})
}

// DefaultModel is the model used when none is configured.
const DefaultModel = "text-embedding-3-small"

// OpenAIEmbedder calls an OpenAI-compatible POST /embeddings endpoint.
type OpenAIEmbedder struct {
	apiBase string
	apiKey  string
	model   string
	dim     int
	client  *http.Client
}

// NewOpenAIEmbedder builds an embedder for base and model. base must be
// non-empty and may include a trailing path such as /v1; /embeddings is
// appended. An empty model selects DefaultModel.
func NewOpenAIEmbedder(cfg Config) (*OpenAIEmbedder, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/")
	if base == "" {
		return nil, errors.New("embedding: EMBEDDING_API_BASE is empty")
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = DefaultModel
	}
	return &OpenAIEmbedder{
		apiBase: base,
		apiKey:  strings.TrimSpace(cfg.APIKey),
		model:   model,
		dim:     cfg.Dim,
		client:  &http.Client{Timeout: 30 * time.Second},
	}, nil
}

// Dimensions returns the configured dimension, or 0 until the first
// successful Embed captures the real dimension from the response.
func (e *OpenAIEmbedder) Dimensions() int { return e.dim }

type embeddingsRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type embeddingsResponse struct {
	Data []struct {
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
}

// Embed returns the first embedding returned by the service, or nil on any
// error. A nil result lets callers treat an unavailable embedder as a
// no-embedding signal.
func (e *OpenAIEmbedder) Embed(text string) []float64 {
	body, err := json.Marshal(embeddingsRequest{Model: e.model, Input: text})
	if err != nil {
		return nil
	}
	req, err := http.NewRequest(http.MethodPost, e.apiBase+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	var parsed embeddingsResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil
	}
	if len(parsed.Data) == 0 {
		return nil
	}
	vec := parsed.Data[0].Embedding
	if e.dim == 0 && len(vec) > 0 {
		e.dim = len(vec)
	}
	return vec
}
