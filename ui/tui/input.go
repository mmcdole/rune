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

// newInputField creates the input widget. Search supplies scrollback matches and
// navigation state; Input owns rendering, measurement, and decoration.
func newInputField(styles styleSet, search *search) *inputField {
	if search == nil {
		panic("NewInput requires a search widget")
	}
	return &inputField{
		keys:   input.DefaultBindings(),
		editor: newEditor("", 0),
		picker: newPicker(pickerConfig{
			MaxVisible: 10,
			EmptyText:  "No matches",
		}, styles),
		search: search,
		styles: styles,
	}
}

// HandleKey applies a local editing key and reports whether it had editing
// meaning. Unhandled keys belong to the controller (notably plain Enter,
// Escape, Ctrl+C, and Ctrl+E). Draft editor mode remains sticky until
// submit/cancel so an edit can never silently change the draft's
// interpretation.
func (i *inputField) HandleKey(msg tea.KeyPressMsg) bool {
	if i.selected {
		i.resolveSelection(msg)
	}
	revision := i.editor.revision
	if !i.editor.Update(msg, i.width, i.draft) {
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
// SetSize.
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
		i.Reset()
	}
	i.Deselect()
}

// SelectAll marks the whole draft selected: Enter resends it and typing
// replaces it. Empty drafts have no selection.
func (i *inputField) SelectAll() {
	if i.Value() == "" {
		return
	}
	i.selected = true
}

// Deselect leaves the selected state, keeping the text editable.
func (i *inputField) Deselect() {
	if !i.selected {
		return
	}
	i.selected = false
}

// Selected reports whether the whole line is selected.
func (i *inputField) Selected() bool {
	return i.selected
}

