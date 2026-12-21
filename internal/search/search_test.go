package search_test

import (
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/search"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func assertNear(t *testing.T, name string, got, want float64) {
	t.Helper()
	if !almostEqual(got, want, 1e-9) {
		t.Fatalf("%s = %.12f, want %.12f", name, got, want)
	}
}

func resultsByKnowledge(results []search.KnowledgeResult) map[string]search.KnowledgeResult {
	m := make(map[string]search.KnowledgeResult, len(results))
	for _, r := range results {
		m[r.KnowledgeID] = r
	}
	return m
}

func TestTokenize(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "empty", text: "", want: nil},
		{name: "punct only", text: "!!! ...", want: nil},
		{name: "basic lower", text: "Hello, WORLD! 123", want: []string{"hello", "world", "123"}},
		{name: "unicode lower", text: "Unicode WÖRD and Café", want: []string{"unicode", "wörd", "and", "café"}},
		{name: "mixed case", text: "ABC abc AbC", want: []string{"abc", "abc", "abc"}},
		{name: "han per rune", text: "知识 激活层", want: []string{"知", "识", "激", "活", "层"}},
		{name: "han unsegmented", text: "知识激活层", want: []string{"知", "识", "激", "活", "层"}},
		{name: "separators", text: "Hello—世界_foo-bar", want: []string{"hello", "世", "界", "foo", "bar"}},
		{name: "apostrophe", text: "Don't stop", want: []string{"don", "t", "stop"}},
		{name: "tabs and newlines", text: "one\ttwo\nthree", want: []string{"one", "two", "three"}},
		{name: "digits and letters", text: "Go1.27 bm25", want: []string{"go1", "27", "bm25"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := search.Tokenize(tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Tokenize(%q) = %#v, want %#v", tc.text, got, tc.want)
			}
		})
	}
}

func TestHashEmbedderDefaultsAndDeterminism(t *testing.T) {
	var zero search.HashEmbedder
	if zero.Dimensions() != search.DefaultEmbeddingDim || search.DefaultEmbeddingDim != 64 {
		t.Fatalf("zero-value dimensions = %d, want 64", zero.Dimensions())
	}
	vec := zero.Embed("knowledge activation graph")
	if len(vec) != 64 {
		t.Fatalf("default embedding length = %d, want 64", len(vec))
	}
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	assertNear(t, "default vector L2 norm", math.Sqrt(norm), 1)

	custom := search.NewHashEmbedder(128)
	if custom.Dimensions() != 128 {
		t.Fatalf("custom dimensions = %d, want 128", custom.Dimensions())
	}
	if got := len(custom.Embed("text")); got != 128 {
		t.Fatalf("custom embedding length = %d, want 128", got)
	}
	if got := search.NewHashEmbedder(0).Dimensions(); got != 64 {
		t.Errorf("NewHashEmbedder(0) dimensions = %d, want default 64", got)
	}
	if got := (search.HashEmbedder{Dim: -5}).Dimensions(); got != 64 {
		t.Errorf("negative Dim dimensions = %d, want default 64", got)
	}

	// Deterministic across calls and across value copies.
	a := zero.Embed("deterministic hash embedding")
	b := zero.Embed("deterministic hash embedding")
	if !reflect.DeepEqual(a, b) {
		t.Fatal("HashEmbedder is not deterministic")
	}
	c := (&zero).Embed("deterministic hash embedding")
	if !reflect.DeepEqual(a, c) {
		t.Fatal("HashEmbedder pointer and value receivers differ")
	}

	// Embed returns a fresh slice: mutating one result must not leak into the next.
	a[0] += 100
	d := zero.Embed("deterministic hash embedding")
	if !reflect.DeepEqual(b, d) {
		t.Fatal("mutating an Embed result changed later results")
	}

	// Empty / punctuation-only text yields an all-zero vector.
	empty := zero.Embed("!!!")
	if len(empty) != 64 {
		t.Fatalf("empty-text vector length = %d, want 64", len(empty))
	}
	for i, v := range empty {
		if v != 0 {
			t.Fatalf("empty-text vector[%d] = %v, want 0", i, v)
		}
	}
	if sim := search.CosineSimilarity(empty, zero.Embed("anything")); sim != 0 {
		t.Fatalf("cosine with empty text = %v, want 0", sim)
	}

	// Normalization holds for long and repeated texts too.
	long := zero.Embed("alpha alpha alpha beta beta gamma delta epsilon zeta eta theta")
	norm = 0
	for _, v := range long {
		norm += v * v
	}
	assertNear(t, "long vector L2 norm", math.Sqrt(norm), 1)
	for i, v := range long {
		if v < 0 || v > 1 {
			t.Fatalf("non-negative normalized component [%d] = %v", i, v)
		}
	}
}

