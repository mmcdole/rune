package tui

import (
	"image"
)

// inputLayoutState is a comparable description of input's geometry dependencies.
// Cursor, selection, labels, and command-line text do not change geometry.
// Draft edits invalidate all measured widths, not just the current allocation.
type inputLayoutState struct {
	overlay  inputOverlay
	draft    bool
	revision uint64
	results  int
}

func (i *inputField) LayoutState() inputLayoutState {
	state := inputLayoutState{overlay: i.overlay}
	if i.SearchActive() {
		state.results = i.search.resultHeight()
		return state
	}
	if i.PickerActive() {
		state.results = i.picker.resultHeight()
		if !i.PickerInline() {
			return state
		}
	}
	state.draft = i.draft
	if i.draft {
		state.revision = i.editor.revision
	}
	return state
}

// inputLayout contains only content geometry. The surrounding layout owns
// outside borders; an overlay has one internal separator above its query.
type inputLayout struct {
	results   image.Rectangle
	help      int
	body      image.Rectangle
	separator int // -1 when there is no room for a separator
}

func (i *inputField) layout(width, height int) inputLayout {
	p := inputLayout{help: -1, separator: -1}
	if width <= 0 || height <= 0 {
		return p
	}
	top := 0
	if i.PickerActive() || i.SearchActive() {
		top = height - 1 // preserve one editable row below the results
		end := top
		if height >= 3 {
			end--
			p.separator = end
		}
		p.results = image.Rect(0, 0, width, end)
		if i.SearchActive() && p.results.Dy() > 1 {
			p.results.Max.Y--
			p.help = p.results.Max.Y
		}
	}
	p.body = image.Rect(0, top, width, height)
	return p
}

// outerBorders reports which of its top and bottom borders the input keeps at
// an outer size. Borders give way before content as the allocation shrinks,
// so layout always leaves an editable row; the thresholds track layout's.
func (i *inputField) outerBorders(width, height int) borderEdges {
	if width <= 0 || height <= 0 {
		return 0
	}
	top, bottom := height >= 3, height >= 2
	if i.DraftEditorActive() {
		top, bottom = height >= 2, height >= 3
	}
	if i.PickerActive() || i.SearchActive() {
		top, bottom = height >= 5, height >= 3
		if i.PickerInline() && i.DraftEditorActive() {
			bottom = height >= 4
		}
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

// SeparatorRow is the internal rule between results and editable content.
// Outside borders are not part of the widget's allocated content rectangle.
func (i *inputField) SeparatorRow(width, height int) int {
	return i.layout(width, height).separator
}
