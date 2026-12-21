package ingest

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// effectiveOverlap mirrors the documented clamping rule for assertions.
func effectiveOverlap(maxRunes, overlapRunes int) int {
	if overlapRunes >= maxRunes {
		return maxRunes - 1
	}
	return overlapRunes
}

// reconstructFromOverlap rebuilds the covered text from a chunk list using the
// exact-overlap property: chunk[i+1] starts with the last overlap runes of
// chunk[i], so dropping those runes from every chunk after the first must
// reproduce the trimmed input.
func reconstructFromOverlap(chunks []string, overlap int) string {
	if len(chunks) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(chunks[0])
	for _, c := range chunks[1:] {
		r := []rune(c)
		if overlap > 0 && len(r) >= overlap {
			b.WriteString(string(r[overlap:]))
		} else {
			b.WriteString(c)
		}
	}
	return b.String()
}

func stripAllWhitespace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// checkChunks verifies the invariants that must hold for every split: non-empty
// valid UTF-8 chunks, rune-bounded size, exact overlap, and lossless coverage.
func checkChunks(t *testing.T, text string, chunks []string, maxRunes, overlapRunes int) {
	t.Helper()
	effective := effectiveOverlap(maxRunes, overlapRunes)
	for i, c := range chunks {
		if c == "" {
			t.Fatalf("chunk %d is empty (max=%d overlap=%d)", i, maxRunes, overlapRunes)
		}
		if !utf8.ValidString(c) {
			t.Fatalf("chunk %d is not valid UTF-8: %q", i, c)
		}
		if n := utf8.RuneCountInString(c); n > maxRunes {
			t.Fatalf("chunk %d has %d runes, max is %d", i, n, maxRunes)
		}
	}
	if effective > 0 {
		for i := 1; i < len(chunks); i++ {
			prev := []rune(chunks[i-1])
			cur := []rune(chunks[i])
			if len(prev) < effective || len(cur) < effective {
				t.Fatalf("chunks %d/%d are shorter than overlap %d", i-1, i, effective)
			}
			if got, want := string(prev[len(prev)-effective:]), string(cur[:effective]); got != want {
				t.Fatalf("overlap between chunks %d and %d = %q, want %q", i-1, i, got, want)
			}
		}
		if got, want := reconstructFromOverlap(chunks, effective), strings.TrimSpace(string([]rune(text))); got != want {
			t.Fatalf("reconstruction with overlap %d differs from trimmed input\n got: %q\nwant: %q", effective, got, want)
		}
	} else {
		if got, want := stripAllWhitespace(strings.Join(chunks, "")), stripAllWhitespace(text); got != want {
			t.Fatalf("non-whitespace coverage differs (max=%d)\n got: %q\nwant: %q", maxRunes, got, want)
		}
	}
}