// View draws within the allocated size; unallocated input has no content.
func (i *inputField) View() string {
	if i.width <= 0 || i.height <= 0 {
		return ""
	}
	plan := i.layout(i.width, i.height)
	rows := make([]string, i.height)
	if i.SearchActive() {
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
	if i.PickerActive() && !i.PickerInline() {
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

// SetSize applies the allocated content size.
func (i *inputField) SetSize(width, height int) {
	i.width = width
	i.height = height
	i.scrollToCursor()
}

// Cursor navigation updates the local window even when outer geometry is reused.
func (i *inputField) scrollToCursor() {
	if i.width <= 0 || i.height <= 0 || i.SearchActive() {
		return
	}
	if i.draft {
		layout := i.editor.layout(i.width)
		i.editor.topRow = i.draftTopRow(layout, i.layout(i.width, i.height).body.Dy())
		return
	}
	i.editor.leftCol = i.lineLeftCol(i.editor.layout(unwrapped))
}

func (i *inputField) MinimumSize() image.Point {
	return image.Pt(3, 1)
}

// MeasureHeight does not resize the draft editor or its children.
func (i *inputField) MeasureHeight(width, limit int) int {
	if i.SearchActive() {
		// Matching rows, help, an internal separator, and the query field.
		return min(limit, i.search.resultHeight()+3)
	}
	if i.PickerActive() && !i.PickerInline() {
		return min(limit, i.picker.resultHeight()+2)
	}

	h := 1 // the command line
	if i.draft {
		h = i.editor.measureRows(width)
	}
	if i.PickerActive() {
		h += i.picker.resultHeight() + 1
	}
	return min(h, limit)
}

// Value returns the current input text.
func (i *inputField) Value() string { return i.editor.Value() }

// SetValue sets the input text with the cursor at its end. Structured text
// opens the draft editor; an open draft editor stays open.
func (i *inputField) SetValue(s string) {
	if s == "" {
		i.Reset()
		return
	}
	i.Deselect()
	if !i.draft && input.RequiresStructuredEditor(s) {
		i.enterDraft()
	}
	i.editor.Set(s, len([]rune(input.NormalizeDraftText(s))))
	i.afterEdit()
}

// CursorEnd moves the cursor to the end.
func (i *inputField) CursorEnd() {
	i.editor.CursorEnd()
	i.scrollToCursor()
}

// Position returns the cursor position.
func (i *inputField) Position() int { return i.editor.Position() }

// SetCursor sets the cursor position.
func (i *inputField) SetCursor(pos int) {
	i.Deselect()
	i.editor.SetCursor(pos)
	i.scrollToCursor()
}

// WordLeft moves the cursor to the start of the previous word.
func (i *inputField) WordLeft() {
	i.Deselect()
	i.editor.WordLeft()
	i.scrollToCursor()
}

// WordRight moves the cursor to the start of the next word.
func (i *inputField) WordRight() {
	i.Deselect()
	i.editor.WordRight()
	i.scrollToCursor()
}

// DeleteWordBackward deletes from the start of the previous word to the
// cursor.
func (i *inputField) DeleteWordBackward() {
	i.Deselect()
	i.editor.DeleteWordBack()
	i.afterEdit()
}

// Reset clears the input and returns to the command line.
func (i *inputField) Reset() {
	i.submissionMode = input.ModeCommand
	i.modeExplicit = false
	i.draft = false
	i.Deselect()
	i.discardPending = false
	i.editor.Set("", 0)
}

// SubmissionMode is the draft's interpretation, independent of its editor.
func (i *inputField) SubmissionMode() input.SubmissionMode { return i.submissionMode }

// SetSubmissionMode makes an explicit choice without changing text, cursor,
// selection, or the draft editor. Structured pastes respect this choice.
func (i *inputField) SetSubmissionMode(mode input.SubmissionMode) {
	i.submissionMode = mode
	i.modeExplicit = true
	i.discardPending = false
}

// ToggleSubmissionMode opens the draft editor when necessary so an explicit mode
// change is always visible, preserving text, cursor, and selection.
func (i *inputField) ToggleSubmissionMode() {
	mode := input.ModeVerbatim
	if i.submissionMode == input.ModeVerbatim {
		mode = input.ModeCommand
	}
	i.SetSubmissionMode(mode)
	i.draft = true
}

// DraftEditorActive reports whether the lossless draft editor is active.
func (i *inputField) DraftEditorActive() bool {
	return i.draft
}

// OpenDraftEditor replaces the active input with a canonical structured draft.
// It does not submit.
func (i *inputField) OpenDraftEditor(text string, cursor int) {
	i.enterDraft()
	i.editor.Set(text, cursor)
}

// enterDraft switches to the draft editor presentation, keeping the text.
// Without an explicit choice, structured drafts default to Verbatim.
func (i *inputField) enterDraft() {
	if !i.modeExplicit {
		i.submissionMode = input.ModeVerbatim
	}
	i.Deselect()
	i.draft = true
	i.discardPending = false
}

// InsertPaste inserts one atomic bracketed-paste payload at the cursor.
// Structured or terminal-active content opens the draft editor in place,
// keeping the already-typed prefix and suffix.
func (i *inputField) InsertPaste(text string) {
	if i.selected {
		// Pasting over a selection replaces it, like typing.
		i.Reset()
	}
	text = input.NormalizeDraftText(text)
	if !i.draft && input.RequiresStructuredEditor(text) {
		i.enterDraft()
	}
	i.editor.Insert(text)
	i.afterEdit()
}

// ConfirmDiscard arms the first cancel action and confirms on the second.
// Large drafts should never disappear from one accidental keypress.
func (i *inputField) ConfirmDiscard() bool {
	if i.discardPending {
		return true
	}
	i.discardPending = true
	return false
}

// ContinueEditing dismisses a pending discard confirmation.
func (i *inputField) ContinueEditing() {
	i.discardPending = false
}

// CanMoveDraftEditorVertically reports whether a one-row vertical move would
// remain inside the current visual document. Controllers use the boundary to
// hand unmodified recalled entries back to Lua history navigation.
func (i *inputField) CanMoveDraftEditorVertically(delta int) bool {
	if !i.draft || delta == 0 {
		return false
	}
	layout := i.editor.layout(i.width)
	if delta < 0 {
		return layout.cursorRow > 0
	}
	return layout.cursorRow < len(layout.rows)-1
}

// Picker access

// ShowPicker displays the picker with items. The picker's session-side
// state (callback ID, dismiss-on-space) is owned by the input
// controller; the widget only renders the overlay.
func (i *inputField) ShowPicker(opts ui.PickerOptions) {
	i.picker.SetItems(opts.Items)
	i.overlay = overlayPickerModal

	if opts.Inline {
		i.overlay = overlayPickerInline
		i.picker.SetHeader("")
		i.picker.Filter(i.Value())
	} else {
		header := opts.Title
		if header != "" {
			header += ": "
		}
		i.picker.SetHeader(header)
		i.picker.Filter("")
	}
}

// HidePicker closes the picker.
func (i *inputField) HidePicker() {
	i.overlay = overlayNone
	i.picker.Reset()
}

// Search access

// ShowSearch opens the search overlay. An empty query keeps the
// previous search's query (the widget persists across open/close).
func (i *inputField) ShowSearch(query string, scope searchScope) {
	i.search.Open(query, scope)
	i.overlay = overlaySearch
}

// HideSearch closes the search overlay. Query and match state persist
// in the widget for the next ShowSearch.
func (i *inputField) HideSearch() {
	i.overlay = overlayNone
}

// SearchActive reports whether the search overlay is showing.
func (i *inputField) SearchActive() bool {
	return i.overlay == overlaySearch
}

func (i *inputField) PickerActive() bool {
	return i.overlay == overlayPickerModal || i.overlay == overlayPickerInline
}

func (i *inputField) PickerInline() bool { return i.overlay == overlayPickerInline }

// Picker exposes local query and selection operations; show/hide transitions
// stay on Input so focus and geometry always agree.
func (i *inputField) Picker() *picker { return i.picker }

func (i *inputField) Search() *search { return i.search }

// SetBindings installs a registry snapshot used for matching and hints.
func (i *inputField) SetBindings(keys input.Bindings) {
	i.keys = keys
	i.discardPending = false
}
func (i *inputField) Bindings() input.Bindings { return i.keys }
