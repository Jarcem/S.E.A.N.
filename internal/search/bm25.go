package search

import "math"

const (
	// DefaultBM25K1 is the default term-frequency saturation parameter.
	DefaultBM25K1 = 1.2
	// DefaultBM25B is the default document-length normalization parameter.
	DefaultBM25B = 0.75
)

// BM25Params configures the simplified Okapi BM25 scorer.
//
// K1 controls term-frequency saturation (typical 1.2–2.0); values <= 0 or
// non-finite select DefaultBM25K1. B controls length normalization in [0, 1];
// negative or non-finite values select DefaultBM25B, and values above 1 are
// clamped to 1. The zero value BM25Params{} selects DefaultBM25Params().
type BM25Params struct {
	K1 float64
	B  float64
}

// DefaultBM25Params returns K1=1.2, B=0.75.
func DefaultBM25Params() BM25Params {
	return BM25Params{K1: DefaultBM25K1, B: DefaultBM25B}
}

// withDefaults resolves the zero value and out-of-range fields.
func (p BM25Params) withDefaults() BM25Params {
	if p == (BM25Params{}) {
		return DefaultBM25Params()
	}
	out := p
	if out.K1 <= 0 || math.IsNaN(out.K1) || math.IsInf(out.K1, 0) {
		out.K1 = DefaultBM25K1
	}
	if out.B < 0 || math.IsNaN(out.B) || math.IsInf(out.B, 0) {
		out.B = DefaultBM25B
	}
	if out.B > 1 {
		out.B = 1
	}
	return out
}

// BM25 is an in-memory simplified Okapi BM25 index over a fixed corpus.
//
// Scoring for a query term t in document d is
//
//	idf(t) * tf(t,d) * (k1 + 1) / (tf(t,d) + k1 * (1 - b + b * dl(d) / avgdl))
//
// with the non-negative Robertson–Spark Jones idf
// ln(1 + (N - df(t) + 0.5) / (df(t) + 0.5)). Duplicate query tokens are
// counted once. Constructing an index tokenizes documents once; Scores may
// then be called repeatedly. A BM25 index is safe for concurrent reads.
type BM25 struct {
	params   BM25Params
	termFreq []map[string]int
	docLen   []int
	idf      map[string]float64
	avgDL    float64
}

// NewBM25 builds an index over raw text documents, tokenizing them with
// Tokenize. An empty corpus yields an empty index.
func NewBM25(docs []string, params BM25Params) *BM25 {
	tokens := make([][]string, len(docs))
	for i, doc := range docs {
		tokens[i] = Tokenize(doc)
	}
	return NewBM25Tokens(tokens, params)
}

// NewBM25Tokens builds an index over already-tokenized documents. Callers are
// expected to pass lowercase tokens as produced by Tokenize; empty tokens are
// ignored.
func NewBM25Tokens(docs [][]string, params BM25Params) *BM25 {
	b := &BM25{
		params:   params.withDefaults(),
		termFreq: make([]map[string]int, len(docs)),
		docLen:   make([]int, len(docs)),
		idf:      make(map[string]float64),
	}
	n := float64(len(docs))
	df := make(map[string]int)
	totalLen := 0
	for i, doc := range docs {
		tf := make(map[string]int, len(doc))
		length := 0
		for _, token := range doc {
			if token == "" {
				continue
			}
			tf[token]++
			length++
		}
		b.termFreq[i] = tf
		b.docLen[i] = length
		totalLen += length
		for token := range tf {
			df[token]++
		}
	}
	if len(docs) > 0 {
		b.avgDL = float64(totalLen) / n
	}
	for token, freq := range df {
		b.idf[token] = math.Log(1 + (n-float64(freq)+0.5)/(float64(freq)+0.5))
	}
	return b
}

// Size returns the number of documents in the index.
func (b *BM25) Size() int {
	if b == nil {
		return 0
	}
	return len(b.termFreq)
}

// Scores returns the BM25 score of query for every document, in corpus order.
// The returned slice has one entry per document (empty for an empty corpus).
// A nil receiver or empty query yields zero scores.
func (b *BM25) Scores(query string) []float64 {
	if b == nil {
		return nil
	}
	out := make([]float64, len(b.termFreq))
	if len(out) == 0 {
		return out
	}
	terms := uniqueTokens(query)
	if len(terms) == 0 {
		return out
	}
	for i := range out {
		out[i] = b.scoreDoc(i, terms)
	}
	return out
}

// Score returns the BM25 score of query for a single document index. It
// returns 0 for a nil receiver, an out-of-range document index or an empty
// query.
func (b *BM25) Score(query string, doc int) float64 {
	if b == nil || doc < 0 || doc >= len(b.termFreq) {
		return 0
	}
	terms := uniqueTokens(query)
	if len(terms) == 0 {
		return 0
	}
	return b.scoreDoc(doc, terms)
}

func (b *BM25) scoreDoc(doc int, terms []string) float64 {
	if b.avgDL <= 0 {
		return 0
	}
	tf := b.termFreq[doc]
	dl := float64(b.docLen[doc])
	lengthNorm := 1 - b.params.B + b.params.B*dl/b.avgDL
	var score float64
	for _, term := range terms {
		f := tf[term]
		if f == 0 {
			continue
		}
		idf, ok := b.idf[term]
		if !ok {
			continue
		}
		denom := float64(f) + b.params.K1*lengthNorm
		if denom <= 0 {
			continue
		}
		score += idf * (float64(f) * (b.params.K1 + 1)) / denom
	}
	return score
}

// BM25Scores is a convenience wrapper that builds an index with
// DefaultBM25Params and returns one score per document.
func BM25Scores(query string, docs []string) []float64 {
	return NewBM25(docs, DefaultBM25Params()).Scores(query)
}

// BM25ScoresWithParams is a convenience wrapper around NewBM25 + Scores.
func BM25ScoresWithParams(query string, docs []string, params BM25Params) []float64 {
	return NewBM25(docs, params).Scores(query)
}
