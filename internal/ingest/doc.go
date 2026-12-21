// Package ingest turns uploaded material into normalized text for the SEAN
// knowledge ingestion pipeline. It is pure Go, cross-platform, performs no
// network I/O and has no database dependencies.
//
// Parse recognises files by extension (case-insensitive):
//
//	.txt                 UTF-8 plain text
//	.md, .markdown       UTF-8 Markdown treated as plain text
//	.csv                 UTF-8 comma separated text kept verbatim
//	.json                UTF-8 JSON text kept verbatim
//	.html, .htm          HTML with tags removed and entities decoded; the
//	                     <title> leads the text and is also in Metadata
//	.docx                WordprocessingML paragraphs and table cells
//	.xlsx                all worksheets through excelize (rows are tab-joined)
//	.pdf                 per-page text through github.com/ledongthuc/pdf
//
// Plain text, Markdown, CSV and JSON must be valid UTF-8 (a leading UTF-8 BOM
// is removed and CRLF/CR line endings are normalized to LF). HTML is decoded
// leniently, so legacy encodings should be converted to UTF-8 by the caller.
//
// Images, audio and video are rejected with ErrUnsupported: this package
// deliberately performs no OCR or ASR. Legacy binary Office formats
// (.doc, .xls, .ppt), archive files and unknown binary content are rejected
// the same way. Built-in text extraction is MVP scope; richer layout, OCR,
// bbox and audio-time metadata remain the job of the full Docling pipeline.
//
// When the extension is absent or unknown, Parse sniffs the content and
// accepts PDF, DOCX, XLSX, HTML and UTF-8 text; anything else is unsupported.
//
// For every supported non-PDF format PageCount is zero. For PDF it is the
// number of pages reported by the PDF page tree, even when some pages have no
// extractable text (for example a scanned, image-only PDF).
//
// Metadata is always a non-nil map. Keys set for every parsed document are
// "filename" (base name) and "extension" (lower-case, without the dot) when
// available. Format-specific keys are documented on Parse.
package ingest

import "errors"

var (
	// ErrUnsupported reports a file type or content this package cannot
	// extract text from, including images, audio, video and legacy Office
	// formats. No OCR or ASR is attempted.
	ErrUnsupported = errors.New("ingest: unsupported file type")

	// ErrMalformed reports a corrupt container, XML/HTML document or PDF.
	ErrMalformed = errors.New("ingest: malformed document")

	// ErrInvalidUTF8 reports plain text (txt/md/csv/json) that is not valid
	// UTF-8. Callers should transcode such files before parsing.
	ErrInvalidUTF8 = errors.New("ingest: invalid UTF-8 text")
)

// Document is the normalized representation of one parsed source file.
type Document struct {
	// Text is the extracted text, with LF line endings. It is always valid
	// UTF-8 for the formats this package supports.
	Text string `json:"text"`
	// MIME is the media type implied by the detected format.
	MIME string `json:"mime"`
	// PageCount is the number of pages for PDF documents and 0 otherwise.
	PageCount int `json:"page_count"`
	// Metadata carries non-empty, format-specific string attributes.
	Metadata map[string]string `json:"metadata,omitempty"`
}
