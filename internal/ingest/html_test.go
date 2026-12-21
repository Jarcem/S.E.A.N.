package ingest

import (
	"strings"
	"testing"
	"unicode/utf8"
)

const htmlMainFixture = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>SEAN &amp; Docs</title>
  <style>p { color: red; }</style>
  <script>var leaked = "no";</script>
</head>
<body>
  <h1>Hello &amp; Welcome</h1>
  <p>First <b>bold</b> paragraph with &lt;tags&gt; and &#x4E2D;&#25991;. <a href="https://example.com/secret">link</a></p>
  <ul>
    <li>One</li>
    <li>Two</li>
  </ul>
  <table>
    <thead><tr><th>Name</th><th>Value</th></tr></thead>
    <tbody><tr><td>A &amp; B</td><td>1</td></tr><tr><td>C</td><td>2</td></tr></tbody>
  </table>
  <p>Inline <em>emphasis</em> and <code>code()</code> text.</p>
  <script>alert("not text")</script>
  <noscript>Enable JS</noscript>
  <p>Line one<br>Line two</p>
</body>
</html>`

func TestParseHTMLExtractsTextAndTitle(t *testing.T) {
	data := tempBytes(t, "page.html", []byte(htmlMainFixture))
	doc, err := Parse("page.html", data)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.MIME != MIMEHTML {
		t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEHTML)
	}
	if doc.PageCount != 0 {
		t.Fatalf("PageCount = %d, want 0", doc.PageCount)
	}
	if got := doc.Metadata["title"]; got != "SEAN & Docs" {
		t.Fatalf("Metadata[title] = %q, want %q", got, "SEAN & Docs")
	}
	if !utf8.ValidString(doc.Text) {
		t.Fatal("Text is not valid UTF-8")
	}
	wantText := strings.Join([]string{
		"SEAN & Docs",
		"",
		"Hello & Welcome",
		"",
		"First bold paragraph with <tags> and 中文. link",
		"",
		"One",
		"",
		"Two",
		"",
		"Name\tValue",
		"A & B\t1",
		"C\t2",
		"",
		"Inline emphasis and code() text.",
		"",
		"Line one",
		"Line two",
	}, "\n")
	if doc.Text != wantText {
		t.Fatalf("Text mismatch\n got:\n%s\nwant:\n%s", doc.Text, wantText)
	}
	for _, excluded := range []string{
		"color: red", "leaked", "alert", "not text", "Enable JS",
		"https://example.com/secret", "<h1>", "<p>", "<b>", "<td>",
	} {
		if strings.Contains(doc.Text, excluded) {
			t.Fatalf("Text must not contain %q:\n%s", excluded, doc.Text)
		}
	}
}

func TestParseHTMLCollapsesWhitespaceAndSeparatesBlocks(t *testing.T) {
	src := `<div>one</div><div>two</div><p>Hello    <b>wide</b>   world</p><p>  spaced   out  </p>`
	doc, err := Parse("layout.html", []byte(src))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	want := "one\n\ntwo\n\nHello wide world\n\nspaced out"
	if doc.Text != want {
		t.Fatalf("Text = %q, want %q", doc.Text, want)
	}
	if strings.Contains(doc.Text, "  ") {
		t.Fatalf("Text contains double spaces: %q", doc.Text)
	}
}

func TestParseHTMLMalformedMarkupIsTolerated(t *testing.T) {
	src := `<p>Unclosed <b>bold <i>and italic<p>Second &amp; final`
	doc, err := Parse("broken.html", []byte(src))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	for _, want := range []string{"Unclosed bold and italic", "Second & final"} {
		if !strings.Contains(doc.Text, want) {
			t.Fatalf("Text %q does not contain %q", doc.Text, want)
		}
	}
	if strings.ContainsAny(doc.Text, "<>") {
		t.Fatalf("Text still contains markup characters: %q", doc.Text)
	}
}

func TestParseHTMLWithoutDocumentStructure(t *testing.T) {
	doc, err := Parse("fragment.htm", []byte("Plain <em>html</em> text &amp; more."))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "Plain html text & more." {
		t.Fatalf("Text = %q", doc.Text)
	}
	if doc.MIME != MIMEHTML {
		t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEHTML)
	}
	if _, ok := doc.Metadata["title"]; ok {
		t.Fatalf("unexpected title metadata: %v", doc.Metadata)
	}
	if doc.Metadata["filename"] != "fragment.htm" {
		t.Fatalf("Metadata[filename] = %q", doc.Metadata["filename"])
	}
}

func TestParseHTMLTitleCollapsesWhitespaceAndDecodesEntities(t *testing.T) {
	// <title> is RCDATA: markup-looking text inside it is literal text, not
	// child elements (as in a browser tab title). Whitespace is collapsed and
	// character references are decoded.
	src := "<html><head><title>  My\n\tTitle &amp; More  </title></head><body><p>Body text</p></body></html>"
	doc, err := Parse("title.html", []byte(src))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Metadata["title"] != "My Title & More" {
		t.Fatalf("Metadata[title] = %q, want %q", doc.Metadata["title"], "My Title & More")
	}
	if doc.Text != "My Title & More\n\nBody text" {
		t.Fatalf("Text = %q", doc.Text)
	}
}

func TestParseHTMLTitleOnly(t *testing.T) {
	doc, err := Parse("title-only.html", []byte(`<html><head><title>Solo Title</title></head><body></body></html>`))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "Solo Title" {
		t.Fatalf("Text = %q, want Solo Title", doc.Text)
	}
	if doc.Metadata["title"] != "Solo Title" {
		t.Fatalf("Metadata[title] = %q", doc.Metadata["title"])
	}
}

func TestParseHTMLScriptStyleCaseAndComments(t *testing.T) {
	src := `<html><body><SCRIPT>bad()</SCRIPT><STYLE>.x{color:red}</STYLE><!-- hidden comment --><p>Good <img alt="secret alt" src="pic.png"> text</p></body></html>`
	doc, err := Parse("script.html", []byte(src))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "Good text" {
		t.Fatalf("Text = %q, want %q", doc.Text, "Good text")
	}
	for _, excluded := range []string{"bad()", "color:red", "hidden comment", "secret alt", "pic.png"} {
		if strings.Contains(doc.Text, excluded) {
			t.Fatalf("Text must not contain %q: %q", excluded, doc.Text)
		}
	}
}

func TestParseHTMLTableWithEmptyLeadingCell(t *testing.T) {
	src := `<table><tr><td></td><td>B</td></tr><tr><td>C</td><td>D</td></tr></table>`
	doc, err := Parse("table.html", []byte(src))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	want := "\tB\nC\tD"
	if doc.Text != want {
		t.Fatalf("Text = %q, want %q", doc.Text, want)
	}
}

func TestParseHTMLInvalidUTF8IsReplaced(t *testing.T) {
	data := []byte("<p>bad \xff\xfe byte</p>")
	doc, err := Parse("legacy.html", data)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if !utf8.ValidString(doc.Text) {
		t.Fatalf("Text is not valid UTF-8: %q", doc.Text)
	}
	if !strings.Contains(doc.Text, "byte") || !strings.Contains(doc.Text, "bad") {
		t.Fatalf("Text lost content: %q", doc.Text)
	}
}

func TestParseHTMLEmpty(t *testing.T) {
	doc, err := Parse("empty.html", nil)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "" {
		t.Fatalf("Text = %q, want empty", doc.Text)
	}
	if doc.MIME != MIMEHTML {
		t.Fatalf("MIME = %q", doc.MIME)
	}
	if doc.Metadata == nil {
		t.Fatal("Metadata is nil")
	}
}

func TestParseHTMLNestedInlineSpacing(t *testing.T) {
	doc, err := Parse("inline.html", []byte(`<p><b>Hello</b><i>World</i> <u>again</u>.</p>`))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "HelloWorld again." {
		t.Fatalf("Text = %q, want %q", doc.Text, "HelloWorld again.")
	}
}
