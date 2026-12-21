package ingest

import (
	"unicode"
)

const (
	// DefaultChunkMaxRunes is the default maximum chunk size, in Unicode code
	// points (runes), used by Chunk when maxRunes is non-positive.
	DefaultChunkMaxRunes = 1000
	// DefaultChunkOverlapRunes is the default overlap between adjacent chunks,
	// in Unicode code points. It is deliberately well below the chunk size.
	DefaultChunkOverlapRunes = 150

	// maxWhitespaceGapRunes is the longest whitespace run Chunk treats as an
	// ordinary separator. Longer runs are skipped as gaps (capped by maxRunes
	// for very small chunk sizes).
	maxWhitespaceGapRunes = 64
)

// Chunk splits text into overlapping, UTF-8-safe chunks of at most maxRunes
// Unicode code points each.
//
// Boundary selection prefers (in order) paragraph breaks (blank lines), line
// breaks, sentence-ending punctuation, and any whitespace; when no such
// boundary exists the chunk is cut hard at maxRunes. Boundary whitespace is
// trimmed; internal whitespace is preserved. For every chunk except the last,
// the next chunk starts overlapRunes runes before the trimmed end of the
// previous chunk, so consecutive chunks share exactly overlapRunes runes (the
// previous suffix equals the next prefix). The one exception is a long
// whitespace run (longer than maxRunes, or longer than 64 runes when maxRunes
// is larger): the gap is skipped and the next chunk starts at the following
// non-whitespace rune, so an all-whitespace region never turns into thousands
// of overlap fragments.
//
// Parameter handling:
//
//   - maxRunes <= 0 selects DefaultChunkMaxRunes.
//   - negative overlapRunes selects DefaultChunkOverlapRunes.
//   - overlapRunes >= maxRunes is clamped to maxRunes-1 so that every chunk
//     still makes progress (a 1-rune maximum therefore implies zero overlap).
//   - Chunk(text, 0, 0) selects BOTH defaults. Pass an explicit positive
//     maxRunes with overlapRunes == 0 to disable overlap.
//
// Empty or whitespace-only input returns nil. Invalid UTF-8 bytes in text are
// decoded as U+FFFD replacement characters, so the returned strings are always
// valid UTF-8 and no rune is ever split across chunk boundaries. Chunk never
// panics and always terminates.
func Chunk(text string, maxRunes, overlapRunes int) []string {
	if maxRunes <= 0 {
		if overlapRunes == 0 {
			overlapRunes = DefaultChunkOverlapRunes
		}
		maxRunes = DefaultChunkMaxRunes
	}
	if overlapRunes < 0 {
		overlapRunes = DefaultChunkOverlapRunes
	}
	if overlapRunes >= maxRunes {
		overlapRunes = maxRunes - 1
	}

	runes := []rune(text)
	n := len(runes)
	start := 0
	for start < n && unicode.IsSpace(runes[start]) {
		start++
	}
	end := n
	for end > start && unicode.IsSpace(runes[end-1]) {
		end--
	}
	if start >= end {
		return nil
	}

	chunks := make([]string, 0, (end-start)/maxRunes+1)
	for start < end {
		if end-start <= maxRunes {
			t := end
			for t > start && unicode.IsSpace(runes[t-1]) {
				t--
			}
			if t > start {
				chunks = append(chunks, string(runes[start:t]))
			}
			break
		}

		// More content follows the window: cut at the best boundary while
		// leaving at least overlapRunes+1 runes so the next chunk both
		// overlaps fully and advances.
		limit := start + maxRunes
		minCut := start + overlapRunes + 1
		minChunk := maxRunes / 2
		if minChunk <= overlapRunes {
			minChunk = overlapRunes + 1
		}
		cut := bestBreak(runes, start+minChunk, limit)
		if cut < 0 {
			// Any real boundary is preferable to splitting a word, even if
			// it produces a chunk shorter than half the maximum.
			cut = bestBreak(runes, minCut, limit)
		}
		if cut < 0 {
			cut = limit
		}
		t := cut
		for t > minCut && unicode.IsSpace(runes[t-1]) {
			t--
		}
		if t <= start {
			t = cut
		}
		// Measure the whitespace run after the fully trimmed chunk. Long
		// whitespace gaps carry no readable content: skip them rather than
		// emitting whitespace-padded fragments and crawling through the run
		// one rune at a time. Overlap is not applied across a skipped gap,
		// but all non-whitespace text is still covered in order.
		tf := t
		for tf > start && unicode.IsSpace(runes[tf-1]) {
			tf--
		}
		gapEnd := skipWhitespace(runes, tf, end)
		gapLimit := maxRunes
		if gapLimit > maxWhitespaceGapRunes {
			gapLimit = maxWhitespaceGapRunes
		}
		if gapEnd-tf > gapLimit {
			if tf > start {
				chunks = append(chunks, string(runes[start:tf]))
			}
			start = gapEnd
			continue
		}
		chunks = append(chunks, string(runes[start:t]))

		next := t - overlapRunes
		if next <= start {
			next = start + 1
		}
		if overlapRunes == 0 {
			// With no overlap the whitespace separator was already trimmed
			// from the previous chunk, so do not start the next one with it.
			for next < end && unicode.IsSpace(runes[next]) {
				next++
			}
		}
		start = next
	}
	return chunks
}

