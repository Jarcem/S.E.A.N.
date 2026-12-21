package ingest

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParsePlainTextFormats(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		content  string
		wantText string
		wantMIME string
	}{
		{"txt with BOM and CRLF", "notes.TXT", "\xEF\xBB\xBFhello\r\nworld\r\n", "hello\nworld\n", MIMEText},
		{"txt with bare CR", "old.txt", "a\rb\rc", "a\nb\nc", MIMEText},
		{"md", "README.md", "# 标题\n\n正文\n", "# 标题\n\n正文\n", MIMEMarkdown},
		{"markdown", "guide.markdown", "* item\n", "* item\n", MIMEMarkdown},
		{"csv verbatim", "data.csv", "name,score\nAlice,42\n", "name,score\nAlice,42\n", MIMECSV},
		{"json verbatim", "config.json", `{"name":"sean","n":1}`, `{"name":"sean","n":1}`, MIMEJSON},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data := tempBytes(t, tc.filename, []byte(tc.content))
			doc, err := Parse(tc.filename, data)
			if err != nil {
				t.Fatalf("Parse(%q) error: %v", tc.filename, err)
			}
			if doc.Text != tc.wantText {
				t.Fatalf("Text = %q, want %q", doc.Text, tc.wantText)
			}
			if doc.MIME != tc.wantMIME {
				t.Fatalf("MIME = %q, want %q", doc.MIME, tc.wantMIME)
			}
			if doc.PageCount != 0 {
				t.Fatalf("PageCount = %d, want 0", doc.PageCount)
			}
			if doc.Metadata == nil {
				t.Fatal("Metadata is nil")
			}
			if doc.Metadata["filename"] != tc.filename {
				t.Fatalf("Metadata[filename] = %q, want %q", doc.Metadata["filename"], tc.filename)
			}
			if doc.Metadata["extension"] != extensionOf(tc.filename) {
				t.Fatalf("Metadata[extension] = %q", doc.Metadata["extension"])
			}
			if !utf8.ValidString(doc.Text) {
				t.Fatal("Text is not valid UTF-8")
			}
		})
	}
}

func TestParseEmptyTextFileIsNotAnError(t *testing.T) {
	for _, name := range []string{"empty.txt", "empty.md", "empty.csv", "empty.json"} {
		doc, err := Parse(name, nil)
		if err != nil {
			t.Fatalf("Parse(%q, nil) error: %v", name, err)
		}
		if doc.Text != "" {
			t.Fatalf("Parse(%q, nil).Text = %q, want empty", name, doc.Text)
		}
		if doc.Metadata == nil {
			t.Fatalf("Parse(%q, nil).Metadata is nil", name)
		}
	}
}

func TestParseInvalidUTF8Text(t *testing.T) {
	bad := []byte{'a', 0xff, 'b'}
	for _, name := range []string{"bad.txt", "bad.md", "bad.csv", "bad.json"} {
		doc, err := Parse(name, bad)
		if err == nil {
			t.Fatalf("Parse(%q) succeeded with invalid UTF-8: %+v", name, doc)
		}
		if doc != nil {
			t.Fatalf("Parse(%q) returned a document alongside an error", name)
		}
		if !errors.Is(err, ErrInvalidUTF8) {
			t.Fatalf("Parse(%q) error = %v, want ErrInvalidUTF8", name, err)
		}
		if !strings.Contains(err.Error(), "offset 1") {
			t.Fatalf("Parse(%q) error should point at the invalid byte: %v", name, err)
		}
	}
}

func TestParseUnsupportedMediaAndLegacyFormats(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 16)...)
	tests := []struct {
		name       string
		filename   string
		data       []byte
		wantPhrase string
	}{
		{"png", "scan.png", png, "OCR"},
		{"jpeg", "photo.JPG", []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}, "OCR"},
		{"tiff", "scan.tiff", []byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}, "OCR"},
		{"mp3", "voice.mp3", []byte("ID3\x04\x00\x00\x00\x00\x00\x00"), "ASR"},
		{"m4a", "voice.m4a", []byte("\x00\x00\x00\x18ftypM4A "), "ASR"},
		{"mp4", "clip.mp4", []byte("\x00\x00\x00\x18ftypmp42"), "video"},
		{"legacy doc", "report.doc", []byte("not really a doc"), "legacy"},
		{"legacy xls", "sheet.xls", []byte("not really a sheet"), "legacy"},
		{"zip archive", "bundle.zip", []byte("PK\x03\x04junk"), "legacy"},
		{"unknown extension with image bytes", "upload.bin", png, "OCR"},
		{"extensionless png", "upload", png, "OCR"},
		{"extensionless wav", "recording", wav, "ASR"},
		{"unknown binary", "payload.xyz", []byte{0x00, 0x01, 0x02, 0x03, 0xff, 0xfe}, "unsupported"},
		{"empty unknown file", "payload.xyz", nil, "unsupported"},
		{"OLE container without extension", "legacyfile", []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1, 0, 0}, "OLE"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse(tc.filename, tc.data)
			if err == nil {
				t.Fatalf("Parse(%q) succeeded unexpectedly: %+v", tc.filename, doc)
			}
			if doc != nil {
				t.Fatalf("Parse(%q) returned a document alongside an error", tc.filename)
			}
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("Parse(%q) error = %v, want ErrUnsupported", tc.filename, err)
			}
			if !strings.Contains(err.Error(), tc.wantPhrase) {
				t.Fatalf("Parse(%q) error = %v, want phrase %q", tc.filename, err, tc.wantPhrase)
			}
		})
	}
}

