package widget

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui/tui/util"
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
				g = editorGlyph{text: "�", width: 1}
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
	digits := lenInt(lineCount)
	size := digits + 3 // number + space + marker + space
	if width-size < 1 {
		return 0
	}
	return size
}

func lenInt(n int) int {
	if n < 10 {
		return 1
	}
	digits := 0
	for n > 0 {
		n /= 10
		digits++
	}
	return digits
}

func (i *Input) draftTopRow(layout editorLayout, bodyHeight int) int {
	maxTop := max(0, len(layout.rows)-bodyHeight)
	top := clampInt(i.editor.topRow, 0, maxTop)
	if layout.cursorRow < top {
		top = layout.cursorRow
	} else if layout.cursorRow >= top+bodyHeight {
		top = layout.cursorRow - bodyHeight + 1
	}
	return clampInt(top, 0, maxTop)
}

func (i *Input) draftRows(bodyHeight int) []string {
	layout := i.editor.layout(i.width)
	top := i.draftTopRow(layout, bodyHeight)

	rows := make([]string, 0, bodyHeight)

	for n := 0; n < bodyHeight; n++ {
		rowIndex := top + n
		if rowIndex >= len(layout.rows) {
			rows = append(rows, strings.Repeat(" ", max(0, i.width)))
			continue
		}
		rows = append(rows, i.renderDraftRow(layout, rowIndex))
	}

	return rows
}

func (i *Input) renderDraftRow(layout editorLayout, rowIndex int) string {
	row := layout.rows[rowIndex]
	var b strings.Builder

	if layout.gutterSize > 0 {
		digits := layout.gutterSize - 3
		if row.continuation {
			b.WriteString(i.styles.Muted.Render(strings.Repeat(" ", digits) + " ↳ "))
		} else {
			b.WriteString(i.styles.Muted.Render(fmt.Sprintf("%*d │ ", digits, row.line+1)))
		}
	}
	cursorCol := -1
	if rowIndex == layout.cursorRow {
		cursorCol = layout.cursorCol
	}
	i.writeGlyphs(&b, row, cursorCol, 0, math.MaxInt32)
	return i.padRow(b.String())
}

// lineRow renders the command line: a prompt, then a horizontal window over
// the text that always contains the cursor.
func (i *Input) lineRow() string {
	prompt := i.prompt()
	layout := i.editor.layout(unwrapped)
	left := i.lineLeftCol(layout)
	var b strings.Builder
	b.WriteString(i.styles.InputText.Render(prompt))
	i.writeGlyphs(&b, layout.rows[0], layout.cursorCol, left, left+i.width-len(prompt))
	return i.padRow(b.String())
}

func (i *Input) prompt() string {
	if i.width < 3 {
		return ""
	}
	return "> "
}

// lineLeftCol keeps the remembered window unless the cursor would leave it,
// and never leaves blank columns after the end of the text.
func (i *Input) lineLeftCol(layout editorLayout) int {
	avail := max(1, i.width-len(i.prompt()))
	end := layout.rows[0].points[len(layout.rows[0].points)-1].col
	left := clampInt(i.editor.leftCol, 0, max(0, end+1-avail))
	if layout.cursorCol < left {
		left = layout.cursorCol
	} else if layout.cursorCol >= left+avail {
		left = layout.cursorCol - avail + 1
	}
	return left
}

// writeGlyphs draws the glyphs wholly inside columns [from, to), with the
// cursor (if cursorCol >= 0) as a block. Selection replaces the cursor.
// Consecutive glyphs share one styled run.
func (i *Input) writeGlyphs(b *strings.Builder, row editorRow, cursorCol, from, to int) {
	text := i.styles.InputText
	if i.selected {
		text = i.styles.InputSelected
		cursorCol = -1
	}
	var run strings.Builder
	flush := func() {
		if run.Len() > 0 {
			b.WriteString(text.Render(run.String()))
			run.Reset()
		}
	}
	col := 0
	for _, glyph := range row.glyphs {
		if col >= from && col+glyph.width <= to {
			if col == cursorCol {
				flush()
				b.WriteString(i.styles.InputCursor.Render(glyph.text))
				cursorCol = -1
			} else {
				run.WriteString(glyph.text)
			}
		}
		col += glyph.width
	}
	flush()
	if cursorCol >= 0 {
		b.WriteString(i.styles.InputCursor.Render(" "))
	}
}

func (i *Input) padRow(view string) string {
	if padding := i.width - ansi.StringWidth(view); padding > 0 {
		view += strings.Repeat(" ", padding)
	}
	return util.ClipRow(view, i.width)
}
