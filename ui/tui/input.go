package tui

import (
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

type inputOverlay uint8

const (
	overlayNone inputOverlay = iota
	overlayPickerModal
	overlayPickerInline
	overlaySearch
)

// inputField owns editable content and the picker/search overlays.
type inputField struct {
	keys   input.Bindings
	editor *editor
	draft  bool // present the editor as the multiline draft editor
	picker *picker
	search *search
	styles styleSet

	// State
	submissionMode input.SubmissionMode
	modeExplicit   bool // user choice or history restoration, retained for this draft
	overlay        inputOverlay
	discardPending bool
	selected       bool // whole line selected (keep-input resend state)
	width          int
	height         int
}

// newInputField creates the input widget. search supplies scrollback matches and
// navigation state; inputField owns rendering, measurement, and decoration.
func newInputField(styles styleSet, search *search) *inputField {
	if search == nil {
		panic("newInputField requires a search widget")
	}
	return &inputField{
		keys:   input.DefaultBindings(),
		editor: newEditor("", 0),
		picker: newPicker(10, styles),
		search: search,
		styles: styles,
	}
}

// handleKey applies a local editing key and reports whether it had editing
// meaning. Unhandled keys belong to the controller (notably plain Enter,
// Escape, Ctrl+C, and Ctrl+E). Draft editor mode remains sticky until
// submit/cancel so an edit can never silently change the draft's
// interpretation.
func (i *inputField) handleKey(msg tea.KeyPressMsg) bool {
	if i.selected {
		i.resolveSelection(msg)
	}
	revision := i.editor.revision
	if !i.editor.update(msg, i.width, i.draft) {
		return false
	}
	if i.editor.revision == revision {
		i.scrollToCursor()
	}
	i.afterEdit()
	return true
}

// afterEdit dismisses a pending discard and keeps the command line's window
// on the cursor. Draft text edits get their final width and scroll position from
// setSize.
func (i *inputField) afterEdit() {
	i.discardPending = false
	if !i.draft {
		i.scrollToCursor()
	}
}

// resolveSelection applies select-and-replace semantics before an
// editing key reaches the editor: typing or deleting replaces the
// whole selected line, any other key deselects and edits in place.
func (i *inputField) resolveSelection(key tea.KeyPressMsg) {
	if key.Text != "" || matchesKey(key, tea.KeyBackspace, 0) ||
		matchesKey(key, tea.KeyBackspace, tea.ModShift) || matchesKey(key, tea.KeyDelete, 0) {
		i.reset()
	}
	i.deselect()
}

// selectAll marks the whole draft selected: Enter resends it and typing
// replaces it. Empty drafts have no selection.
func (i *inputField) selectAll() {
	if i.value() == "" {
		return
	}
	i.selected = true
}

// deselect leaves the selected state, keeping the text editable.
func (i *inputField) deselect() {
	i.selected = false
}

// view draws within the allocated size; unallocated input has no content.
func (i *inputField) view() string {
	if i.width <= 0 || i.height <= 0 {
		return ""
	}
	plan := i.layout(i.width, i.height)
	rows := make([]string, i.height)
	if i.overlay == overlaySearch {
		if !plan.results.Empty() {
			copy(rows[plan.results.Min.Y:plan.results.Max.Y], i.search.resultLines(plan.results.Dx(), plan.results.Dy()))
		}
		if plan.help >= 0 {
			rows[plan.help] = i.search.footerLine(i.width, i.keys.Hint("cancel"))
		}
		if !plan.body.Empty() {
			rows[plan.body.Min.Y] = i.search.queryLine(plan.body.Dx())
		}
		return strings.Join(rows, "\n")
	}
	if !plan.results.Empty() {
		copy(rows[plan.results.Min.Y:plan.results.Max.Y], i.picker.resultRows(plan.results.Dx(), plan.results.Dy()))
	}
	if i.overlay == overlayPickerModal {
		if !plan.body.Empty() {
			rows[plan.body.Min.Y] = i.picker.queryLine(plan.body.Dx())
		}
		return strings.Join(rows, "\n")
	}
	if i.draft {
		copy(rows[plan.body.Min.Y:plan.body.Max.Y], i.draftRows(plan.body.Dy()))
	} else if !plan.body.Empty() {
		// The command line draws one editable row; layout supplies its borders.
		rows[plan.body.Min.Y] = i.lineRow()
	}
	// Decorations are rendered once by the renderer, after all content.
	return strings.Join(rows, "\n")
}

// setSize applies the allocated content size.
func (i *inputField) setSize(width, height int) {
	i.width = width
	i.height = height
	i.scrollToCursor()
}

// Cursor navigation updates the local window even when outer geometry is reused.
func (i *inputField) scrollToCursor() {
	if i.width <= 0 || i.height <= 0 || i.overlay == overlaySearch {
		return
	}
	if i.draft {
		layout := i.editor.layout(i.width)
		i.editor.topRow = i.draftTopRow(layout, i.layout(i.width, i.height).body.Dy())
		return
	}
	i.editor.leftCol = i.lineLeftCol(i.editor.layout(unwrapped))
}

func (i *inputField) minimumSize() image.Point {
	return image.Pt(3, 1)
}

// measureHeight does not resize the draft editor or its children.
func (i *inputField) measureHeight(width, limit int) int {
	if i.overlay == overlaySearch {
		// Matching rows, help, an internal separator, and the query field.
		return min(limit, i.search.resultHeight()+3)
	}
	if i.overlay == overlayPickerModal {
		return min(limit, i.picker.resultHeight()+2)
	}

	h := 1 // the command line
	if i.draft {
		h = i.editor.measureRows(width)
	}
	if i.overlay == overlayPickerInline {
		h += i.picker.resultHeight() + 1
	}
	return min(h, limit)
}

// value returns the current input text.
func (i *inputField) value() string { return i.editor.value() }

// setValue sets the input text with the cursor at its end. Structured text
// opens the draft editor; an open draft editor stays open.
func (i *inputField) setValue(s string) {
	if s == "" {
		i.reset()
		return
	}
	i.deselect()
	if !i.draft && input.RequiresStructuredEditor(s) {
		i.enterDraft()
	}
	i.editor.set(s, len(s))
	i.afterEdit()
}

// cursorEnd moves the cursor to the end.
func (i *inputField) cursorEnd() {
	i.editor.cursorEnd()
	i.scrollToCursor()
}

// position returns the cursor position.
func (i *inputField) position() int { return i.editor.cursor }

// setCursor sets the cursor position.
func (i *inputField) setCursor(pos int) {
	i.deselect()
	i.editor.setCursor(pos)
	i.scrollToCursor()
}

// wordLeft moves the cursor to the start of the previous word.
func (i *inputField) wordLeft() {
	i.deselect()
	i.editor.wordLeft()
	i.scrollToCursor()
}

// wordRight moves the cursor to the start of the next word.
func (i *inputField) wordRight() {
	i.deselect()
	i.editor.wordRight()
	i.scrollToCursor()
}

// deleteWordBackward deletes from the start of the previous word to the
// cursor.
func (i *inputField) deleteWordBackward() {
	i.deselect()
	i.editor.deleteWordBack()
	i.afterEdit()
}

// reset clears the input and returns to the command line.
func (i *inputField) reset() {
	i.submissionMode = input.ModeCommand
	i.modeExplicit = false
	i.draft = false
	i.deselect()
	i.discardPending = false
	i.editor.set("", 0)
}

// setSubmissionMode makes an explicit choice without changing text, cursor,
// selection, or the draft editor. Structured pastes respect this choice.
func (i *inputField) setSubmissionMode(mode input.SubmissionMode) {
	i.submissionMode = mode
	i.modeExplicit = true
	i.discardPending = false
}

// toggleSubmissionMode opens the draft editor when necessary so an explicit mode
// change is always visible, preserving text, cursor, and selection.
func (i *inputField) toggleSubmissionMode() {
	mode := input.ModeVerbatim
	if i.submissionMode == input.ModeVerbatim {
		mode = input.ModeCommand
	}
	i.setSubmissionMode(mode)
	i.draft = true
}

// openDraftEditor replaces the active input with a canonical structured draft.
// It does not submit.
func (i *inputField) openDraftEditor(text string, cursor int) {
	i.enterDraft()
	i.editor.set(text, cursor)
}

// enterDraft switches to the draft editor presentation, keeping the text.
// Without an explicit choice, structured drafts default to Verbatim.
func (i *inputField) enterDraft() {
	if !i.modeExplicit {
		i.submissionMode = input.ModeVerbatim
	}
	i.deselect()
	i.draft = true
	i.discardPending = false
}

// insertPaste inserts one atomic bracketed-paste payload at the cursor.
// Structured or terminal-active content opens the draft editor in place,
// keeping the already-typed prefix and suffix.
func (i *inputField) insertPaste(text string) {
	if i.selected {
		// Pasting over a selection replaces it, like typing.
		i.reset()
	}
	text = input.NormalizeDraftText(text)
	if !i.draft && input.RequiresStructuredEditor(text) {
		i.enterDraft()
	}
	i.editor.insert(text)
	i.afterEdit()
}

// confirmDiscard arms the first cancel action and confirms on the second.
// Large drafts should never disappear from one accidental keypress.
func (i *inputField) confirmDiscard() bool {
	if i.discardPending {
		return true
	}
	i.discardPending = true
	return false
}

// continueEditing dismisses a pending discard confirmation.
func (i *inputField) continueEditing() {
	i.discardPending = false
}

// canMoveDraftEditorVertically reports whether a one-row vertical move would
// remain inside the current visual document. Controllers use the boundary to
// hand unmodified recalled entries back to Lua history navigation.
func (i *inputField) canMoveDraftEditorVertically(delta int) bool {
	if !i.draft || delta == 0 {
		return false
	}
	layout := i.editor.layout(i.width)
	if delta < 0 {
		return layout.cursorRow > 0
	}
	return layout.cursorRow < len(layout.rows)-1
}

// showPicker displays the picker with items. The picker's session-side
// state (callback ID, dismiss-on-space) is owned by the input
// controller; the widget only renders the overlay.
func (i *inputField) showPicker(opts ui.PickerOptions) {
	i.picker.setItems(opts.Items)
	if opts.Inline {
		i.overlay = overlayPickerInline
		i.picker.setHeader("")
		i.picker.filter(i.value())
		return
	}
	i.overlay = overlayPickerModal
	header := opts.Title
	if header != "" {
		header += ": "
	}
	i.picker.setHeader(header)
	i.picker.filter("")
}

// hidePicker closes the picker.
func (i *inputField) hidePicker() {
	i.overlay = overlayNone
	i.picker.reset()
}

// showSearch opens the search overlay. An empty query keeps the
// previous search's query (the widget persists across open/close).
func (i *inputField) showSearch(query string, scope searchScope) {
	i.search.open(query, scope)
	i.overlay = overlaySearch
}

// hideSearch closes the search overlay. Query and match state persist
// in the widget for the next showSearch.
func (i *inputField) hideSearch() {
	i.overlay = overlayNone
}

// setBindings installs a registry snapshot used for matching and hints.
func (i *inputField) setBindings(keys input.Bindings) {
	i.keys = keys
	i.discardPending = false
}
