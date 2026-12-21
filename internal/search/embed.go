package search

import "math"

// DefaultEmbeddingDim is the default dimension of HashEmbedder vectors.
const DefaultEmbeddingDim = 64

// Embedder maps text to a dense vector. Implementations must be safe for
// concurrent use if shared between goroutines; HashEmbedder is stateless.
type Embedder interface {
	Embed(text string) []float64
}

// HashEmbedder is a deterministic, dependency-free feature-hashing embedder.
//
// Text is tokenized with Tokenize and each token increments the hash bucket
// it maps to (FNV-1a 64-bit). The resulting count vector is L2-normalized, so
// every non-empty text yields a unit vector and cosine similarity is in
// [0, 1]. Identical text always yields identical vectors; empty or
// punctuation-only text yields a zero vector (which has cosine 0 with
// everything).
//
// Dim configures the vector dimension; values <= 0 select
// DefaultEmbeddingDim (64). The zero value is ready to use.
type HashEmbedder struct {
	Dim int
}

// NewHashEmbedder returns a HashEmbedder with the given dimension.
// A non-positive dim selects DefaultEmbeddingDim (64).
func NewHashEmbedder(dim int) *HashEmbedder {
	if dim <= 0 {
		dim = DefaultEmbeddingDim
	}
	return &HashEmbedder{Dim: dim}
}

// Dimensions returns the effective output dimension.
func (h HashEmbedder) Dimensions() int {
	if h.Dim <= 0 {
		return DefaultEmbeddingDim
	}
	return h.Dim
}

// Embed returns the normalized hashing vector for text. Each call returns a
// fresh slice that the caller may modify.
func (h HashEmbedder) Embed(text string) []float64 {
	dim := h.Dimensions()
	vec := make([]float64, dim)
	for _, token := range Tokenize(text) {
		idx := int(hashToken(token) % uint64(dim))
		vec[idx]++
	}
	var sumSquares float64
	for _, v := range vec {
		sumSquares += v * v
	}
	if sumSquares == 0 {
		return vec
	}
	norm := math.Sqrt(sumSquares)
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}

// hashToken computes FNV-1a (64-bit) over the UTF-8 bytes of token.
func hashToken(token string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := 0; i < len(token); i++ {
		h ^= uint64(token[i])
		h *= prime64
	}
	return h
}
