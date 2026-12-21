package ingest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// xlsxFixture gives tests a tiny helper around an excelize workbook. Fixtures
// are built with excelize itself and saved to a temp file before being read
// back, so they have real workbook structure rather than hand-written XML.
type xlsxFixture struct {
	t *testing.T
	f *excelize.File
}

func (x xlsxFixture) set(sheet, cell string, value any) {
	x.t.Helper()
	if err := x.f.SetCellValue(sheet, cell, value); err != nil {
		x.t.Fatalf("SetCellValue(%s, %s): %v", sheet, cell, err)
	}
}

func (x xlsxFixture) newSheet(name string) {
	x.t.Helper()
	if _, err := x.f.NewSheet(name); err != nil {
		x.t.Fatalf("NewSheet(%q): %v", name, err)
	}
}

func buildXLSXBytes(t *testing.T, populate func(x xlsxFixture)) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() {
		if err := f.Close(); err != nil {
			t.Errorf("close fixture workbook: %v", err)
		}
	}()
	if populate != nil {
		populate(xlsxFixture{t: t, f: f})
	}
	path := filepath.Join(t.TempDir(), "fixture.xlsx")
	if err := f.SaveAs(path); err != nil {
		t.Fatalf("SaveAs fixture: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

func TestParseXLSXReadsAllSheets(t *testing.T) {
	raw := buildXLSXBytes(t, func(x xlsxFixture) {
		x.set("Sheet1", "A1", "Name")
		x.set("Sheet1", "B1", "Score")
		x.set("Sheet1", "A2", "Alice")
		x.set("Sheet1", "B2", 42)
		x.set("Sheet1", "A3", "Bob")
		x.set("Sheet1", "B3", 7.5)
		x.set("Sheet1", "A4", "中文")
		x.set("Sheet1", "A6", "after gap")

		x.newSheet("Sales 2026")
		x.set("Sales 2026", "A1", "Region")
		x.set("Sales 2026", "B1", "Q1")
		x.set("Sales 2026", "A2", "East")
		x.set("Sales 2026", "B2", "100")
		x.set("Sales 2026", "C3", "only C")
		x.set("Sales 2026", "A4", "multi\nline")
		x.set("Sales 2026", "B4", "with\ttab")
	})
	data := tempBytes(t, "report.XLSX", raw)
	doc, err := Parse("report.XLSX", data)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.MIME != MIMEXLSX {
		t.Fatalf("MIME = %q, want %q", doc.MIME, MIMEXLSX)
	}
	if doc.PageCount != 0 {
		t.Fatalf("PageCount = %d, want 0", doc.PageCount)
	}

	wantText := strings.Join([]string{
		"[Sheet: Sheet1]",
		"Name\tScore",
		"Alice\t42",
		"Bob\t7.5",
		"中文",
		"after gap",
		"",
		"[Sheet: Sales 2026]",
		"Region\tQ1",
		"East\t100",
		"\t\tonly C",
		"multi line\twith tab",
	}, "\n")
	if doc.Text != wantText {
		t.Fatalf("Text mismatch\n got:\n%s\nwant:\n%s", doc.Text, wantText)
	}
	if strings.HasSuffix(doc.Text, "\n") {
		t.Fatalf("Text should not have a trailing newline: %q", doc.Text)
	}

	wantMeta := map[string]string{
		"sheet_count": "2",
		"sheets":      "Sheet1,Sales 2026",
		"row_count":   "9",
		"filename":    "report.XLSX",
		"extension":   "xlsx",
	}
	for key, want := range wantMeta {
		if got := doc.Metadata[key]; got != want {
			t.Errorf("Metadata[%q] = %q, want %q", key, got, want)
		}
	}
}

func TestParseXLSXEmptyWorkbook(t *testing.T) {
	doc, err := Parse("empty.xlsx", buildXLSXBytes(t, nil))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if doc.Text != "[Sheet: Sheet1]" {
		t.Fatalf("Text = %q, want the default sheet header", doc.Text)
	}
	if doc.Metadata["sheet_count"] != "1" || doc.Metadata["row_count"] != "0" {
		t.Fatalf("unexpected metadata: %v", doc.Metadata)
	}
}

func TestParseXLSXMalformed(t *testing.T) {
	valid := buildXLSXBytes(t, func(x xlsxFixture) { x.set("Sheet1", "A1", "ok") })
	tests := []struct {
		name string
		data []byte
	}{
		{"not a zip", []byte("not an xlsx workbook")},
		{"zip without workbook", buildZipBytes(t, []zipEntry{{"hello.txt", "hi"}})},
		{"truncated xlsx", valid[:len(valid)/3]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse("broken.xlsx", tc.data)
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
