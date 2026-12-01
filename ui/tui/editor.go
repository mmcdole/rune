package tui

import (
	"math"
	"strconv"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
)

// maxDraftBodyRows keeps a pasted document useful without allowing the
// input area to take over the terminal. Layout adds outside borders for the
// header and footer labels.
const maxDraftBodyRows = 8

// unwrapped is the layout width of the command line, which scrolls
// horizontally instead of wrapping.
const unwrapped = -1

// editor is the lossless rune buffer behind inputField, presented either as the
// command line or as the multiline draft editor, which also shows physical
// structure (LF or TAB). Cursor positions are rune offsets, as in the Rune
// input API.
type editor struct {
	text    []rune
	cursor  int
	goalCol int // retained display column during vertical movement; -1 = unset
	topRow  int // first visual row shown by the draft window
	leftCol int // first display column shown by the command line

	cached      editorLayout
	layoutWidth int
	lineCount   int
	revision    uint64 // text changes that can affect wrapping at any measured width
}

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

func newEditor(text string, cursor int) *editor {
	e := &editor{goalCol: -1}
	e.set(text, cursor)
	return e
}

func (e *editor) value() string {
	return string(e.text)
}

func (e *editor) set(text string, cursor int) {
	e.text = []rune(input.NormalizeDraftText(text))
	e.invalidate()
	e.setCursor(cursor)
	e.goalCol = -1
	e.topRow = 0
	e.leftCol = 0
}

func (e *editor) setCursor(cursor int) {
	e.cursor = min(max(cursor, 0), len(e.text))
	e.goalCol = -1
}

func (e *editor) cursorEnd() {
	e.setCursor(len(e.text))
}

func (e *editor) insert(text string) {
	runes := []rune(input.NormalizeDraftText(text))
	if len(runes) == 0 {
		return
	}

	tail := append([]rune(nil), e.text[e.cursor:]...)
	e.invalidate()
	e.text = append(e.text[:e.cursor], runes...)
	e.cursor += len(runes)
	e.text = append(e.text, tail...)
	e.goalCol = -1
}

// deleteRange removes text[start:end] and leaves the cursor at start. An
// empty range changes nothing.
func (e *editor) deleteRange(start, end int) {
	if start >= end {
		return
	}
	e.invalidate()
	e.text = append(e.text[:start], e.text[end:]...)
	e.cursor = start
	e.goalCol = -1
}

func (e *editor) wordLeft()       { e.setCursor(wordLeft(e.text, e.cursor)) }
func (e *editor) wordRight()      { e.setCursor(wordRight(e.text, e.cursor)) }
func (e *editor) deleteWordBack() { e.deleteRange(wordLeft(e.text, e.cursor), e.cursor) }

// update applies keys that have local editing meaning. inputField handles
// configured input actions first. Escape, Ctrl+C, and Ctrl+E remain available
// for cancellation and Lua bindings. The command line leaves Tab and vertical
// movement unhandled so completion and history keep them.
func (e *editor) update(msg tea.KeyPressMsg, widgetWidth int, multiline bool) bool {
	if msg.Text != "" {
		e.insert(msg.Text)
		return true
	}
	if multiline {
		// Keys with editing meaning only in the multiline draft editor; on the
		// command line, completion and history keep them.
		switch {
		case matchesKey(msg, tea.KeyTab, 0):
			e.insert("\t")
			return true
		case matchesKey(msg, tea.KeyUp, 0), matchesKey(msg, 'p', tea.ModCtrl):
			e.moveVertical(-1, widgetWidth)
			return true
		case matchesKey(msg, tea.KeyDown, 0), matchesKey(msg, 'n', tea.ModCtrl):
			e.moveVertical(1, widgetWidth)
			return true
		case matchesKey(msg, tea.KeyPgUp, 0):
			e.moveVertical(-maxDraftBodyRows, widgetWidth)
			return true
		case matchesKey(msg, tea.KeyPgDown, 0):
			e.moveVertical(maxDraftBodyRows, widgetWidth)
			return true
		}
	}

	switch {
	case matchesEnterKey(msg, 0):
		// Enter has no editing meaning unless handled by a configured action.
		return false
	case matchesKey(msg, tea.KeyLeft, 0), matchesKey(msg, 'b', tea.ModCtrl):
		e.setCursor(e.cursor - 1)
		return true
	case matchesKey(msg, tea.KeyLeft, tea.ModAlt),
		matchesKey(msg, tea.KeyLeft, tea.ModCtrl),
		matchesKey(msg, 'b', tea.ModAlt):
		e.wordLeft()
		return true
	case matchesKey(msg, tea.KeyRight, 0), matchesKey(msg, 'f', tea.ModCtrl):
		e.setCursor(e.cursor + 1)
		return true
	case matchesKey(msg, tea.KeyRight, tea.ModAlt),
		matchesKey(msg, tea.KeyRight, tea.ModCtrl),
		matchesKey(msg, 'f', tea.ModAlt):
		e.wordRight()
		return true
	case matchesKey(msg, tea.KeyHome, 0), matchesKey(msg, 'a', tea.ModCtrl):
		e.setCursor(lineStart(e.text, e.cursor))
		return true
	case matchesKey(msg, tea.KeyEnd, 0):
		e.setCursor(lineEnd(e.text, e.cursor))
		return true
	case matchesKey(msg, tea.KeyHome, tea.ModCtrl):
		e.setCursor(0)
		return true
	case matchesKey(msg, tea.KeyEnd, tea.ModCtrl):
		e.cursorEnd()
		return true
	case matchesKey(msg, tea.KeyBackspace, 0), matchesKey(msg, tea.KeyBackspace, tea.ModShift),
		matchesKey(msg, 'h', tea.ModCtrl):
		e.deleteRange(max(0, e.cursor-1), e.cursor)
		return true
	case matchesKey(msg, tea.KeyBackspace, tea.ModAlt),
		matchesKey(msg, tea.KeyBackspace, tea.ModCtrl),
		matchesKey(msg, 'h', tea.ModCtrl|tea.ModAlt),
		matchesKey(msg, 'w', tea.ModCtrl):
		e.deleteWordBack()
		return true
	case matchesKey(msg, tea.KeyDelete, 0), matchesKey(msg, 'd', tea.ModCtrl):
		e.deleteRange(e.cursor, min(len(e.text), e.cursor+1))
		return true
	case matchesKey(msg, tea.KeyDelete, tea.ModAlt),
		matchesKey(msg, tea.KeyDelete, tea.ModCtrl),
		matchesKey(msg, 'd', tea.ModAlt):
		e.deleteRange(e.cursor, wordRight(e.text, e.cursor))
		return true
	case matchesKey(msg, 'u', tea.ModCtrl):
		e.deleteRange(lineStart(e.text, e.cursor), e.cursor)
		return true
	case matchesKey(msg, 'k', tea.ModCtrl):
		end := lineEnd(e.text, e.cursor)
		if end == e.cursor && end < len(e.text) {
			// Match terminal editing behavior: at EOL, Ctrl+K joins the next
			// physical line instead of becoming a no-op.
			end++
		}
		e.deleteRange(e.cursor, end)
		return true
	}

	return false
}