func TestHashEmbedderSimilarityOrdering(t *testing.T) {
	emb := search.NewHashEmbedder(256)
	query := "knowledge activation graph propagation"
	related := "knowledge activation graph propagation layer"
	partial := "knowledge graph"
	unrelated := "banana bread chocolate recipe"
	q := emb.Embed(query)
	rel := search.CosineSimilarity(q, emb.Embed(related))
	par := search.CosineSimilarity(q, emb.Embed(partial))
	unrel := search.CosineSimilarity(q, emb.Embed(unrelated))
	if !(rel > par && par > unrel) {
		t.Fatalf("similarity ordering not as expected: related=%v partial=%v unrelated=%v", rel, par, unrel)
	}
	if rel > 1 || unrel < 0 {
		t.Fatalf("similarity outside [0,1]: related=%v unrelated=%v", rel, unrel)
	}
	if got := search.CosineSimilarity(q, emb.Embed(query)); !almostEqual(got, 1, 1e-9) {
		t.Fatalf("cosine(text,text) = %v, want 1", got)
	}

	// The embedder is a bag-of-tokens hash: token order does not matter.
	if !reflect.DeepEqual(emb.Embed("alpha beta"), emb.Embed("beta alpha")) {
		t.Error("token order changed the hash embedding")
	}
}