// skipWhitespace returns the index of the first non-whitespace rune at or
// after i (bounded by end), or end when only whitespace remains.
func skipWhitespace(runes []rune, i, end int) int {
	for i < end && unicode.IsSpace(runes[i]) {
		i++
	}
	return i
}

// ChunkWithDefaults is shorthand for Chunk(text, DefaultChunkMaxRunes,
// DefaultChunkOverlapRunes).
func ChunkWithDefaults(text string) []string {
	return Chunk(text, DefaultChunkMaxRunes, DefaultChunkOverlapRunes)
}

// Break quality classes, lowest to highest.
const (
	breakNone = iota
	breakWhitespace
	breakSentence
	breakNewline
	breakParagraph
)

// bestBreak returns the best cut position (an exclusive rune index) in
// [from, to], preferring the highest boundary class and the latest position
// within that class. It returns -1 when the range holds no boundary.
func bestBreak(r []rune, from, to int) int {
	if from < 1 {
		from = 1
	}
	if to > len(r) {
		to = len(r)
	}
	bestPos, bestKind := -1, breakNone
	for i := from; i <= to; i++ {
		kind := classifyBreak(r, i)
		if kind == breakNone {
			continue
		}
		if kind > bestKind {
			bestKind, bestPos = kind, i
		} else if kind == bestKind {
			bestPos = i
		}
	}
	return bestPos
}

// classifyBreak describes the boundary immediately before rune index i, i.e.
// after r[i-1], and returns breakNone when there is no boundary there.
func classifyBreak(r []rune, i int) int {
	if i <= 0 || i > len(r) {
		return breakNone
	}
	c := r[i-1]
	if c == '\n' {
		newlines := 0
		k := i - 1
	scan:
		for k >= 0 {
			switch r[k] {
			case '\n':
				newlines++
				k--
			case ' ', '\t', '\r':
				k--
			default:
				break scan
			}
		}
		if newlines >= 2 {
			return breakParagraph
		}
		return breakNewline
	}
	if unicode.IsSpace(c) {
		// A trailing space after sentence punctuation still belongs to the
		// sentence boundary: "done. Next" cuts after the space.
		k := i - 1
		for k >= 0 && (r[k] == ' ' || r[k] == '\t' || r[k] == '\r') {
			k--
		}
		if k >= 0 && isSentenceEnd(r, k) {
			return breakSentence
		}
		return breakWhitespace
	}
	if isSentenceEnd(r, i-1) {
		return breakSentence
	}
	return breakNone
}

// isSentenceEnd reports whether r[i] ends a sentence or clause. A period only
// counts when it is not embedded in a number, domain or abbreviation: it must
// be followed by whitespace, a closing quote/bracket, or the end of the text.
func isSentenceEnd(r []rune, i int) bool {
	if i < 0 || i >= len(r) {
		return false
	}
	switch r[i] {
	case '。', '！', '？', '!', '?', ';', '；', '…':
		return true
	case '.':
		if i+1 >= len(r) {
			return true
		}
		next := r[i+1]
		return unicode.IsSpace(next) || next == '"' || next == '\'' ||
			next == ')' || next == ']' || next == '}' || next == '”' || next == '’'
	}
	return false
}