// Measurement must not evict the layout at the actual editing width. Most
// large drafts already reach the height cap without examining their wrapping.
func (e *editor) measureRows(width int) int {
	if e.lines() >= maxDraftBodyRows {
		return maxDraftBodyRows
	}
	if e.cached.rows != nil && e.layoutWidth == width {
		return min(len(e.cached.rows), maxDraftBodyRows)
	}
	return min(len(buildEditorLayout(e.text, width, e.lines(), maxDraftBodyRows).rows), maxDraftBodyRows)
}

// layout shares the same shaped text across measurement, rendering, and
// navigation. Text edits invalidate it; unchanged text needs no reshaping.
// Width unwrapped shapes the command line: no gutter, no wrapping.
func (e *editor) layout(width int) editorLayout {
	if e.cached.rows == nil || e.layoutWidth != width {
		e.cached = buildEditorLayout(e.text, width, e.lines(), 0)
		e.layoutWidth = width
	}
	return e.cached.withCursor(e.cursor)
}

func (e *editor) lines() int {
	if e.lineCount == 0 {
		e.lineCount = 1
		for _, r := range e.text {
			if r == '\n' {
				e.lineCount++
			}
		}
	}
	return e.lineCount
}

func (e *editor) moveVertical(delta, widgetWidth int) {
	layout := e.layout(widgetWidth)
	if len(layout.rows) == 0 {
		return
	}
	if e.goalCol < 0 {
		e.goalCol = layout.cursorCol
	}
	target := min(max(layout.cursorRow+delta, 0), len(layout.rows)-1)
	points := layout.rows[target].points
	if len(points) == 0 {
		return
	}

	best := points[0]
	bestDistance := absInt(best.col - e.goalCol)
	for _, point := range points[1:] {
		distance := absInt(point.col - e.goalCol)
		if distance < bestDistance || (distance == bestDistance && point.col > best.col) {
			best = point
			bestDistance = distance
		}
	}
	e.cursor = best.offset
}

func (e *editor) invalidate() {
	e.revision++
	e.cached.rows = nil
	e.lineCount = 0
}

// --- Shaping and layout ---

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
				padding := tabStop - logicalCol%tabStop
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

// --- Rune buffer helpers ---

// lineStart returns the start of the physical line holding pos.
func lineStart(text []rune, pos int) int {
	for pos > 0 && text[pos-1] != '\n' {
		pos--
	}
	return pos
}

// lineEnd returns the end of the physical line holding pos, before its newline.
func lineEnd(text []rune, pos int) int {
	for pos < len(text) && text[pos] != '\n' {
		pos++
	}
	return pos
}

// wordLeft returns the start of the word at or before pos, skipping any
// whitespace immediately to its left first.
func wordLeft(text []rune, pos int) int {
	for pos > 0 && unicode.IsSpace(text[pos-1]) {
		pos--
	}
	for pos > 0 && !unicode.IsSpace(text[pos-1]) {
		pos--
	}
	return pos
}

// wordRight returns the start of the next word after pos.
func wordRight(text []rune, pos int) int {
	for pos < len(text) && !unicode.IsSpace(text[pos]) {
		pos++
	}
	for pos < len(text) && unicode.IsSpace(text[pos]) {
		pos++
	}
	return pos
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
