package search

import "sort"

const (
	// DefaultVectorWeight is the default weight of cosine similarity when no
	// caller weights are supplied.
	DefaultVectorWeight = 0.6
	// DefaultBM25Weight is the default weight of the BM25 score when no
	// caller weights are supplied.
	DefaultBM25Weight = 0.4
)

// Weights are the caller-configurable fusion weights of design §5.5:
// final_score = w1 × vector_score + w2 × bm25_score + w3 × activation_score.
//
// The zero value selects DefaultWeights() (vector 0.6, BM25 0.4, activation 0).
// Any non-zero weight set is used verbatim, so callers can pass arbitrary
// non-negative (or even negative) weights.
type Weights struct {
	Vector     float64
	BM25       float64
	Activation float64
}

// DefaultWeights returns the default hybrid fusion weights: vector 0.6, BM25
// 0.4, activation 0. Callers that have activation scores should pass an
// explicit Weights value with a non-zero Activation weight.
func DefaultWeights() Weights {
	return Weights{Vector: DefaultVectorWeight, BM25: DefaultBM25Weight}
}

// effectiveWeights resolves the all-zero Weights value to DefaultWeights.
func effectiveWeights(w Weights) Weights {
	if w == (Weights{}) {
		return DefaultWeights()
	}
	return w
}

// FuseScores computes the weighted fusion score
// weights.Vector*vectorScore + weights.BM25*bm25Score +
// weights.Activation*activationScore.
func FuseScores(vectorScore, bm25Score, activationScore float64, weights Weights) float64 {
	return weights.Vector*vectorScore + weights.BM25*bm25Score + weights.Activation*activationScore
}

// Aggregation selects how chunk scores are collapsed to a knowledge_id.
type Aggregation string

const (
	// AggregateMax uses the highest-scoring chunk (the default): a knowledge
	// item is represented by its best-matching passage.
	AggregateMax Aggregation = "max"
	// AggregateSum sums the chunk scores of a knowledge item.
	AggregateSum Aggregation = "sum"
	// AggregateMean averages the chunk scores of a knowledge item.
	AggregateMean Aggregation = "mean"
)

// Chunk is one retrievable passage. ID and KnowledgeID identify the chunk
// and the knowledge item it belongs to. Activation is the optional activation
// value for the knowledge item (0–1); it is the activation_score input of
// the weighted fusion and is 0 when activation is disabled or unavailable.
type Chunk struct {
	ID          string
	KnowledgeID string
	Text        string
	Activation  float64
}

// HybridOptions configures hybrid chunk scoring and knowledge aggregation.
// The zero value is usable: it selects HashEmbedder (64 dimensions),
// DefaultWeights(), DefaultBM25Params(), AggregateMax and no result limit.
type HybridOptions struct {
	// Embedder produces vectors for the query and each chunk. nil selects
	// HashEmbedder{} (64 dimensions).
	Embedder Embedder
	// Weights are the vector/BM25/activation fusion weights. The all-zero
	// value selects DefaultWeights().
	Weights Weights
	// BM25 configures the BM25 scorer. The zero value selects
	// DefaultBM25Params().
	BM25 BM25Params
	// Aggregation collapses chunks sharing a knowledge_id. The empty string
	// (and any unrecognised value) selects AggregateMax.
	Aggregation Aggregation
	// Limit caps the number of aggregated knowledge results returned by
	// HybridScore; <= 0 returns all knowledge items.
	Limit int
}

// ChunkScore holds the per-chunk component scores and their weighted fusion.
type ChunkScore struct {
	ChunkID         string
	KnowledgeID     string
	Text            string
	Score           float64
	VectorScore     float64
	BM25Score       float64
	ActivationScore float64
}

// KnowledgeResult is one knowledge item aggregated from its chunks.
// Score and the component scores are computed with the effective weights and
// the selected aggregation; Chunks holds every contributing chunk sorted by
// Score descending (ties by ChunkID ascending, then input order).
type KnowledgeResult struct {
	KnowledgeID     string
	Score           float64
	VectorScore     float64
	BM25Score       float64
	ActivationScore float64
	Chunks          []ChunkScore
}