func TestParseSniffsUnknownExtensions(t *testing.T) {
	t.Run("plain text", func(t *testing.T) {
		doc, err := Parse("notes.unknown", []byte("plain text body\n"))
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if doc.MIME != MIMEText {
			t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEText)
		}
		if doc.Text != "plain text body\n" {
			t.Fatalf("Text = %q", doc.Text)
		}
		if doc.Metadata["extension"] != "unknown" {
			t.Fatalf("Metadata[extension] = %q", doc.Metadata["extension"])
		}
	})

	t.Run("html", func(t *testing.T) {
		doc, err := Parse("page.data", []byte("<html><body><p>Hello <b>sniffed</b></p></body></html>"))
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if doc.MIME != MIMEHTML {
			t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEHTML)
		}
		if !strings.Contains(doc.Text, "Hello sniffed") || strings.Contains(doc.Text, "<b>") {
			t.Fatalf("unexpected HTML text: %q", doc.Text)
		}
	})

	t.Run("docx", func(t *testing.T) {
		raw := buildDOCXBytes(t, simpleWordXML("Sniffed DOCX"), "")
		doc, err := Parse("payload.bin", raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if doc.MIME != MIMEDOCX {
			t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEDOCX)
		}
		if doc.Text != "Sniffed DOCX" {
			t.Fatalf("Text = %q", doc.Text)
		}
	})

	t.Run("xlsx", func(t *testing.T) {
		raw := buildXLSXBytes(t, func(f xlsxFixture) {
			f.set("Sheet1", "A1", "sniffed cell")
		})
		doc, err := Parse("payload.bin", raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if doc.MIME != MIMEXLSX {
			t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEXLSX)
		}
		if !strings.Contains(doc.Text, "sniffed cell") {
			t.Fatalf("Text = %q", doc.Text)
		}
	})

	t.Run("pdf", func(t *testing.T) {
		raw := buildTestPDF(t, []string{"Sniffed PDF page"}, "")
		doc, err := Parse("payload.bin", raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if doc.MIME != MIMEPDF || doc.PageCount != 1 {
			t.Fatalf("MIME=%q PageCount=%d, want PDF with 1 page", doc.MIME, doc.PageCount)
		}
		if !strings.Contains(doc.Text, "Sniffed PDF page") {
			t.Fatalf("Text = %q", doc.Text)
		}
	})

	t.Run("zip container that is neither docx nor xlsx", func(t *testing.T) {
		raw := buildZipBytes(t, []zipEntry{{"hello.txt", "hi"}})
		_, err := Parse("payload.bin", raw)
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("error = %v, want ErrUnsupported", err)
		}
	})
}

func TestExtensionOf(t *testing.T) {
	tests := []struct{ filename, want string }{
		{"notes.txt", "txt"},
		{"archive.tar.GZ", "gz"},
		{".bashrc", ""},
		{"file.", ""},
		{"noext", ""},
		{"", ""},
		{`C:\dir.with.dot\file.TXT`, "txt"},
		{"/a/b/c.MD", "md"},
		{`C:\dir.with.dot\file`, ""},
	}
	for _, tc := range tests {
		if got := extensionOf(tc.filename); got != tc.want {
			t.Errorf("extensionOf(%q) = %q, want %q", tc.filename, got, tc.want)
		}
	}
}

func TestParseUsesBaseNameInMetadata(t *testing.T) {
	doc, err := Parse(`C:\uploads\2026\notes.txt`, []byte("hello"))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Metadata["filename"] != "notes.txt" {
		t.Fatalf("Metadata[filename] = %q, want notes.txt", doc.Metadata["filename"])
	}
	if doc.Metadata["extension"] != "txt" {
		t.Fatalf("Metadata[extension] = %q, want txt", doc.Metadata["extension"])
	}
}
