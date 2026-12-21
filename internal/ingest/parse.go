package ingest

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Media types reported in Document.MIME.
const (
	MIMEText     = "text/plain"
	MIMEMarkdown = "text/markdown"
	MIMECSV      = "text/csv"
	MIMEJSON     = "application/json"
	MIMEHTML     = "text/html"
	MIMEDOCX     = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	MIMEXLSX     = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	MIMEPDF      = "application/pdf"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// mediaExtensionKind maps extensions that would need OCR/ASR/video analysis to
// the kind of pipeline they would require.
var mediaExtensionKind = map[string]string{
	"png": "image", "jpg": "image", "jpeg": "image", "gif": "image",
	"webp": "image", "bmp": "image", "tif": "image", "tiff": "image",
	"ico": "image", "heic": "image", "heif": "image", "avif": "image",
	"psd": "image", "svg": "image",

	"mp3": "audio", "wav": "audio", "wave": "audio", "m4a": "audio",
	"aac": "audio", "flac": "audio", "ogg": "audio", "oga": "audio",
	"opus": "audio", "wma": "audio", "amr": "audio", "aiff": "audio",
	"aif": "audio", "mid": "audio", "midi": "audio",

	"mp4": "video", "m4v": "video", "mov": "video", "avi": "video",
	"mkv": "video", "webm": "video", "wmv": "video", "flv": "video",
	"mpeg": "video", "mpg": "video", "3gp": "video",
}

// unsupportedExtensions are known formats that this package intentionally
// does not parse. Unknown extensions are content-sniffed instead.
var unsupportedExtensions = map[string]bool{
	// Legacy binary Office / rich text / OpenDocument containers.
	"doc": true, "dot": true, "xls": true, "xlt": true, "xlsb": true,
	"ppt": true, "pps": true, "pot": true, "odt": true, "ods": true,
	"odp": true, "rtf": true,
	// Archives, including ZIP files that merely contain documents.
	"zip": true, "rar": true, "7z": true, "tar": true, "gz": true,
	"tgz": true, "bz2": true, "xz": true,
}

// Parse extracts normalized text and metadata from data. filename is used for
// its extension (case-insensitive); it does not need to exist on disk. The
// extension decides the parser for known formats, and an absent or unknown
// extension falls back to content sniffing.
//
// Metadata keys set by all formats (when available):
//
//	filename   base name of filename
//	extension  lower-case extension without the dot
//
// Format-specific metadata keys:
//
//	html            title
//	docx            title, author, subject, keywords, description, category,
//	                created, modified, last_modified_by, revision, language,
//	                identifier, paragraph_count, table_count
//	xlsx            title, author, subject, keywords, description, category,
//	                created, modified, last_modified_by, revision, language,
//	                identifier, sheet_count, sheets, row_count
//	pdf             title, author, subject, keywords, creator, producer,
//	                created, modified, page_count
//
// Errors wrap ErrUnsupported (media types, legacy Office, unknown binary),
// ErrInvalidUTF8 (txt/md/csv/json not encoded as UTF-8) or ErrMalformed
// (corrupt archive/XML/PDF). A valid file with no extractable text is not an
// error: it yields an empty Document.Text; callers decide whether to queue it
// for manual review.
func Parse(filename string, data []byte) (*Document, error) {
	ext := extensionOf(filename)
	var (
		doc *Document
		err error
	)
	switch {
	case isTextDocumentExtension(ext):
		doc, err = parseByExtension(ext, data)
	case mediaExtensionKind[ext] != "":
		return nil, unsupportedExtension(ext)
	case unsupportedExtensions[ext]:
		return nil, unsupportedExtension(ext)
	default:
		doc, err = parseByContent(data)
	}
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, fmt.Errorf("%w: parser returned no document", ErrMalformed)
	}
	if doc.Metadata == nil {
		doc.Metadata = map[string]string{}
	}
	if base := baseOf(filename); base != "" {
		doc.Metadata["filename"] = base
	}
	if ext != "" {
		doc.Metadata["extension"] = ext
	}
	return doc, nil
}

func isTextDocumentExtension(ext string) bool {
	switch ext {
	case "txt", "md", "markdown", "csv", "json", "html", "htm", "docx", "xlsx", "pdf":
		return true
	}
	return false
}

func parseByExtension(ext string, data []byte) (*Document, error) {
	switch ext {
	case "txt":
		return parsePlainText(data, MIMEText)
	case "md", "markdown":
		return parsePlainText(data, MIMEMarkdown)
	case "csv":
		return parsePlainText(data, MIMECSV)
	case "json":
		return parsePlainText(data, MIMEJSON)
	case "html", "htm":
		return parseHTML(data)
	case "docx":
		return parseDOCX(data)
	case "xlsx":
		return parseXLSX(data)
	case "pdf":
		return parsePDF(data)
	default:
		return nil, unsupportedExtension(ext)
	}
}