func TestChunkEmptyAndShort(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		max     int
		overlap int
		want    []string
	}{
		{"empty", "", 10, 2, nil},
		{"whitespace only", " \n\t  \n", 10, 2, nil},
		{"short text", "hello", 10, 2, []string{"hello"}},
		{"exactly max", "hello", 5, 2, []string{"hello"}},
		{"outer whitespace trimmed", "  hello world \n", 100, 10, []string{"hello world"}},
		{"max one", "abc", 1, 0, []string{"a", "b", "c"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Chunk(tc.text, tc.max, tc.overlap)
			if len(got) != len(tc.want) {
				t.Fatalf("Chunk(%q, %d, %d) = %q, want %q", tc.text, tc.max, tc.overlap, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("chunk %d = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestChunkPrefersParagraphBoundaries(t *testing.T) {
	text := "Alpha beta gamma delta.\n\nEpsilon zeta eta theta.\n\nIota kappa lambda mu."
	chunks := Chunk(text, 40, 10)
	want := []string{
		"Alpha beta gamma delta.",
		"mma delta.\n\nEpsilon zeta eta theta.",
		"eta theta.\n\nIota kappa lambda mu.",
	}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks %q, want %d", len(chunks), chunks, len(want))
	}
	for i := range want {
		if chunks[i] != want[i] {
			t.Fatalf("chunk %d = %q, want %q", i, chunks[i], want[i])
		}
	}
	checkChunks(t, text, chunks, 40, 10)
}

func TestChunkPrefersSentenceBoundariesInChinese(t *testing.T) {
	text := strings.Repeat("这是第一句。", 20) // 120 runes, no whitespace
	chunks := Chunk(text, 50, 10)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %q", chunks)
	}
	for i, c := range chunks {
		if !strings.HasSuffix(c, "。") {
			t.Fatalf("chunk %d does not end at a sentence boundary: %q", i, c)
		}
	}
	checkChunks(t, text, chunks, 50, 10)
	if got := reconstructFromOverlap(chunks, 10); got != text {
		t.Fatalf("reconstruction = %q, want original text", got)
	}
}

func TestChunkHardCutAndOverlap(t *testing.T) {
	text := "abcdefghijklmnopqrstuvwxyz0123456789"
	chunks := Chunk(text, 12, 4)
	want := []string{
		"abcdefghijkl",
		"ijklmnopqrst",
		"qrstuvwxyz01",
		"yz0123456789",
	}
	if len(chunks) != len(want) {
		t.Fatalf("got %q, want %q", chunks, want)
	}
	for i := range want {
		if chunks[i] != want[i] {
			t.Fatalf("chunk %d = %q, want %q", i, chunks[i], want[i])
		}
	}
	checkChunks(t, text, chunks, 12, 4)
}

func TestChunkEmojiStaysUTF8Safe(t *testing.T) {
	text := strings.Repeat("😀🚀", 300) // 600 runes
	chunks := Chunk(text, 51, 7)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if !utf8.ValidString(c) {
			t.Fatalf("chunk %d is not valid UTF-8", i)
		}
		if strings.ContainsRune(c, utf8.RuneError) {
			t.Fatalf("chunk %d contains a replacement rune: %q", i, c)
		}
		if n := utf8.RuneCountInString(c); n > 51 {
			t.Fatalf("chunk %d has %d runes, want <= 51", i, n)
		}
	}
	checkChunks(t, text, chunks, 51, 7)
}

func TestChunkClampsOversizedOverlap(t *testing.T) {
	text := "abcdefghij"
	chunks := Chunk(text, 4, 10) // overlap clamped to max-1 = 3
	want := []string{"abcd", "bcde", "cdef", "defg", "efgh", "fghi", "ghij"}
	if len(chunks) != len(want) {
		t.Fatalf("got %q, want %q", chunks, want)
	}
	for i := range want {
		if chunks[i] != want[i] {
			t.Fatalf("chunk %d = %q, want %q", i, chunks[i], want[i])
		}
	}
	checkChunks(t, text, chunks, 4, 10)

	// overlap == max and both greater than max-1 must still terminate.
	for _, tc := range []struct{ max, overlap int }{{1, 1}, {2, 2}, {2, 9}, {5, 5}} {
		got := Chunk(text, tc.max, tc.overlap)
		if len(got) == 0 {
			t.Fatalf("Chunk(%d, %d) returned no chunks", tc.max, tc.overlap)
		}
		checkChunks(t, text, got, tc.max, tc.overlap)
	}
}

func TestChunkZeroOverlapDoesNotLoseContent(t *testing.T) {
	text := strings.Repeat("word ", 40)
	chunks := Chunk(text, 20, 0)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %q", chunks)
	}
	for i, c := range chunks {
		if strings.TrimSpace(c) != c {
			t.Fatalf("chunk %d has edge whitespace: %q", i, c)
		}
		if n := utf8.RuneCountInString(c); n > 20 {
			t.Fatalf("chunk %d has %d runes, want <= 20", i, n)
		}
	}
	checkChunks(t, text, chunks, 20, 0)
}

func TestChunkDefaults(t *testing.T) {
	text := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 70)
	got := Chunk(text, 0, 0)
	want := Chunk(text, DefaultChunkMaxRunes, DefaultChunkOverlapRunes)
	if DefaultChunkMaxRunes != 1000 || DefaultChunkOverlapRunes != 150 {
		t.Fatalf("unexpected defaults: %d/%d", DefaultChunkMaxRunes, DefaultChunkOverlapRunes)
	}
	if len(got) != len(want) {
		t.Fatalf("zero arguments yielded %d chunks, explicit defaults yielded %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("chunk %d differs between default forms", i)
		}
	}
	if fromHelper := ChunkWithDefaults(text); len(fromHelper) != len(want) || fromHelper[0] != want[0] {
		t.Fatalf("ChunkWithDefaults disagrees with explicit defaults")
	}
	if len(got) < 3 {
		t.Fatalf("expected several default chunks, got %d", len(got))
	}
	checkChunks(t, text, got, DefaultChunkMaxRunes, DefaultChunkOverlapRunes)
	for i, c := range got {
		if strings.TrimSpace(c) != c {
			t.Fatalf("default chunk %d has edge whitespace: %q", i, c)
		}
	}

	// A positive max with zero overlap disables overlap.
	zeroOverlap := Chunk(text, 1000, 0)
	if len(zeroOverlap) > len(got) {
		t.Fatalf("zero-overlap chunks (%d) should not outnumber overlapped chunks (%d)", len(zeroOverlap), len(got))
	}
	checkChunks(t, text, zeroOverlap, 1000, 0)

	// A non-positive max still honours an explicitly requested overlap.
	partial := Chunk(text, 0, 50)
	checkChunks(t, text, partial, DefaultChunkMaxRunes, 50)
}

