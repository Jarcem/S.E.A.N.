package search

import "math"

// CosineSimilarity returns the cosine similarity of a and b in [-1, 1].
//
// Vectors of different lengths are compared over their common prefix. If
// either vector is zero (or empty) the similarity is 0. The result is
// clamped to [-1, 1] to absorb floating-point rounding. NaN inputs yield NaN.
func CosineSimilarity(a, b []float64) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := 0; i < n; i++ {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	sim := dot / math.Sqrt(normA*normB)
	if math.IsNaN(sim) {
		return sim
	}
	if sim > 1 {
		sim = 1
	}
	if sim < -1 {
		sim = -1
	}
	return sim
}
