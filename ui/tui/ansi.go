package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
)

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

// fits reports whether line needs no wrapping. The byte-length check is a
// fast bound: a rune's display width never exceeds its byte count.
func fits(line string, width int) bool {
	return width < 1 || len(line) <= width || ansi.StringWidth(line) <= width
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

// tabStop is the classic terminal tab width.
const tabStop = 8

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

// clipRow truncates a styled row to the available terminal cells.
func clipRow(s string, width int) string {
	if fits(s, width) {
		return s
	}
	return ansi.Truncate(s, width, "")
}

// highlightRange re-styles the visible columns [startCol, endCol) of an
// SGR-bearing row: the ambient style is reset before the highlighted
// text and restored after it. render receives the stripped match text.
//
// ansi.Cut with a left edge > 0 re-emits the SGR sequences seen before
// the cut point, so the suffix restores the row's ambient style without
// a hand-rolled SGR state machine. (CutWc in the pinned x/ansi
// truncates the right edge twice; stay on the grapheme-based Cut.)
// Columns must be measured with ansi.StringWidth, the same method Cut
// slices by, or wide runes misalign the splice.
func highlightRange(row string, startCol, endCol int, render func(string) string) string {
	width := ansi.StringWidth(row)
	if startCol < 0 {
		startCol = 0
	}
	if endCol > width {
		endCol = width
	}
	if startCol >= endCol {
		return row
	}
	prefix := ansi.Cut(row, 0, startCol)
	mid := text.StripANSI(ansi.Cut(row, startCol, endCol))
	suffix := ansi.Cut(row, endCol, width)
	return prefix + "\x1b[0m" + render(mid) + suffix
}

// highlightRanges applies highlightRange to each of several sorted,
// non-overlapping ranges, splicing rightmost-first so earlier column
// offsets stay valid as the string grows.
func highlightRanges(row string, ranges []colRange, render func(string) string) string {
	for i := len(ranges) - 1; i >= 0; i-- {
		row = highlightRange(row, ranges[i].start, ranges[i].end, render)
	}
	return row
}
