package ingest

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

const docxMainXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>Hello DOCX</w:t></w:r></w:p>
    <w:p><w:r><w:t xml:space="preserve">中文段落</w:t></w:r><w:r><w:tab/><w:t>tabbed</w:t></w:r></w:p>
    <w:p><w:r><w:t>A &amp; B &lt; C</w:t></w:r></w:p>
    <w:tbl>
      <w:tr>
        <w:tc><w:p><w:r><w:t>Cell A1</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>Cell B1</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:p><w:r><w:t>Cell A2 line 1</w:t></w:r></w:p><w:p><w:r><w:t>line 2</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>Cell B2</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:p><w:r><w:t>Cell A3</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>Cell B3</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
    <w:p><w:r><w:t>After table</w:t></w:r></w:p>
    <w:p><w:r><w:instrText>HYPERLINK "https://example.com"</w:instrText></w:r><w:r><w:t>Visible link text</w:t></w:r></w:p>
    <w:p><w:r><w:t>Line one</w:t><w:br/><w:t>Line two</w:t></w:r></w:p>
    <w:p><w:r><w:delText>Deleted text</w:delText></w:r><w:r><w:t>Kept text</w:t></w:r></w:p>
    <w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>
  </w:body>
</w:document>`

const docxCoreXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:dcmitype="http://purl.org/dc/dcmitype/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <dc:title>SEAN DOCX Title</dc:title>
  <dc:subject>Ingestion</dc:subject>
  <dc:creator>Alice</dc:creator>
  <cp:keywords>sean, docx</cp:keywords>
  <dc:description>Core props</dc:description>
  <cp:lastModifiedBy>Bob</cp:lastModifiedBy>
  <cp:revision>3</cp:revision>
  <cp:category>Specs</cp:category>
  <cp:language>zh-CN</cp:language>
  <dcterms:created xsi:type="dcterms:W3CDTF">2026-01-02T03:04:05Z</dcterms:created>
  <dcterms:modified xsi:type="dcterms:W3CDTF">2026-02-03T04:05:06Z</dcterms:modified>
</cp:coreProperties>`

func xmlEscape(s string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		"\"", "&quot;",
		"'", "&apos;",
	).Replace(s)
}

func simpleWordXML(text string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:body><w:p><w:r><w:t>` + xmlEscape(text) + `</w:t></w:r></w:p></w:body></w:document>`
}

// buildDOCXBytes assembles a minimal but realistic OOXML package. The styles
// part comes first so tests also prove the parser finds document.xml by name
// rather than by position.
func buildDOCXBytes(t *testing.T, documentXML, coreXML string) []byte {
	t.Helper()
	entries := []zipEntry{
		{"[Content_Types].xml", `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`},
		{"_rels/.rels", `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`},
		{"word/styles.xml", `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"/>`},
		{"word/document.xml", documentXML},
	}
	if coreXML != "" {
		entries = append(entries, zipEntry{"docProps/core.xml", coreXML})
	}
	return buildZipBytes(t, entries)
}

