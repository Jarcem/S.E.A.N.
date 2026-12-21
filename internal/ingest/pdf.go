package ingest

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/ledongthuc/pdf"
)

// parsePDF extracts text page by page with github.com/ledongthuc/pdf. Pages
// are joined with a blank line and PageCount always reflects the page tree,
// including pages that yield no text (for example image-only scanned pages, for
// which no OCR is attempted).
//
// The library recovers most malformed input itself, but this wrapper also turns
// any remaining panic into an ErrMalformed error so a bad upload can never
// crash an ingestion worker.
func parsePDF(data []byte) (doc *Document, err error) {
	defer func() {
		if r := recover(); r != nil {
			doc = nil
			err = fmt.Errorf("%w: parsing PDF: %v", ErrMalformed, r)
		}
	}()
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty PDF data", ErrMalformed)
	}
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: opening PDF: %w", ErrMalformed, err)
	}
	pageCount := reader.NumPage()
	if pageCount < 0 {
		return nil, fmt.Errorf("%w: invalid PDF page count %d", ErrMalformed, pageCount)
	}
	pages := make([]string, 0, pageCount)
	for i := 1; i <= pageCount; i++ {
		page := reader.Page(i)
		text, pageErr := page.GetPlainText(nil)
		if pageErr != nil {
			return nil, fmt.Errorf("%w: extracting text from PDF page %d: %w", ErrMalformed, i, pageErr)
		}
		text = strings.ToValidUTF8(text, "\uFFFD")
		if text = normalizeExtractedText(text); text != "" {
			pages = append(pages, text)
		}
	}
	meta := map[string]string{"page_count": strconv.Itoa(pageCount)}
	addPDFInfo(meta, reader)
	return &Document{
		Text:      strings.Join(pages, "\n\n"),
		MIME:      MIMEPDF,
		PageCount: pageCount,
		Metadata:  meta,
	}, nil
}

// addPDFInfo copies the optional document information dictionary into meta.
// It is best effort: a missing or malformed Info dictionary never fails a parse.
func addPDFInfo(meta map[string]string, reader *pdf.Reader) {
	defer func() { _ = recover() }()
	info := reader.Trailer().Key("Info")
	if info.IsNull() {
		return
	}
	pairs := []struct {
		key    string
		pdfKey string
	}{
		{"title", "Title"},
		{"author", "Author"},
		{"subject", "Subject"},
		{"keywords", "Keywords"},
		{"creator", "Creator"},
		{"producer", "Producer"},
		{"created", "CreationDate"},
		{"modified", "ModDate"},
	}
	for _, pair := range pairs {
		if v := strings.TrimSpace(info.Key(pair.pdfKey).Text()); v != "" {
			meta[pair.key] = v
		}
	}
}
