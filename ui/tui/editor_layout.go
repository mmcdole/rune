package tui

import (
	"math"
	"strconv"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
)

// unwrapped is the layout width of the command line, which scrolls
// horizontally instead of wrapping.
const unwrapped = -1

type editorGlyph struct {
	text  string
	width int
}

type editorPoint struct {
	offset int
	col    int
}

type editorRow struct {
	line         int
	continuation bool
	glyphs       []editorGlyph
	points       []editorPoint
}

type editorLayout struct {
	rows       []editorRow
	cursorRow  int
	cursorCol  int
	gutterSize int
}

// buildEditorLayout derives safe terminal rows from the canonical buffer.
// Source tabs remain one rune but expand to cells at classic 8-column stops.
// Every source insertion offset is retained on exactly one visual row so
// vertical movement and cursor rendering never need to reverse-map strings.
func buildEditorLayout(content []rune, width, lineCount, rowLimit int) editorLayout {
	gutter, contentWidth := 0, math.MaxInt32
	if width != unwrapped {
		gutter = draftGutterSize(lineCount, width)
		contentWidth = max(1, width-gutter)
	}

	layout := editorLayout{
		gutterSize: gutter,
	}

	line := 0
	lineStart := 0
	for {
		lineEnd := lineStart
		for lineEnd < len(content) && content[lineEnd] != '\n' {
			lineEnd++
		}

		layout.rows = append(layout.rows, editorRow{line: line})
		rowIndex := len(layout.rows) - 1
		col := 0
		logicalCol := 0

		newContinuation := func() {
			layout.rows = append(layout.rows, editorRow{line: line, continuation: true})
			rowIndex = len(layout.rows) - 1
			col = 0
		}
		addPoint := func(offset int) {
			layout.rows[rowIndex].points = append(layout.rows[rowIndex].points, editorPoint{offset: offset, col: col})
		}
		appendGlyph := func(g editorGlyph) {
			if g.width > contentWidth {
				g = editorGlyph{text: "\ufffd", width: 1}
			}
			if col > 0 && col+g.width > contentWidth {
				newContinuation()
			}
			if g.width == 0 && len(layout.rows[rowIndex].glyphs) > 0 {
				last := len(layout.rows[rowIndex].glyphs) - 1
				layout.rows[rowIndex].glyphs[last].text += g.text
				return
			}
			layout.rows[rowIndex].glyphs = append(layout.rows[rowIndex].glyphs, g)
			col += g.width
			logicalCol += g.width
		}

		remaining := string(content[lineStart:lineEnd])
		for offset := lineStart; offset < lineEnd; {
			if rowLimit > 0 && len(layout.rows) >= rowLimit {
				return layout
			}
			if col >= contentWidth {
				newContinuation()
			}
			r := content[offset]
			if r == '\t' {
				addPoint(offset)
				padding := 8 - logicalCol%8
				for n := 0; n < padding; n++ {
					if col >= contentWidth {
						newContinuation()
					}
					appendGlyph(editorGlyph{text: " ", width: 1})
				}
				offset++
				remaining = remaining[1:]
				continue
			}

			cluster, _ := ansi.FirstGraphemeCluster(remaining, ansi.GraphemeWidth)
			remaining = remaining[len(cluster):]
			display := text.VisualizeTerminalControls(cluster, false)
			glyph := editorGlyph{text: display, width: ansi.StringWidth(display)}
			// A wide glyph that does not fit belongs wholly to the next
			// visual row; its source cursor point must move with it.
			if col > 0 && col+glyph.width > contentWidth {
				newContinuation()
			}
			// Editing offsets remain runes; offsets inside a grapheme share
			// its display cell so cursor motion cannot split its rendering.
			for range utf8.RuneCountInString(cluster) {
				addPoint(offset)
				offset++
			}
			appendGlyph(glyph)
		}

		if col >= contentWidth {
			newContinuation()
		}
		addPoint(lineEnd)

		if lineEnd == len(content) || (rowLimit > 0 && len(layout.rows) >= rowLimit) {
			break
		}
		line++
		lineStart = lineEnd + 1
	}

	return layout
}

// Each row retains one point per consecutive rune offset. Tab expansion can
// leave rows without insertion points; skip those when locating the cursor.
func (l editorLayout) withCursor(cursor int) editorLayout {
	for rowIndex, row := range l.rows {
		if len(row.points) == 0 {
			continue
		}
		n := cursor - row.points[0].offset
		if n >= 0 && n < len(row.points) {
			l.cursorRow, l.cursorCol = rowIndex, row.points[n].col
			return l
		}
	}
	l.cursorRow, l.cursorCol = len(l.rows)-1, 0
	return l
}

func draftGutterSize(lineCount, width int) int {
	size := len(strconv.Itoa(lineCount)) + 3 // number + space + marker + space
	if width-size < 1 {
		return 0
	}
	return size
}
