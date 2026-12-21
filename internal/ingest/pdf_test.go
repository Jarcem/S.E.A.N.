package ingest

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func escapePDFText(s string) string {
	return strings.NewReplacer(
		"\\", "\\\\",
		"(", "\\(",
		")", "\\)",
	).Replace(s)
}

// buildTestPDF assembles a small, well-formed PDF 1.4 file with one text page
// per entry in pages (Helvetica, WinAnsiEncoding, ASCII fixtures). The xref
// table needs exact byte offsets, so objects are emitted sequentially and the
// offsets recorded as we go.
func buildTestPDF(t *testing.T, pages []string, title string) []byte {
	t.Helper()
	pageID := func(i int) int { return 4 + 2*i }
	contentID := func(i int) int { return 5 + 2*i }
	infoID := 4 + 2*len(pages)
	total := infoID - 1
	if title != "" {
		total = infoID
	}
	objs := make([]string, total+1)
	objs[1] = "<< /Type /Catalog /Pages 2 0 R >>"
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", pageID(i))
	}
	objs[2] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages))
	objs[3] = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"
	for i, text := range pages {
		content := fmt.Sprintf("BT /F1 24 Tf 72 720 Td (%s) Tj ET\n", escapePDFText(text))
		objs[pageID(i)] = fmt.Sprintf("<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R /MediaBox [0 0 612 792] >>", contentID(i))
		objs[contentID(i)] = fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content)
	}
	if title != "" {
		objs[infoID] = fmt.Sprintf("<< /Title (%s) /Author (SEAN Tester) >>", escapePDFText(title))
	}

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, total+1)
	for i := 1; i <= total; i++ {
		if objs[i] == "" {
			t.Fatalf("test PDF object %d was not populated", i)
		}
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i, objs[i])
	}
	xrefOffset := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", total+1)
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= total; i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	infoRef := ""
	if title != "" {
		infoRef = fmt.Sprintf(" /Info %d 0 R", infoID)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R%s >>\n", total+1, infoRef)
	fmt.Fprintf(&b, "startxref\n%d\n%%%%EOF\n", xrefOffset)
	return b.Bytes()
}

func TestParsePDFExtractsPagesAndMetadata(t *testing.T) {
	pages := []string{
		"Hello PDF Page One",
		"Second page text: 42 items",
		"Third page stays searchable",
	}
	raw := buildTestPDF(t, pages, "SEAN Test PDF")
	data := tempBytes(t, "sample.pdf", raw)
	doc, err := Parse("sample.pdf", data)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.MIME != MIMEPDF {
		t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEPDF)
	}
	if doc.PageCount != 3 {
		t.Fatalf("PageCount = %d, want 3", doc.PageCount)
	}
	wantText := strings.Join(pages, "\n\n")
	if doc.Text != wantText {
		t.Fatalf("Text = %q, want %q", doc.Text, wantText)
	}
	for key, want := range map[string]string{
		"title":      "SEAN Test PDF",
		"author":     "SEAN Tester",
		"page_count": "3",
		"filename":   "sample.pdf",
		"extension":  "pdf",
	} {
		if got := doc.Metadata[key]; got != want {
			t.Errorf("Metadata[%q] = %q, want %q", key, got, want)
		}
	}
}

func TestParsePDFSinglePageWithoutInfo(t *testing.T) {
	doc, err := Parse("one.pdf", buildTestPDF(t, []string{"Solo page"}, ""))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.PageCount != 1 {
		t.Fatalf("PageCount = %d, want 1", doc.PageCount)
	}
	if doc.Text != "Solo page" {
		t.Fatalf("Text = %q, want Solo page", doc.Text)
	}
	if doc.Metadata["page_count"] != "1" {
		t.Fatalf("Metadata[page_count] = %q", doc.Metadata["page_count"])
	}
	if _, ok := doc.Metadata["title"]; ok {
		t.Fatalf("unexpected title metadata: %v", doc.Metadata)
	}
}

func TestParsePDFMalformedReturnsError(t *testing.T) {
	valid := buildTestPDF(t, []string{"A valid page"}, "")
	tests := []struct {
		name string
		data []byte
	}{
		{"plain text", []byte("this is not a PDF")},
		{"empty", nil},
		{"truncated", valid[:len(valid)/2]},
		{"bad header with comment", []byte("not a pdf\n%%EOF\n")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse("broken.pdf", tc.data)
			if err == nil {
				t.Fatalf("Parse succeeded unexpectedly: %+v", doc)
			}
			if doc != nil {
				t.Fatal("document returned alongside error")
			}
			if !errors.Is(err, ErrMalformed) {
				t.Fatalf("error = %v, want ErrMalformed", err)
			}
		})
	}
}