func parsePlainText(data []byte, mime string) (*Document, error) {
	text, err := decodeUTF8Text(data)
	if err != nil {
		return nil, err
	}
	return &Document{Text: text, MIME: mime, Metadata: map[string]string{}}, nil
}

// decodeUTF8Text validates UTF-8 text, removes a leading UTF-8 BOM and
// normalizes CRLF/CR line endings to LF.
func decodeUTF8Text(data []byte) (string, error) {
	data = bytes.TrimPrefix(data, utf8BOM)
	if !utf8.Valid(data) {
		if off := firstInvalidUTF8(data); off >= 0 {
			return "", fmt.Errorf("%w: invalid byte at offset %d", ErrInvalidUTF8, off)
		}
		return "", ErrInvalidUTF8
	}
	s := string(data)
	if strings.IndexByte(s, '\r') >= 0 {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	return s, nil
}

func firstInvalidUTF8(b []byte) int {
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size <= 1 {
			return i
		}
		i += size
	}
	return -1
}

// parseByContent handles files whose extension is missing or unrecognized.
func parseByContent(data []byte) (*Document, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty file with no recognized extension", ErrUnsupported)
	}
	contentType := http.DetectContentType(data)
	mime := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	trimmed := bytes.TrimSpace(data)
	switch {
	case mime == "application/pdf" || bytes.HasPrefix(trimmed, []byte("%PDF-")):
		return parsePDF(data)
	case bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte("PK\x05\x06")) || bytes.HasPrefix(data, []byte("PK\x07\x08")):
		return parseZipContainer(data)
	case mime == "text/html":
		return parseHTML(data)
	case isMediaMIME(mime) || mime == "application/ogg":
		return nil, unsupportedContentMIME(mime)
	case bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}):
		return nil, fmt.Errorf("%w: legacy OLE Office container; convert it to DOCX or XLSX before ingest", ErrUnsupported)
	case mime == "text/plain" || mime == "application/json" || mime == "text/xml":
		text, err := decodeUTF8Text(data)
		if err != nil {
			return nil, err
		}
		outMIME := MIMEText
		if mime == "application/json" {
			outMIME = MIMEJSON
		}
		return &Document{Text: text, MIME: outMIME, Metadata: map[string]string{}}, nil
	default:
		return nil, fmt.Errorf("%w: content %q with no recognized extension", ErrUnsupported, mime)
	}
}

// parseZipContainer inspects a ZIP container that arrived under an unknown
// extension and routes it to the DOCX or XLSX parser when its part names match.
func parseZipContainer(data []byte) (*Document, error) {
	zr, err := zipReader(data)
	if err != nil {
		return nil, fmt.Errorf("%w: reading ZIP container: %v", ErrMalformed, err)
	}
	if findZipPart(zr, "word/document.xml") != nil {
		return parseDOCX(data)
	}
	if findZipPart(zr, "xl/workbook.xml") != nil {
		return parseXLSX(data)
	}
	return nil, fmt.Errorf("%w: ZIP container is neither a DOCX nor an XLSX workbook", ErrUnsupported)
}

func isMediaMIME(mime string) bool {
	return strings.HasPrefix(mime, "image/") || strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/")
}

func unsupportedContentMIME(mime string) error {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return fmt.Errorf("%w: detected image content (%s); OCR is not supported", ErrUnsupported, mime)
	case strings.HasPrefix(mime, "audio/") || mime == "application/ogg":
		return fmt.Errorf("%w: detected audio content (%s); ASR is not supported", ErrUnsupported, mime)
	case strings.HasPrefix(mime, "video/"):
		return fmt.Errorf("%w: detected video content (%s); video analysis is not supported", ErrUnsupported, mime)
	}
	return fmt.Errorf("%w: detected unsupported content (%s)", ErrUnsupported, mime)
}

func unsupportedExtension(ext string) error {
	if kind := mediaExtensionKind[ext]; kind != "" {
		switch kind {
		case "image":
			return fmt.Errorf("%w: %q is an image; OCR is not supported", ErrUnsupported, ext)
		case "audio":
			return fmt.Errorf("%w: %q is audio; ASR is not supported", ErrUnsupported, ext)
		default:
			return fmt.Errorf("%w: %q is video; video analysis is not supported", ErrUnsupported, ext)
		}
	}
	if unsupportedExtensions[ext] {
		return fmt.Errorf("%w: %q is a legacy Office or archive format; convert it to a supported text-bearing format first", ErrUnsupported, ext)
	}
	return fmt.Errorf("%w: %q", ErrUnsupported, ext)
}

// extensionOf returns the lower-case extension of the base name, without the
// leading dot. It accepts both slash styles so paths from any platform work.
func extensionOf(filename string) string {
	base := baseOf(filename)
	i := strings.LastIndexByte(base, '.')
	if i <= 0 || i == len(base)-1 {
		return ""
	}
	return strings.ToLower(base[i+1:])
}

func baseOf(filename string) string {
	if i := strings.LastIndexAny(filename, "/\\"); i >= 0 {
		return filename[i+1:]
	}
	return filename
}
