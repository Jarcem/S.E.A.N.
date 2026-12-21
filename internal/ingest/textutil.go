package ingest

import "strings"

// normalizeExtractedText cleans marker-based text produced by the structured
// extractors: CRLF/CR become LF, spaces and tabs at line edges are removed,
// runs of blank lines collapse to a single blank line and leading/trailing
// blank lines disappear. Internal whitespace is preserved.
//
// Tab characters are structural in extracted tables: a row is cells joined by
// tabs. Spaces around those tabs are trimmed (a cell paragraph marker otherwise
// leaves a space before the tab), and leading tabs are kept so empty leading
// cells still hold their column position.
func normalizeExtractedText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blankPending := false
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		line = strings.TrimLeft(line, " ")
		if strings.ContainsRune(line, '\t') {
			fields := strings.Split(line, "\t")
			for i := range fields {
				fields[i] = strings.Trim(fields[i], " ")
			}
			line = strings.TrimRight(strings.Join(fields, "\t"), "\t")
		}
		if line == "" {
			if len(out) > 0 {
				blankPending = true
			}
			continue
		}
		if blankPending {
			out = append(out, "")
			blankPending = false
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
