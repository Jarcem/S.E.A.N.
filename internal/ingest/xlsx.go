package ingest

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

const (
	xlsxUnzipLimit        = 256 << 20
	xlsxUnzipXMLLimit     = 128 << 20
	xlsxSheetHeaderFormat = "[Sheet: %s]"
)

// parseXLSX reads every worksheet with excelize. Output layout:
//
//	[Sheet: <name>]
//	cellA\tcellB\tcellC
//	...
//
// Rows are separated by newlines and cells by tabs. Empty rows are skipped,
// trailing empty cells are dropped (leading empty cells stay as tabs so column
// positions remain readable), and line breaks or tabs inside a cell become a
// single space. All worksheets found in the workbook appear in workbook order.
func parseXLSX(data []byte) (*Document, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit:    xlsxUnzipLimit,
		UnzipXMLSizeLimit: xlsxUnzipXMLLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: opening XLSX workbook: %v", ErrMalformed, err)
	}
	defer f.Close()

	sheets := f.GetSheetList()
	meta := map[string]string{
		"sheet_count": strconv.Itoa(len(sheets)),
		"sheets":      strings.Join(sheets, ","),
	}
	if props, propErr := f.GetDocProps(); propErr == nil && props != nil {
		setMetaIfNonEmpty(meta, "title", props.Title)
		setMetaIfNonEmpty(meta, "subject", props.Subject)
		setMetaIfNonEmpty(meta, "author", props.Creator)
		setMetaIfNonEmpty(meta, "keywords", props.Keywords)
		setMetaIfNonEmpty(meta, "description", props.Description)
		setMetaIfNonEmpty(meta, "category", props.Category)
		setMetaIfNonEmpty(meta, "created", props.Created)
		setMetaIfNonEmpty(meta, "modified", props.Modified)
		setMetaIfNonEmpty(meta, "last_modified_by", props.LastModifiedBy)
		setMetaIfNonEmpty(meta, "revision", props.Revision)
		setMetaIfNonEmpty(meta, "language", props.Language)
		setMetaIfNonEmpty(meta, "identifier", props.Identifier)
		setMetaIfNonEmpty(meta, "content_status", props.ContentStatus)
		setMetaIfNonEmpty(meta, "version", props.Version)
	}

	var b strings.Builder
	rowCount := 0
	for i, sheet := range sheets {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, xlsxSheetHeaderFormat, sheet)
		b.WriteByte('\n')
		if err := appendXLSXSheet(&b, f, sheet, &rowCount); err != nil {
			return nil, err
		}
	}
	meta["row_count"] = strconv.Itoa(rowCount)
	text := strings.TrimRight(b.String(), "\n")
	return &Document{Text: text, MIME: MIMEXLSX, Metadata: meta}, nil
}

func appendXLSXSheet(b *strings.Builder, f *excelize.File, sheet string, rowCount *int) error {
	rows, err := f.Rows(sheet)
	if err != nil {
		if isSkippableSheetError(err) {
			return nil
		}
		return fmt.Errorf("%w: reading sheet %q: %v", ErrMalformed, sheet, err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = rows.Close()
		}
	}()
	for rows.Next() {
		cols, err := rows.Columns()
		if err != nil {
			return fmt.Errorf("%w: reading a row of sheet %q: %v", ErrMalformed, sheet, err)
		}
		line := formatSpreadsheetRow(cols)
		if line == "" {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		*rowCount++
	}
	if err := rows.Error(); err != nil {
		return fmt.Errorf("%w: reading sheet %q: %v", ErrMalformed, sheet, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("%w: closing sheet %q: %v", ErrMalformed, sheet, err)
	}
	closed = true
	return nil
}

// isSkippableSheetError recognises chart/dialog/macro sheets, which have no
// cell grid, reported by excelize without an exported sentinel error type.
func isSkippableSheetError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.HasSuffix(msg, " is not a worksheet") || strings.Contains(msg, "does not exist")
}

func formatSpreadsheetRow(cols []string) string {
	end := len(cols)
	for end > 0 && strings.TrimSpace(cols[end-1]) == "" {
		end--
	}
	if end == 0 {
		return ""
	}
	cells := make([]string, end)
	for i := 0; i < end; i++ {
		cells[i] = sanitizeSpreadsheetCell(cols[i])
	}
	return strings.Join(cells, "\t")
}

// sanitizeSpreadsheetCell keeps a cell on one line so a row always maps to one
// tab-separated text line.
func sanitizeSpreadsheetCell(s string) string {
	if s == "" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		case 0:
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func setMetaIfNonEmpty(meta map[string]string, key, value string) {
	if v := strings.TrimSpace(value); v != "" {
		meta[key] = v
	}
}
