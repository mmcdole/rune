package tui

import (
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// inputLayoutState is a comparable description of input's geometry dependencies.
// Cursor, selection, labels, and command-line text do not change geometry.
// Draft edits invalidate all measured widths, not just the current allocation.
type inputLayoutState struct {
	mode     inputMode
	revision uint64
	results  int
}

// inputLayout contains only content geometry. The surrounding layout owns
// outside borders; an overlay has one internal separator above its query.
type inputLayout struct {
	results   image.Rectangle
	help      int
	body      image.Rectangle
	separator int // -1 when there is no room for a separator
}

// borderLabel places styled text over a horizontal rule. position is relative
// to the content rectangle. Outside-border labels use rows -1 and height;
// the renderer places them only when the corresponding border exists.
type borderLabel struct {
	position image.Point
	text     string
}

// --- Entry points ---

func (i *inputField) layoutState() inputLayoutState {
	state := inputLayoutState{mode: i.mode}
	switch i.mode {
	case modeSearch:
		state.results = i.search.resultHeight()
	case modePickerModal, modePickerInline:
		state.results = i.picker.resultHeight()
	case modeDraftEditor:
		state.revision = i.editor.revision
	}
	return state
}

func (i *inputField) minimumSize() image.Point {
	return image.Pt(3, 1)
}

// measureHeight does not resize the draft editor or its children.
func (i *inputField) measureHeight(width, limit int) int {
	switch i.mode {
	case modeSearch:
		// Matching rows, help, an internal separator, and the query field.
		return min(limit, i.search.resultHeight()+3)
	case modePickerModal, modePickerInline:
		// Results, an internal separator, and the query or command line.
		return min(limit, i.picker.resultHeight()+2)
	case modeDraftEditor:
		return min(i.editor.measureRows(width), limit)
	default:
		return min(1, limit)
	}
}

// setSize applies the allocated content size.
func (i *inputField) setSize(width, height int) {
	i.width = width
	i.height = height
	i.scrollToCursor()
}

// preferredBorders reports the outer borders the input wants in its current
// mode when space allows. Expanded modes (draft editor, search, picker) always
// restore horizontal borders so mode labels and overlay framing stay visible.
func (i *inputField) preferredBorders() borderEdges {
	if i.mode != modeNormal {
		return borderTop | borderBottom
	}
	switch i.border {
	case ui.InputBorderNone:
		return 0
	case ui.InputBorderTop:
		return borderTop
	case ui.InputBorderBottom:
		return borderBottom
	default:
		return borderTop | borderBottom
	}
}

// outerBorders reports which of its top and bottom borders the input keeps at
// an outer size. Borders give way before content as the allocation shrinks,
// so layout always leaves an editable row; the thresholds track layout's.
func (i *inputField) outerBorders(width, height int) borderEdges {
	if width <= 0 || height <= 0 {
		return 0
	}
	var top, bottom bool
	switch i.mode {
	case modeSearch, modePickerModal, modePickerInline:
		top, bottom = height >= 5, height >= 3
	case modeDraftEditor:
		top, bottom = height >= 2, height >= 3
	default:
		desired := i.preferredBorders()
		if desired == 0 || height < 2 {
			return 0
		}
		if desired == borderTop|borderBottom && height == 2 {
			return borderBottom
		}
		return desired
	}
	var edges borderEdges
	if top {
		edges |= borderTop
	}
	if bottom {
		edges |= borderBottom
	}
	return edges
}

// separatorRow is the internal rule between results and editable content.
// Outside borders are not part of the widget's allocated content rectangle.
func (i *inputField) separatorRow(width, height int) int {
	return i.layout(width, height).separator
}

// view draws within the allocated size; unallocated input has no content.
func (i *inputField) view() string {
	if i.width <= 0 || i.height <= 0 {
		return ""
	}
	plan := i.layout(i.width, i.height)
	rows := make([]string, i.height)
	switch i.mode {
	case modeSearch:
		if !plan.results.Empty() {
			copy(rows[plan.results.Min.Y:plan.results.Max.Y], i.search.resultRows(plan.results.Dx(), plan.results.Dy()))
		}
		if plan.help >= 0 {
			rows[plan.help] = i.search.footerLine(i.width, i.keys.Hint("cancel"))
		}
		if !plan.body.Empty() {
			rows[plan.body.Min.Y] = i.search.queryLine(plan.body.Dx())
		}
	case modePickerModal:
		if !plan.results.Empty() {
			copy(rows[plan.results.Min.Y:plan.results.Max.Y], i.picker.resultRows(plan.results.Dx(), plan.results.Dy()))
		}
		if !plan.body.Empty() {
			rows[plan.body.Min.Y] = i.picker.queryLine(plan.body.Dx())
		}
	case modePickerInline:
		if !plan.results.Empty() {
			copy(rows[plan.results.Min.Y:plan.results.Max.Y], i.picker.resultRows(plan.results.Dx(), plan.results.Dy()))
		}
		if !plan.body.Empty() {
			rows[plan.body.Min.Y] = i.lineRow()
		}
	case modeDraftEditor:
		copy(rows[plan.body.Min.Y:plan.body.Max.Y], i.draftRows(plan.body.Dy()))
	default:
		if !plan.body.Empty() {
			// The command line draws one editable row; layout supplies its borders.
			rows[plan.body.Min.Y] = i.lineRow()
		}
	}
	// Decorations are rendered once by the renderer, after all content.
	return strings.Join(rows, "\n")
}

// labels supplies current styled text at the applied size. It uses the same
// content geometry as view without changing placement or navigation state.
func (i *inputField) labels() []borderLabel {
	if i.width <= 0 || i.height <= 0 || i.mode != modeDraftEditor {
		return nil
	}
	header, toggle, footer := i.draftLabels(i.editor.lines(), i.width-4)
	var labels []borderLabel
	modeStyle := i.styles.inputText
	if i.submissionMode == input.ModeVerbatim {
		modeStyle = i.styles.warning
	}
	if header != "" {
		labels = append(labels, borderLabel{position: image.Pt(1, -1), text: modeStyle.Render(" " + header + " ")})
	}
	if toggle != "" {
		labels = append(labels, borderLabel{
			position: image.Pt(i.width-3-ansi.StringWidth(toggle), -1),
			text:     i.styles.muted.Render(" " + toggle + " "),
		})
	}
	if footer != "" {
		hintStyle := i.styles.muted
		if i.discardPending {
			hintStyle = i.styles.warning
		}
		labels = append(labels, borderLabel{position: image.Pt(1, i.height), text: hintStyle.Render(" " + footer + " ")})
	}
	return labels
}

// --- Rendering and layout helpers ---

func (i *inputField) layout(width, height int) inputLayout {
	plan := inputLayout{help: -1, separator: -1}
	if width <= 0 || height <= 0 {
		return plan
	}
	top := 0
	if i.isOverlay() {
		top = height - 1 // preserve one editable row below the results
		end := top
		if height >= 3 {
			end--
			plan.separator = end
		}
		plan.results = image.Rect(0, 0, width, end)
		if i.mode == modeSearch && plan.results.Dy() > 1 {
			plan.results.Max.Y--
			plan.help = plan.results.Max.Y
		}
	}
	plan.body = image.Rect(0, top, width, height)
	return plan
}

// scrollToCursor updates the local window even when outer geometry is reused.
func (i *inputField) scrollToCursor() {
	if i.width <= 0 || i.height <= 0 || i.mode == modeSearch {
		return
	}
	if i.mode == modeDraftEditor {
		layout := i.editor.layout(i.width)
		i.editor.topRow = i.draftTopRow(layout, i.layout(i.width, i.height).body.Dy())
		return
	}
	i.editor.leftCol = i.lineLeftCol(i.editor.layout(unwrapped))
}

func (i *inputField) draftRows(bodyHeight int) []string {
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

func (i *inputField) renderDraftRow(layout editorLayout, rowIndex int) string {
	row := layout.rows[rowIndex]
	var b strings.Builder

	if layout.gutterSize > 0 {
		digits := layout.gutterSize - 3
		if row.continuation {
			b.WriteString(i.styles.muted.Render(strings.Repeat(" ", digits) + " ↳ "))
		} else {
			b.WriteString(i.styles.muted.Render(fmt.Sprintf("%*d │ ", digits, row.line+1)))
		}
	}
	cursorCol := -1
	if rowIndex == layout.cursorRow {
		cursorCol = layout.cursorCol
	}
	i.writeGlyphs(&b, row, cursorCol, 0, math.MaxInt32)
	return i.padRow(b.String())
}

func (i *inputField) draftTopRow(layout editorLayout, bodyHeight int) int {
	return visibleStart(i.editor.topRow, layout.cursorRow, bodyHeight, len(layout.rows))
}

// lineRow renders the command line: a prompt, then a horizontal window over
// the text that always contains the cursor.
func (i *inputField) lineRow() string {
	prompt := i.prompt()
	layout := i.editor.layout(unwrapped)
	left := i.lineLeftCol(layout)
	var b strings.Builder
	b.WriteString(i.styles.inputText.Render(prompt))
	i.writeGlyphs(&b, layout.rows[0], layout.cursorCol, left, left+i.width-len(prompt))
	return i.padRow(b.String())
}

func (i *inputField) prompt() string {
	if i.width < 3 {
		return ""
	}
	return "> "
}

// lineLeftCol keeps the remembered window unless the cursor would leave it,
// and never leaves blank columns after the end of the text.
func (i *inputField) lineLeftCol(layout editorLayout) int {
	avail := max(1, i.width-len(i.prompt()))
	end := layout.rows[0].points[len(layout.rows[0].points)-1].col
	return visibleStart(i.editor.leftCol, layout.cursorCol, avail, end+1)
}

// writeGlyphs draws the glyphs wholly inside columns [from, to), with the
// cursor (if cursorCol >= 0) as a block. Selection replaces the cursor.
// Consecutive glyphs share one styled run.
func (i *inputField) writeGlyphs(b *strings.Builder, row editorRow, cursorCol, from, to int) {
	style := i.styles.inputText
	if i.selected {
		style = i.styles.inputSelected
		cursorCol = -1
	}
	var run strings.Builder
	flush := func() {
		if run.Len() > 0 {
			b.WriteString(style.Render(run.String()))
			run.Reset()
		}
	}
	col := 0
	for _, glyph := range row.glyphs {
		if col >= from && col+glyph.width <= to {
			if col == cursorCol {
				flush()
				b.WriteString(i.styles.inputCursor.Render(glyph.text))
				cursorCol = -1
			} else {
				run.WriteString(glyph.text)
			}
		}
		col += glyph.width
	}
	flush()
	if cursorCol >= 0 {
		b.WriteString(i.styles.inputCursor.Render(" "))
	}
}

func (i *inputField) padRow(view string) string {
	if padding := i.width - ansi.StringWidth(view); padding > 0 {
		view += strings.Repeat(" ", padding)
	}
	return clipRow(view, i.width)
}

// draftLabels fits complete labels in the available cells. Mode switching
// takes precedence over line count; submit and newline precede secondary actions.
func (i *inputField) draftLabels(lines, width int) (header, toggle, footer string) {
	mode, destination, submit := "COMMAND", "verbatim", i.actionHint("submit", "run")
	if i.submissionMode == input.ModeVerbatim {
		mode, destination, submit = "VERBATIM", "command", i.actionHint("submit", "send")
	}
	word := "lines"
	if lines == 1 {
		word = "line"
	}
	title := fmt.Sprintf("%s · %d %s", mode, lines, word)
	toggle = i.actionHint("toggle_mode", destination)
	header = title
	if ansi.StringWidth(header)+3+ansi.StringWidth(toggle) > width {
		header = mode
	}
	if ansi.StringWidth(header)+3+ansi.StringWidth(toggle) > width {
		toggle = ""
		header = fitDraftHints(width, title)
		if header == "" {
			header = fitDraftHints(width, mode)
		}
	}
	hints := []string{submit, i.actionHint("newline", "newline")}
	cancel := i.keys.Hint("cancel")
	if cancel != "" {
		hints = append(hints, cancel+"×2 discard")
	}
	hints = append(hints, i.actionHint("open_editor", "editor"))
	footer = fitDraftHints(width, hints...)
	if i.discardPending && cancel != "" {
		footer = fitDraftHints(width, cancel+" again to discard")
		if footer == "" {
			footer = fitDraftHints(width, cancel+" to discard")
		}
	}

	return header, toggle, footer
}

// fitDraftHints keeps hints in priority order without cutting a key or label.
func fitDraftHints(width int, hints ...string) string {
	var fitted string
	for _, hint := range hints {
		if hint == "" {
			continue
		}
		candidate := hint
		if fitted != "" {
			candidate = fitted + " · " + hint
		}
		if ansi.StringWidth(candidate) > width {
			break
		}
		fitted = candidate
	}
	return fitted
}

func (i *inputField) actionHint(action, label string) string {
	key := i.keys.Hint(action)
	if key == "" {
		return ""
	}
	return key + " " + label
}