func TestParseDOCXExtractsParagraphsAndTables(t *testing.T) {
	data := tempBytes(t, "report.docx", buildDOCXBytes(t, docxMainXML, docxCoreXML))
	doc, err := Parse("report.docx", data)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.MIME != MIMEDOCX {
		t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEDOCX)
	}
	if doc.PageCount != 0 {
		t.Fatalf("PageCount = %d, want 0", doc.PageCount)
	}
	if !utf8.ValidString(doc.Text) {
		t.Fatal("Text is not valid UTF-8")
	}

	wantText := strings.Join([]string{
		"Hello DOCX",
		"中文段落\ttabbed",
		"A & B < C",
		"Cell A1\tCell B1",
		"Cell A2 line 1 line 2\tCell B2",
		"Cell A3\tCell B3",
		"",
		"After table",
		"Visible link text",
		"Line one",
		"Line two",
		"Kept text",
	}, "\n")
	if doc.Text != wantText {
		t.Fatalf("Text mismatch\n got:\n%s\nwant:\n%s", doc.Text, wantText)
	}
	for _, excluded := range []string{"HYPERLINK", "example.com", "Deleted text", "<w:t", "pgSz"} {
		if strings.Contains(doc.Text, excluded) {
			t.Fatalf("Text must not contain %q:\n%s", excluded, doc.Text)
		}
	}
	if got := doc.Metadata["paragraph_count"]; got != "14" {
		t.Fatalf("Metadata[paragraph_count] = %q, want 14", got)
	}
	if got := doc.Metadata["table_count"]; got != "1" {
		t.Fatalf("Metadata[table_count] = %q, want 1", got)
	}

	wantMeta := map[string]string{
		"title":            "SEAN DOCX Title",
		"subject":          "Ingestion",
		"author":           "Alice",
		"keywords":         "sean, docx",
		"description":      "Core props",
		"last_modified_by": "Bob",
		"revision":         "3",
		"category":         "Specs",
		"language":         "zh-CN",
		"created":          "2026-01-02T03:04:05Z",
		"modified":         "2026-02-03T04:05:06Z",
		"filename":         "report.docx",
		"extension":        "docx",
	}
	for key, want := range wantMeta {
		if got := doc.Metadata[key]; got != want {
			t.Errorf("Metadata[%q] = %q, want %q", key, got, want)
		}
	}
}

func TestParseDOCXWithoutCoreProps(t *testing.T) {
	raw := buildDOCXBytes(t, simpleWordXML("Only body text"), "")
	doc, err := Parse("plain.docx", raw)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "Only body text" {
		t.Fatalf("Text = %q", doc.Text)
	}
	for _, key := range []string{"title", "author", "created"} {
		if _, ok := doc.Metadata[key]; ok {
			t.Errorf("Metadata unexpectedly has %q: %v", key, doc.Metadata)
		}
	}
	if doc.Metadata["filename"] != "plain.docx" {
		t.Fatalf("Metadata[filename] = %q", doc.Metadata["filename"])
	}
}

func TestParseDOCXIgnoresPrefixAndLeadingDotSlashPartName(t *testing.T) {
	documentXML := "\xEF\xBB\xBF" + `<?xml version="1.0" encoding="UTF-8"?>` +
		`<ns0:document xmlns:ns0="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<ns0:body><ns0:p><ns0:r><ns0:t>Prefixed text</ns0:t></ns0:r></ns0:p></ns0:body></ns0:document>`
	raw := buildZipBytes(t, []zipEntry{{name: "./word/document.xml", body: documentXML}})
	doc, err := Parse("prefixed.docx", raw)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "Prefixed text" {
		t.Fatalf("Text = %q, want Prefixed text", doc.Text)
	}
}

func TestParseDOCXEmptyBody(t *testing.T) {
	xml := `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body></w:body></w:document>`
	doc, err := Parse("empty.docx", buildDOCXBytes(t, xml, ""))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "" {
		t.Fatalf("Text = %q, want empty", doc.Text)
	}
	if doc.Metadata["paragraph_count"] != "0" || doc.Metadata["table_count"] != "0" {
		t.Fatalf("unexpected counts: %v", doc.Metadata)
	}
}

func TestParseDOCXMalformed(t *testing.T) {
	validXML := simpleWordXML("ok")
	tests := []struct {
		name     string
		data     []byte
		contains string
	}{
		{"not a zip", []byte("this is not a zip archive"), "DOCX"},
		{"missing document part", buildZipBytes(t, []zipEntry{{"word/styles.xml", "<styles/>"}}), docxDocumentPart},
		{"broken xml", buildZipBytes(t, []zipEntry{{"word/document.xml", "<w:document><w:body><w:p>"}}), docxDocumentPart},
		{"truncated archive", buildDOCXBytes(t, validXML, "")[:40], "DOCX"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse("broken.docx", tc.data)
			if err == nil {
				t.Fatalf("Parse succeeded unexpectedly: %+v", doc)
			}
			if doc != nil {
				t.Fatal("document returned alongside error")
			}
			if !errors.Is(err, ErrMalformed) {
				t.Fatalf("error = %v, want ErrMalformed", err)
			}
			if !strings.Contains(err.Error(), tc.contains) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.contains)
			}
		})
	}
}