func TestCosineSimilarity(t *testing.T) {
	tests := []struct {
		name string
		a, b []float64
		want float64
	}{
		{name: "identical", a: []float64{1, 0}, b: []float64{1, 0}, want: 1},
		{name: "orthogonal", a: []float64{1, 0}, b: []float64{0, 1}, want: 0},
		{name: "opposite", a: []float64{1, 0}, b: []float64{-1, 0}, want: -1},
		{name: "scaled", a: []float64{1, 2, 3}, b: []float64{2, 4, 6}, want: 1},
		{name: "general", a: []float64{1, 2, 0}, b: []float64{2, 1, 0}, want: 0.8},
		{name: "zero left", a: []float64{0, 0}, b: []float64{1, 2}, want: 0},
		{name: "zero right", a: []float64{1, 2}, b: []float64{0, 0}, want: 0},
		{name: "both zero", a: []float64{0, 0}, b: []float64{0, 0}, want: 0},
		{name: "empty", a: nil, b: nil, want: 0},
		{name: "mismatched lengths use common prefix", a: []float64{1, 2, 100}, b: []float64{2, 1}, want: 0.8},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := search.CosineSimilarity(tc.a, tc.b)
			if !almostEqual(got, tc.want, 1e-12) {
				t.Fatalf("CosineSimilarity(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestBM25Ranking(t *testing.T) {
	docs := []string{
		"go search engine",
		"bm25 ranking algorithm",
		"search bm25 ranking",
		"banana bread recipe",
	}
	bm := search.NewBM25(docs, search.BM25Params{})
	if bm.Size() != 4 {
		t.Fatalf("Size() = %d, want 4", bm.Size())
	}

	scores := bm.Scores("bm25 search")
	if len(scores) != 4 {
		t.Fatalf("len(scores) = %d, want 4", len(scores))
	}
	if !(scores[2] > scores[0] && scores[2] > scores[1]) {
		t.Fatalf("doc with both query terms must rank first: %v", scores)
	}
	if !(scores[0] > 0 && scores[1] > 0) {
		t.Fatalf("partial matches must score positively: %v", scores)
	}
	if scores[3] != 0 {
		t.Fatalf("non-matching document score = %v, want 0", scores[3])
	}

	// Query-specific ranking: 'search engine' strongly favours doc 0.
	scores = bm.Scores("search engine")
	if !(scores[0] > scores[2] && scores[2] > 0) {
		t.Fatalf("ranking for 'search engine' = %v, want doc0 > doc2 > 0", scores)
	}
	if scores[1] != 0 || scores[3] != 0 {
		t.Fatalf("docs without 'search'/'engine' should score 0: %v", scores)
	}

	// Score(query, doc) must equal the matching element of Scores(query).
	for i := range docs {
		if got := bm.Score("bm25 search", i); !almostEqual(got, bm.Scores("bm25 search")[i], 1e-12) {
			t.Errorf("Score(doc=%d) = %v, Scores()[%d] = %v", i, got, i, bm.Scores("bm25 search")[i])
		}
	}
	if bm.Score("bm25", -1) != 0 || bm.Score("bm25", 4) != 0 {
		t.Error("out-of-range Score should return 0")
	}

	// Convenience wrapper matches NewBM25 with default params.
	if got := search.BM25Scores("bm25 search", docs); !reflect.DeepEqual(got, bm.Scores("bm25 search")) {
		t.Fatalf("BM25Scores = %v, want %v", got, bm.Scores("bm25 search"))
	}
	if got := search.BM25ScoresWithParams("bm25 search", docs, search.BM25Params{}); !reflect.DeepEqual(got, bm.Scores("bm25 search")) {
		t.Fatalf("BM25ScoresWithParams = %v, want %v", got, bm.Scores("bm25 search"))
	}
}

func TestBM25IDFRarityAndLengthNormalization(t *testing.T) {
	// The rare term must outweigh the common term that appears everywhere.
	docs := []string{"rare common", "common", "common", "common", "common"}
	bm := search.NewBM25(docs, search.BM25Params{})
	rare := bm.Scores("rare")[0]
	common := bm.Scores("common")[0]
	if !(rare > common) {
		t.Fatalf("rare term score %v must exceed common term score %v", rare, common)
	}

	// With b > 0 a shorter document with the same term frequency wins.
	docs = []string{"alpha", "alpha filler filler filler filler"}
	bm = search.NewBM25(docs, search.BM25Params{})
	scores := bm.Scores("alpha")
	if !(scores[0] > scores[1] && scores[1] > 0) {
		t.Fatalf("length normalization failed: %v", scores)
	}

	// B=0 must be respected: length no longer matters.
	bm = search.NewBM25(docs, search.BM25Params{K1: 1.2, B: 0})
	scores = bm.Scores("alpha")
	if !almostEqual(scores[0], scores[1], 1e-12) {
		t.Fatalf("B=0 scores should be equal: %v", scores)
	}

	// More occurrences of the query term score higher, but sublinearly.
	docs = []string{"alpha beta", "alpha alpha beta", "alpha alpha alpha beta"}
	bm = search.NewBM25(docs, search.BM25Params{})
	scores = bm.Scores("alpha")
	if !(scores[2] > scores[1] && scores[1] > scores[0] && scores[0] > 0) {
		t.Fatalf("term-frequency ordering failed: %v", scores)
	}
	if scores[1]-scores[0] < scores[2]-scores[1] {
		t.Fatalf("term-frequency gains should saturate: %v", scores)
	}
}

func TestBM25EdgeCasesAndParamDefaults(t *testing.T) {
	docs := []string{"alpha beta", "alpha"}
	defaults := search.DefaultBM25Params()
	if defaults.K1 != 1.2 || defaults.B != 0.75 {
		t.Fatalf("DefaultBM25Params() = %+v, want K1=1.2 B=0.75", defaults)
	}
	zero := search.NewBM25(docs, search.BM25Params{})
	explicit := search.NewBM25(docs, defaults)
	if !reflect.DeepEqual(zero.Scores("alpha"), explicit.Scores("alpha")) {
		t.Fatal("zero BM25Params must equal DefaultBM25Params")
	}

	// Duplicate query tokens are counted once.
	if !reflect.DeepEqual(zero.Scores("alpha alpha alpha"), zero.Scores("alpha")) {
		t.Fatal("duplicate query tokens should be deduplicated")
	}

	// No query terms / no matching terms yield zero scores of length N.
	for _, q := range []string{"", "!!!", "zzz"} {
		scores := zero.Scores(q)
		if len(scores) != 2 {
			t.Fatalf("Scores(%q) length = %d, want 2", q, len(scores))
		}
		for i, s := range scores {
			if s != 0 {
				t.Fatalf("Scores(%q)[%d] = %v, want 0", q, i, s)
			}
		}
	}

	empty := search.NewBM25(nil, search.BM25Params{})
	if empty.Size() != 0 {
		t.Fatalf("empty corpus Size() = %d, want 0", empty.Size())
	}
	if got := empty.Scores("anything"); len(got) != 0 {
		t.Fatalf("empty corpus Scores() = %v, want empty", got)
	}
	if got := empty.Score("anything", 0); got != 0 {
		t.Fatalf("empty corpus Score() = %v, want 0", got)
	}
	var nilBM *search.BM25
	if nilBM.Size() != 0 || nilBM.Score("x", 0) != 0 || nilBM.Scores("x") != nil {
		t.Error("nil BM25 receiver methods should be safe")
	}

	// Pre-tokenized corpus produces the same index as raw text.
	tokens := [][]string{{"alpha", "beta"}, {"alpha"}}
	bmTokens := search.NewBM25Tokens(tokens, search.BM25Params{})
	if !reflect.DeepEqual(bmTokens.Scores("alpha"), zero.Scores("alpha")) {
		t.Fatal("NewBM25Tokens does not match NewBM25")
	}
	if bmTokens.Size() != 2 {
		t.Fatalf("Size() = %d, want 2", bmTokens.Size())
	}
}

// keywordEmbedder maps the small test vocabulary to explicit dimensions so
// weight tests do not depend on hash collisions.
type keywordEmbedder struct {
	vocab []string
}

func (e keywordEmbedder) Embed(text string) []float64 {
	vec := make([]float64, len(e.vocab))
	for _, token := range search.Tokenize(text) {
		for i, word := range e.vocab {
			if token == word {
				vec[i]++
			}
		}
	}
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	if norm == 0 {
		return vec
	}
	norm = math.Sqrt(norm)
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}

func weightTestFixture() (string, []search.Chunk, keywordEmbedder) {
	query := "alpha alpha alpha beta"
	chunks := []search.Chunk{
		{ID: "a", KnowledgeID: "kA", Text: "alpha alpha alpha alpha"},
		{ID: "b", KnowledgeID: "kB", Text: "beta"},
	}
	for i := 0; i < 10; i++ {
		chunks = append(chunks, search.Chunk{
			ID:          fmt.Sprintf("f%02d", i),
			KnowledgeID: fmt.Sprintf("fill%02d", i),
			Text:        "alpha filler",
		})
	}
	emb := keywordEmbedder{vocab: []string{"alpha", "beta", "filler"}}
	return query, chunks, emb
}

func TestHybridCallerWeightsControlRanking(t *testing.T) {
	query, chunks, emb := weightTestFixture()

	// Vector-only weighting ranks kA top (it is pure alpha, matching the
	// query's alpha-heavy bag of tokens); BM25's idf favours the rare beta
	// term, so BM25-only weighting ranks kB top. The same chunks therefore
	// prove that caller weights are actually applied.
	vectorOnly := search.HybridScore(query, chunks, search.HybridOptions{
		Embedder: emb,
		Weights:  search.Weights{Vector: 1},
	})
	if len(vectorOnly) != 12 {
		t.Fatalf("vector-only results = %d, want 12", len(vectorOnly))
	}
	if vectorOnly[0].KnowledgeID != "kA" {
		t.Fatalf("vector-only top = %q, want kA (scores: %v)", vectorOnly[0].KnowledgeID, topScores(vectorOnly, 4))
	}
	if vectorOnly[len(vectorOnly)-1].KnowledgeID != "kB" {
		t.Fatalf("vector-only last = %q, want kB", vectorOnly[len(vectorOnly)-1].KnowledgeID)
	}
	assertNear(t, "kA vector score", vectorOnly[0].Score, 3/math.Sqrt(10))
	assertNear(t, "kA activation", vectorOnly[0].ActivationScore, 0)

	bm25Only := search.HybridScore(query, chunks, search.HybridOptions{
		Embedder: emb,
		Weights:  search.Weights{BM25: 1},
	})
	if bm25Only[0].KnowledgeID != "kB" {
		t.Fatalf("BM25-only top = %q, want kB (scores: %v)", bm25Only[0].KnowledgeID, topScores(bm25Only, 4))
	}
	if !(bm25Only[0].BM25Score > 0) {
		t.Fatalf("kB BM25 score = %v, want > 0", bm25Only[0].BM25Score)
	}
	// Weight 0 must zero out the vector component in the fused score.
	assertNear(t, "kB BM25-only fused score", bm25Only[0].Score, bm25Only[0].BM25Score)

	// The zero Weights value selects DefaultWeights: vector .6 + BM25 .4.
	defaults := search.HybridScore(query, chunks, search.HybridOptions{Embedder: emb})
	if defaults[0].KnowledgeID != "kB" {
		t.Fatalf("default-weight top = %q, want kB", defaults[0].KnowledgeID)
	}
	defaultWeights := search.DefaultWeights()
	if defaultWeights.Vector != 0.6 || defaultWeights.BM25 != 0.4 || defaultWeights.Activation != 0 {
		t.Fatalf("DefaultWeights() = %+v, want {.6 .4 0}", defaultWeights)
	}
	for _, r := range defaults {
		want := search.FuseScores(r.VectorScore, r.BM25Score, r.ActivationScore, defaultWeights)
		if !almostEqual(r.Score, want, 1e-12) {
			t.Fatalf("%s default fusion = %v, want %v", r.KnowledgeID, r.Score, want)
		}
	}
}

func topScores(results []search.KnowledgeResult, n int) []string {
	if n > len(results) {
		n = len(results)
	}
	out := make([]string, 0, n)
	for _, r := range results[:n] {
		out = append(out, fmt.Sprintf("%s=%.4f", r.KnowledgeID, r.Score))
	}
	return out
}

func TestHybridAggregationByKnowledgeID(t *testing.T) {
	chunks := []search.Chunk{
		{ID: "k1-a", KnowledgeID: "k1", Text: "activation"},
		{ID: "k1-b", KnowledgeID: "k1", Text: "graph"},
		{ID: "k2-a", KnowledgeID: "k2", Text: "activation graph"},
	}
	query := "activation graph"
	bm25Only := search.Weights{BM25: 1}

	// AggregateMax (the default): each knowledge item is represented by its
	// best chunk. k2's single chunk has both terms and wins.
	maxResults := search.HybridScore(query, chunks, search.HybridOptions{Weights: bm25Only})
	if len(maxResults) != 2 {
		t.Fatalf("len(maxResults) = %d, want 2 knowledge items", len(maxResults))
	}
	if maxResults[0].KnowledgeID != "k2" {
		t.Fatalf("max aggregation top = %q, want k2", maxResults[0].KnowledgeID)
	}
	m := resultsByKnowledge(maxResults)
	if len(m["k1"].Chunks) != 2 {
		t.Fatalf("k1 should aggregate 2 chunks, got %d", len(m["k1"].Chunks))
	}
	if m["k1"].Score != m["k1"].Chunks[0].Score {
		t.Errorf("max aggregation score %v != best chunk score %v", m["k1"].Score, m["k1"].Chunks[0].Score)
	}
	if m["k1"].BM25Score != m["k1"].Chunks[0].BM25Score {
		t.Errorf("max aggregation must report the winning chunk's components")
	}
	if m["k1"].Chunks[0].Score < m["k1"].Chunks[1].Score {
		t.Errorf("chunks must be sorted by score descending: %+v", m["k1"].Chunks)
	}
	if m["k1"].Chunks[0].ChunkID != "k1-a" {
		t.Errorf("tied chunks should sort by ChunkID: first = %q", m["k1"].Chunks[0].ChunkID)
	}

	// AggregateSum: k1's two medium chunks sum to more than k2's one strong chunk.
	sumResults := search.HybridScore(query, chunks, search.HybridOptions{Weights: bm25Only, Aggregation: search.AggregateSum})
	if sumResults[0].KnowledgeID != "k1" {
		t.Fatalf("sum aggregation top = %q, want k1 (scores: %v)", sumResults[0].KnowledgeID, topScores(sumResults, 2))
	}
	sm := resultsByKnowledge(sumResults)
	var sumBM25 float64
	for _, cs := range sm["k1"].Chunks {
		sumBM25 += cs.BM25Score
	}
	assertNear(t, "sum BM25 component", sm["k1"].BM25Score, sumBM25)
	assertNear(t, "sum fused score", sm["k1"].Score, sm["k1"].BM25Score)
	if sm["k1"].Score <= sm["k2"].Score {
		t.Errorf("sum score k1=%v should exceed k2=%v", sm["k1"].Score, sm["k2"].Score)
	}

	// AggregateMean: averaging favours k2's strong single chunk again.
	meanResults := search.HybridScore(query, chunks, search.HybridOptions{Weights: bm25Only, Aggregation: search.AggregateMean})
	if meanResults[0].KnowledgeID != "k2" {
		t.Fatalf("mean aggregation top = %q, want k2", meanResults[0].KnowledgeID)
	}
	mm := resultsByKnowledge(meanResults)
	assertNear(t, "mean BM25 component", mm["k1"].BM25Score, sumBM25/2)
	assertNear(t, "mean fused score", mm["k1"].Score, mm["k1"].BM25Score)
	if mm["k2"].Score <= mm["k1"].Score {
		t.Errorf("mean score k2=%v should exceed k1=%v", mm["k2"].Score, mm["k1"].Score)
	}

	// An unknown aggregation string falls back to max.
	unknown := search.HybridScore(query, chunks, search.HybridOptions{Weights: bm25Only, Aggregation: search.Aggregation("median")})
	if !reflect.DeepEqual(unknown, maxResults) {
		t.Error("unknown aggregation should fall back to max")
	}
}

func TestHybridActivationWeightAndFusion(t *testing.T) {
	chunks := []search.Chunk{
		{ID: "c1", KnowledgeID: "k1", Text: "knowledge activation graph", Activation: 0.8},
		{ID: "c2", KnowledgeID: "k2", Text: "knowledge graph", Activation: 0.1},
		{ID: "c3", KnowledgeID: "k3", Text: "banana bread", Activation: 0.5},
	}
	query := "knowledge graph"
	weights := search.Weights{Vector: 0.5, BM25: 0.3, Activation: 0.2}
	results := search.HybridScore(query, chunks, search.HybridOptions{Weights: weights})
	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}

	emb := search.HashEmbedder{}
	bm := search.NewBM25([]string{chunks[0].Text, chunks[1].Text, chunks[2].Text}, search.BM25Params{})
	bmScores := bm.Scores(query)
	q := emb.Embed(query)
	byKnowledge := resultsByKnowledge(results)
	for i, c := range chunks {
		r := byKnowledge[c.KnowledgeID]
		if len(r.Chunks) != 1 {
			t.Fatalf("%s chunks = %d, want 1", c.KnowledgeID, len(r.Chunks))
		}
		wantVector := search.CosineSimilarity(q, emb.Embed(c.Text))
		assertNear(t, c.KnowledgeID+" vector", r.VectorScore, wantVector)
		assertNear(t, c.KnowledgeID+" bm25", r.BM25Score, bmScores[i])
		assertNear(t, c.KnowledgeID+" activation", r.ActivationScore, c.Activation)
		want := search.FuseScores(wantVector, bmScores[i], c.Activation, weights)
		assertNear(t, c.KnowledgeID+" fused", r.Score, want)
		assertNear(t, c.KnowledgeID+" chunk fused", r.Chunks[0].Score, want)
	}
	if results[0].KnowledgeID != "k1" {
		t.Fatalf("weighted top = %q, want k1 (scores: %v)", results[0].KnowledgeID, topScores(results, 3))
	}

	// Activation-only weighting must order purely by the activation score.
	actOnly := search.HybridScore(query, chunks, search.HybridOptions{Weights: search.Weights{Activation: 1}})
	gotOrder := []string{actOnly[0].KnowledgeID, actOnly[1].KnowledgeID, actOnly[2].KnowledgeID}
	wantOrder := []string{"k1", "k3", "k2"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("activation-only order = %v, want %v", gotOrder, wantOrder)
	}
	assertNear(t, "activation-only k1 score", actOnly[0].Score, 0.8)
	assertNear(t, "activation-only k2 score", actOnly[2].Score, 0.1)

	// FuseScores itself is the plain weighted sum.
	if got := search.FuseScores(0.8, 0.4, 0.2, search.Weights{Vector: 0.5, BM25: 0.3, Activation: 0.2}); !almostEqual(got, 0.56, 1e-12) {
		t.Fatalf("FuseScores = %v, want 0.56", got)
	}
}

func TestScoreChunksOrderAndFormula(t *testing.T) {
	query := "knowledge graph activation"
	chunks := []search.Chunk{
		{ID: "c1", KnowledgeID: "k1", Text: "knowledge graph activation propagation", Activation: 0.7},
		{ID: "c2", KnowledgeID: "k2", Text: "banana bread recipe", Activation: 0.1},
	}
	weights := search.Weights{Vector: 0.5, BM25: 0.3, Activation: 0.2}
	scored := search.ScoreChunks(query, chunks, search.HybridOptions{Weights: weights})
	if len(scored) != 2 {
		t.Fatalf("len(scored) = %d, want 2", len(scored))
	}
	emb := search.HashEmbedder{}
	q := emb.Embed(query)
	bm := search.NewBM25([]string{chunks[0].Text, chunks[1].Text}, search.BM25Params{})
	bmScores := bm.Scores(query)
	for i, c := range chunks {
		if scored[i].ChunkID != c.ID || scored[i].KnowledgeID != c.KnowledgeID || scored[i].Text != c.Text {
			t.Errorf("chunk score order/identity mismatch at %d: %+v", i, scored[i])
		}
		wantVector := search.CosineSimilarity(q, emb.Embed(c.Text))
		assertNear(t, c.ID+" vector", scored[i].VectorScore, wantVector)
		assertNear(t, c.ID+" bm25", scored[i].BM25Score, bmScores[i])
		assertNear(t, c.ID+" activation", scored[i].ActivationScore, c.Activation)
		want := search.FuseScores(wantVector, bmScores[i], c.Activation, weights)
		assertNear(t, c.ID+" score", scored[i].Score, want)
	}
	if !(scored[0].Score > scored[1].Score) {
		t.Fatalf("matching chunk should outscore unrelated chunk: %+v", scored)
	}

	// Zero options select: HashEmbedder(64), DefaultWeights (.6/.4/0), default BM25.
	defaults := search.ScoreChunks(query, chunks, search.HybridOptions{})
	dw := search.DefaultWeights()
	for i, c := range chunks {
		want := search.FuseScores(defaults[i].VectorScore, defaults[i].BM25Score, c.Activation, dw)
		assertNear(t, c.ID+" default score", defaults[i].Score, want)
		wantVector := search.CosineSimilarity(q, emb.Embed(c.Text))
		assertNear(t, c.ID+" default vector", defaults[i].VectorScore, wantVector)
		assertNear(t, c.ID+" default bm25", defaults[i].BM25Score, bmScores[i])
	}
	if !almostEqual(defaults[0].Score, 0.6*defaults[0].VectorScore+0.4*defaults[0].BM25Score, 1e-12) {
		t.Fatalf("default weights are not 0.6/0.4: %+v", defaults[0])
	}
}

func TestHybridLimitTieBreakAndEmptyInputs(t *testing.T) {
	chunks := []search.Chunk{
		{ID: "chunk-b", KnowledgeID: "kb", Text: "same text"},
		{ID: "chunk-a", KnowledgeID: "ka", Text: "same text"},
	}
	results := search.HybridScore("same text", chunks, search.HybridOptions{})
	if len(results) != 2 {
		t.Fatalf("len(results) = %d, want 2", len(results))
	}
	if results[0].KnowledgeID != "ka" || results[1].KnowledgeID != "kb" {
		t.Fatalf("tie-break order = %q, %q; want ka, kb", results[0].KnowledgeID, results[1].KnowledgeID)
	}
	if !almostEqual(results[0].Score, results[1].Score, 0) {
		t.Fatalf("identical chunks should tie exactly: %v vs %v", results[0].Score, results[1].Score)
	}

	limited := search.HybridScore("same text", chunks, search.HybridOptions{Limit: 1})
	if len(limited) != 1 || limited[0].KnowledgeID != "ka" {
		t.Fatalf("Limit=1 result = %+v, want only ka", limited)
	}
	if all := search.HybridScore("same text", chunks, search.HybridOptions{Limit: 10}); len(all) != 2 {
		t.Errorf("Limit larger than result count should keep all, got %d", len(all))
	}
	if all := search.HybridScore("same text", chunks, search.HybridOptions{Limit: -1}); len(all) != 2 {
		t.Errorf("negative Limit should mean no limit, got %d", len(all))
	}

	if got := search.HybridScore("anything", nil, search.HybridOptions{}); len(got) != 0 {
		t.Fatalf("empty chunk list should yield no results, got %+v", got)
	}
	if got := search.ScoreChunks("anything", nil, search.HybridOptions{}); len(got) != 0 {
		t.Fatalf("empty chunk list should yield no chunk scores, got %+v", got)
	}

	// One chunk is valid and produces one knowledge result.
	one := search.HybridSearch("knowledge graph", []search.Chunk{{ID: "only", KnowledgeID: "k", Text: "knowledge graph"}}, search.HybridOptions{})
	if len(one) != 1 || one[0].KnowledgeID != "k" || len(one[0].Chunks) != 1 {
		t.Fatalf("single-chunk hybrid result = %+v", one)
	}
	if !(one[0].Score > 0) {
		t.Errorf("matching single chunk score = %v, want > 0", one[0].Score)
	}
}

func TestHybridSearchAliasMatchesHybridScore(t *testing.T) {
	query, chunks, emb := weightTestFixture()
	opts := search.HybridOptions{Embedder: emb, Weights: search.Weights{Vector: 0.4, BM25: 0.4, Activation: 0.2}, Limit: 5}
	a := search.HybridScore(query, chunks, opts)
	b := search.HybridSearch(query, chunks, opts)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("HybridSearch differs from HybridScore:\n%+v\n%+v", b, a)
	}
}
