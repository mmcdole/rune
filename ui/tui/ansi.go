package tui

import (
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// tabStop is the classic terminal tab width.
const tabStop = 8

// colRange is a half-open range of visible columns within a row.
type colRange struct {
	start, end int
}

// splitLines splits text into lines, treating lone CR and CRLF as
// line breaks.
func splitLines(s string) []string {
	if !strings.ContainsAny(s, "\r\n") {
		return []string{s}
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Split(s, "\n")
}

// expandTabs replaces each tab with spaces up to the next 8-column tab
// stop, measured in visible cells (ANSI sequences are zero-width). A raw
// \t must never reach the renderer: bubbletea rerenders only rows that
// changed, and a tab makes the terminal skip cells without erasing them,
// resurrecting content from the previous frame as ghost columns.
func expandTabs(line string) string {
	if !strings.Contains(line, "\t") {
		return line
	}
	var b strings.Builder
	col := 0
	for {
		i := strings.IndexByte(line, '\t')
		if i < 0 {
			b.WriteString(line)
			return b.String()
		}
		seg := line[:i]
		b.WriteString(seg)
		col += ansi.StringWidth(seg)
		pad := tabStop - col%tabStop
		b.WriteString(strings.Repeat(" ", pad))
		col += pad
		line = line[i+1:]
	}
}

// wrapLine soft-wraps one line into rows of at most width columns,
// returning at least one row. ANSI codes and wide runes are handled, and
// each continuation row starts with the SGR state in effect at its break,
// so it styles correctly even when drawn first. A line that fits, or a
// width below 1, passes through unchanged.
func wrapLine(line string, width int) []string {
	if fits(line, width) {
		return []string{line}
	}
	var rows []string
	for _, row := range strings.Split(ansi.Wrap(line, width, ""), "\n") {
		if ansi.StringWidth(row) <= width {
			rows = append(rows, row)
		} else {
			// The ANSI word wrapper can split ASCII-led graphemes (keycap
			// emoji). Enforce the renderer's cell budget on those rows.
			rows = append(rows, wrapCells(row, width)...)
		}
	}
	return carrySGR(rows)
}

// rowCount returns how many rows wrapLine splits line into, without
// building them when the line fits.
func rowCount(line string, width int) int {
	if fits(line, width) {
		return 1
	}
	return len(wrapLine(line, width))
}

// wrapSpans reports the visible columns each of a line's wrapLine rows
// covers, so callers can map line columns to rows. Break spaces the
// wrapper drops fall between spans; carried SGR prefixes are zero-width.
func wrapSpans(line string, rows []string) []colRange {
	if len(rows) == 1 {
		return []colRange{{start: 0, end: ansi.StringWidth(line)}}
	}
	plain := ansi.Strip(line)
	spans := make([]colRange, 0, len(rows))
	pos, col := 0, 0
	for _, row := range rows {
		rowText := ansi.Strip(row)
		skip := pos
		for skip < len(plain) && plain[skip] == ' ' && !strings.HasPrefix(plain[skip:], rowText) {
			skip++
		}
		if strings.HasPrefix(plain[skip:], rowText) {
			col += ansi.StringWidth(plain[pos:skip])
			pos = skip + len(rowText)
		} else {
			// wrapCells replaced an oversized grapheme; columns still
			// advance by the row's rendered width.
			pos = min(len(plain), pos+len(rowText))
		}
		w := ansi.StringWidth(rowText)
		spans = append(spans, colRange{start: col, end: col + w})
		col += w
	}
	return spans
}

// fits reports whether line needs no wrapping. The byte-length check is a
// fast bound: a rune's display width never exceeds its byte count.
func fits(line string, width int) bool {
	return width < 1 || len(line) <= width || ansi.StringWidth(line) <= width
}

func wrapCells(s string, width int) []string {
	var rows []string
	var row strings.Builder
	column := 0
	var state byte
	for len(s) > 0 {
		var token string
		cells, n := 0, 0
		if state == 0 && s[0] >= ' ' && s[0] != 0x7f {
			token, cells = ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
			n = len(token)
		} else {
			token, cells, n, state = ansi.DecodeSequence(s, state, nil)
		}
		s = s[n:]
		if cells > width {
			token, cells = "\ufffd", 1
		}
		if cells > 0 && column+cells > width {
			rows = append(rows, row.String())
			row.Reset()
			column = 0
		}
		row.WriteString(token)
		column += cells
	}
	return append(rows, row.String())
}

// carrySGR prefixes each continuation row with the SGR sequences in effect
// where the previous row ended. Sequences before the last reset are dropped.
func carrySGR(rows []string) []string {
	var active string
	for i, row := range rows {
		if i > 0 && active != "" {
			rows[i] = active + row
		}
		for rest := row; ; {
			start := strings.Index(rest, "\x1b[")
			if start < 0 {
				break
			}
			end := start + 2
			for end < len(rest) && (rest[end] >= '0' && rest[end] <= '9' || rest[end] == ';' || rest[end] == ':') {
				end++
			}
			if end < len(rest) && rest[end] == 'm' {
				seq := rest[start : end+1]
				if seq == "\x1b[m" || seq == "\x1b[0m" {
					active = ""
				} else {
					active += seq
				}
			}
			rest = rest[end:]
		}
	}
	return rows
}

// clipRow truncates a styled row to the available terminal cells.
func clipRow(s string, width int) string {
	if fits(s, width) {
		return s
	}
	return ansi.Truncate(s, width, "")
}

// highlightRanges paints sorted column ranges on the original cells.
// Render once so escape sequences from one match never feed into the next.
func highlightRanges(row string, ranges []colRange, style uv.Style) string {
	if len(ranges) == 0 {
		return row
	}
	lines := uv.NewStyledString(row).Lines(ansi.GraphemeWidth)
	if len(lines) != 1 {
		return row
	}
	line := lines[0]
	col := 0
	for i := range line {
		for len(ranges) > 0 && ranges[0].end <= col {
			ranges = ranges[1:]
		}
		if len(ranges) == 0 {
			break
		}
		if col >= ranges[0].start {
			line[i].Style = style
		}
		col += line[i].Width
	}
	return line.Render()
}
