package ingest

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	docxDocumentPart = "word/document.xml"
	docxCorePart     = "docProps/core.xml"
)

// parseDOCX extracts paragraphs and table cells from word/document.xml. Header,
// footer and footnote parts are intentionally not included in this MVP text
// view; comments, field instructions and deleted text are skipped as well.
func parseDOCX(data []byte) (*Document, error) {
	zr, err := zipReader(data)
	if err != nil {
		return nil, fmt.Errorf("%w: opening DOCX container: %v", ErrMalformed, err)
	}
	docPart := findZipPart(zr, docxDocumentPart)
	if docPart == nil {
		return nil, fmt.Errorf("%w: DOCX has no %s part", ErrMalformed, docxDocumentPart)
	}
	xmlData, err := readZipPart(docPart, maxZipPartBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: reading %s: %v", ErrMalformed, docxDocumentPart, err)
	}
	text, stats, err := extractWordText(xmlData)
	if err != nil {
		return nil, fmt.Errorf("%w: parsing %s: %v", ErrMalformed, docxDocumentPart, err)
	}
	meta := map[string]string{
		"paragraph_count": strconv.Itoa(stats.paragraphs),
		"table_count":     strconv.Itoa(stats.tables),
	}
	if corePart := findZipPart(zr, docxCorePart); corePart != nil {
		if coreData, err := readZipPart(corePart, maxZipPartBytes); err == nil {
			for k, v := range parseCoreProperties(coreData) {
				meta[k] = v
			}
		}
	}
	return &Document{Text: text, MIME: MIMEDOCX, Metadata: meta}, nil
}

type wordStats struct {
	paragraphs int
	tables     int
}

// extractWordText walks WordprocessingML tokens rather than unmarshalling the
// whole document into structs, so unexpected elements are harmless. Namespace
// prefixes are ignored (only the local name matters).
//
// Markers: a paragraph ends with a newline (or a space when it sits inside a
// table cell), w:tab becomes a tab outside tables, w:br/w:cr become newlines,
// a cell ends with a tab and a row ends with a newline. normalizeExtractedText
// then trims the marker whitespace into clean tab-separated table rows.
func extractWordText(xmlData []byte) (string, wordStats, error) {
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(xmlData, utf8BOM)))
	var b strings.Builder
	var stats wordStats
	cellDepth := 0
	inText := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", stats, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				if cellDepth > 0 {
					b.WriteByte(' ')
				} else {
					b.WriteByte('\t')
				}
			case "br", "cr":
				if cellDepth > 0 {
					b.WriteByte(' ')
				} else {
					b.WriteByte('\n')
				}
			case "tbl":
				stats.tables++
			case "tc":
				cellDepth++
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				stats.paragraphs++
				if cellDepth > 0 {
					b.WriteByte(' ')
				} else {
					b.WriteByte('\n')
				}
			case "tc":
				if cellDepth > 0 {
					cellDepth--
				}
				b.WriteByte('\t')
			case "tr":
				if cellDepth == 0 {
					b.WriteByte('\n')
				}
			case "tbl":
				if cellDepth == 0 {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
	return normalizeExtractedText(b.String()), stats, nil
}

// parseCoreProperties reads the optional docProps/core.xml metadata. It is
// best effort: a missing or broken part never fails document parsing.
func parseCoreProperties(data []byte) map[string]string {
	out := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, utf8BOM)))
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		key := corePropertyKey(se.Name.Local)
		if key == "" {
			continue
		}
		var value string
		if err := dec.DecodeElement(&value, &se); err != nil {
			return out
		}
		if v := strings.TrimSpace(value); v != "" {
			out[key] = v
		}
	}
}

func corePropertyKey(local string) string {
	switch strings.ToLower(local) {
	case "title":
		return "title"
	case "subject":
		return "subject"
	case "creator":
		return "author"
	case "keywords":
		return "keywords"
	case "description":
		return "description"
	case "lastmodifiedby":
		return "last_modified_by"
	case "created":
		return "created"
	case "modified":
		return "modified"
	case "category":
		return "category"
	case "revision":
		return "revision"
	case "language":
		return "language"
	case "identifier":
		return "identifier"
	}
	return ""
}
