// Package search provides dependency-free building blocks for hybrid
// knowledge retrieval: Unicode tokenization, deterministic hash embeddings,
// cosine similarity, a simplified BM25 scorer and chunk-level hybrid scoring
// aggregated per knowledge_id. It performs no network or database I/O and
// uses the Go standard library only.
package search

import (
	"strings"
	"unicode"
)

// Tokenize splits text into lowercase Unicode word tokens.
//
// Runs of Unicode letters and digits are kept together as one token and
// lowercased with unicode.ToLower. Han ideographs are emitted one token per
// rune so unsegmented Chinese text still produces usable terms; all other
// punctuation, symbols and whitespace act as separators. The result is nil
// when text contains no tokens.
func Tokenize(text string) []string {
	tokens := make([]string, 0, 8)
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
	}
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			flush()
			tokens = append(tokens, string(unicode.ToLower(r)))
			continue
		}
		r = unicode.ToLower(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			buf.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	if len(tokens) == 0 {
		return nil
	}
	return tokens
}

// uniqueTokens returns the distinct tokens of text in first-seen order.
func uniqueTokens(text string) []string {
	tokens := Tokenize(text)
	if len(tokens) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tokens))
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return out
}