func TestChunkInvalidUTF8BecomesValid(t *testing.T) {
	text := "ab\xff\xfecd"
	chunks := Chunk(text, 2, 1)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	for i, c := range chunks {
		if !utf8.ValidString(c) {
			t.Fatalf("chunk %d is invalid UTF-8: %q", i, c)
		}
		if utf8.RuneCountInString(c) > 2 {
			t.Fatalf("chunk %d is too long: %q", i, c)
		}
	}
	checkChunks(t, text, chunks, 2, 1)
}

func TestChunkLongWhitespaceRunIsSkipped(t *testing.T) {
	// 61 spaces is far longer than one 16-rune chunk. The chunker must not
	// emit dozens of near-identical whitespace fragments; it ends a chunk at
	// "alpha", skips the gap and resumes at "omega".
	text := "alpha " + strings.Repeat(" ", 60) + "omega"
	chunks := Chunk(text, 16, 4)
	want := []string{"alpha", "omega"}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks %q, want %q", len(chunks), chunks, want)
	}
	for i := range want {
		if chunks[i] != want[i] {
			t.Fatalf("chunk %d = %q, want %q", i, chunks[i], want[i])
		}
	}
	if got, want := stripAllWhitespace(strings.Join(chunks, "")), stripAllWhitespace(text); got != want {
		t.Fatalf("non-whitespace coverage = %q, want %q", got, want)
	}
}

func TestChunkOversizedWhitespaceGapWithMultipleBlocks(t *testing.T) {
	gap := strings.Repeat(" \n\t", 200)
	text := "first block." + gap + "second block." + gap + "third block."
	chunks := Chunk(text, 40, 10)
	want := []string{"first block.", "second block.", "third block."}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks %q, want %q", len(chunks), chunks, want)
	}
	for i := range want {
		if chunks[i] != want[i] {
			t.Fatalf("chunk %d = %q, want %q", i, chunks[i], want[i])
		}
	}
}

func TestChunkLargeWhitespaceGapIsFast(t *testing.T) {
	// Regression test for the quadratic overlap crawl through a huge
	// whitespace run: this should finish almost instantly.
	text := "before" + strings.Repeat(" ", 200000) + "after"
	chunks := Chunk(text, 1000, 150)
	if len(chunks) != 2 || chunks[0] != "before" || chunks[1] != "after" {
		t.Fatalf("got %d chunks %q, want [before after]", len(chunks), chunks)
	}
}

func TestChunkMixedTextManyShapes(t *testing.T) {
	text := "Intro paragraph with a sentence. Second sentence here!\n\n" +
		"第二段包含中文句子。还有英文 words and emoji 🚀✨ mixed in.\n" +
		"A very very long word: " + strings.Repeat("x", 90) + "\n\n" +
		strings.Repeat("Line without punctuation\n", 9) +
		"Final paragraph."
	for _, max := range []int{1, 2, 3, 5, 8, 13, 50, 200} {
		for _, overlap := range []int{0, 1, 2, 5, 20, 100} {
			chunks := Chunk(text, max, overlap)
			if len(chunks) == 0 {
				t.Fatalf("Chunk(max=%d, overlap=%d) returned no chunks", max, overlap)
			}
			checkChunks(t, text, chunks, max, overlap)
		}
	}
}