// ScoreChunks computes, for every chunk and in input order, the cosine
// similarity between query and chunk text, the BM25 score over the whole
// chunk corpus, and the weighted fusion score. Caller-supplied weights are
// used verbatim unless the Weights value is all zero.
func ScoreChunks(query string, chunks []Chunk, opts HybridOptions) []ChunkScore {
	out := make([]ChunkScore, len(chunks))
	if len(chunks) == 0 {
		return out
	}
	embedder := opts.Embedder
	if embedder == nil {
		embedder = HashEmbedder{}
	}
	weights := effectiveWeights(opts.Weights)

	docs := make([]string, len(chunks))
	for i, chunk := range chunks {
		docs[i] = chunk.Text
	}
	bm25Scores := NewBM25(docs, opts.BM25).Scores(query)
	queryVector := embedder.Embed(query)

	for i, chunk := range chunks {
		vectorScore := CosineSimilarity(queryVector, embedder.Embed(chunk.Text))
		bm25Score := bm25Scores[i]
		activationScore := chunk.Activation
		out[i] = ChunkScore{
			ChunkID:         chunk.ID,
			KnowledgeID:     chunk.KnowledgeID,
			Text:            chunk.Text,
			Score:           FuseScores(vectorScore, bm25Score, activationScore, weights),
			VectorScore:     vectorScore,
			BM25Score:       bm25Score,
			ActivationScore: activationScore,
		}
	}
	return out
}

// HybridScore scores all chunks and aggregates them by knowledge_id.
//
// Every knowledge item present in chunks is returned, including zero-score
// items; callers may filter on Score. Results are ordered by Score descending,
// then KnowledgeID ascending, and limited to opts.Limit items when Limit > 0.
// With the default AggregateMax aggregation, a knowledge item's component
// scores are those of its winning chunk; Sum and Mean aggregate each component
// across the item's chunks. Caller-supplied weights are used verbatim unless
// the Weights value is all zero.
func HybridScore(query string, chunks []Chunk, opts HybridOptions) []KnowledgeResult {
	scored := ScoreChunks(query, chunks, opts)
	if len(scored) == 0 {
		return []KnowledgeResult{}
	}
	weights := effectiveWeights(opts.Weights)
	aggregation := opts.Aggregation
	if aggregation != AggregateSum && aggregation != AggregateMean {
		aggregation = AggregateMax
	}

	groups := make(map[string][]ChunkScore)
	for _, chunkScore := range scored {
		groups[chunkScore.KnowledgeID] = append(groups[chunkScore.KnowledgeID], chunkScore)
	}

	results := make([]KnowledgeResult, 0, len(groups))
	for knowledgeID, group := range groups {
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].Score != group[j].Score {
				return group[i].Score > group[j].Score
			}
			return group[i].ChunkID < group[j].ChunkID
		})
		var vectorScore, bm25Score, activationScore float64
		switch aggregation {
		case AggregateSum:
			for _, cs := range group {
				vectorScore += cs.VectorScore
				bm25Score += cs.BM25Score
				activationScore += cs.ActivationScore
			}
		case AggregateMean:
			for _, cs := range group {
				vectorScore += cs.VectorScore
				bm25Score += cs.BM25Score
				activationScore += cs.ActivationScore
			}
			count := float64(len(group))
			vectorScore /= count
			bm25Score /= count
			activationScore /= count
		default:
			best := group[0]
			vectorScore = best.VectorScore
			bm25Score = best.BM25Score
			activationScore = best.ActivationScore
		}
		results = append(results, KnowledgeResult{
			KnowledgeID:     knowledgeID,
			Score:           FuseScores(vectorScore, bm25Score, activationScore, weights),
			VectorScore:     vectorScore,
			BM25Score:       bm25Score,
			ActivationScore: activationScore,
			Chunks:          group,
		})
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		return results[i].KnowledgeID < results[j].KnowledgeID
	})
	if opts.Limit > 0 && len(results) > opts.Limit {
		results = results[:opts.Limit]
	}
	return results
}

// HybridSearch is an alias for HybridScore, the hybrid-scoring entry point
// that returns knowledge results aggregated by knowledge_id.
func HybridSearch(query string, chunks []Chunk, opts HybridOptions) []KnowledgeResult {
	return HybridScore(query, chunks, opts)
}
