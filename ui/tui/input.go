package tui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// inputMode represents the current input handling mode.
type inputMode int

const (
	modeNormal       inputMode = iota // Standard text input
	modeDraftEditor                   // Lossless multiline input
	modePickerModal                   // Modal picker traps all keys
	modePickerInline                  // Inline picker filters based on input
	modeSearch                        // Scrollback-search overlay traps all keys
)

// inputHost is inputField's connection to the owning model. Input routing
// stays here; Session delivery and output navigation stay with the host.
type inputHost interface {
	notifySession(ui.UIEvent)
	submit(ui.InputSubmittedMsg) bool
	handleScrollKey(tea.KeyPressMsg) bool
	openSearch() searchScope
	previewSearch(searchMatch, bool)
	commitSearch()
	cancelSearch()
}

// inputField owns editable content, picker/search overlays, input transitions,
// and Session draft synchronization. Overlays and the draft editor
// are mutually exclusive.
type inputField struct {
	keys   input.Bindings
	editor *editor
	picker *picker
	search *search
	styles styleSet

	// State
	mode           inputMode
	border         ui.InputBorder
	submissionMode input.SubmissionMode
	modeExplicit   bool // user choice or history restoration, retained for this draft
	discardPending bool
	selected       bool // whole line selected (keep-input resend state)
	width          int
	height         int

	// Session-facing interaction state
	pickerCB      int  // Lua callback ID to settle on close
	pickerDismiss bool // close inline picker once input contains a space
	historyRecall bool // unmodified draft restored from history
	keepOnSubmit  bool // keep_input: keep the sent command selected

	// rev is the latest Session edit applied here. Draft reports carry it so
	// Session can discard reports that edit already replaced.
	rev uint64

	host inputHost
}

// newInputField creates the input widget. search supplies scrollback matches and
// navigation state; inputField owns rendering, measurement, decoration, and routing.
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

// --- Session push entry points ---

// setText applies a Session-owned edit, which Session already mirrors. Lua editing
// binds (ctrl+u, ctrl+w) change input while the inline picker is open;
// keep its filter in sync, and close the picker (cancelling its
// callback) when the input is cleared or enters the draft editor.
func (i *inputField) setText(text string, rev uint64) {
	i.rev = rev
	i.closeSearchIfOpen()
	i.historyRecall = false
	wasMode := i.mode
	i.setValue(text)

	if i.mode == modeDraftEditor {
		if wasMode == modePickerModal || wasMode == modePickerInline {
			i.closePicker(false, "")
		}
		return
	}
	if wasMode == modePickerInline {
		i.syncInlineFilter()
	}
}

// setSubmission applies a Session-owned history recall.
// Unlike setText, an explicit command entry exits sticky draft editor mode, while
// verbatim is forced even for one safe, non-empty physical line.
func (i *inputField) setSubmission(submission input.Submission, rev uint64) {
	i.rev = rev
	i.closeSearchIfOpen()
	i.closePickerIfOpen()
	i.historyRecall = true
	i.reset()
	i.setSubmissionMode(submission.Mode)

	if submission.Mode == input.ModeVerbatim {
		i.openDraftEditor(submission.Text, len(submission.Text))
	} else {
		i.setValue(submission.Text)
	}
}

// setCursor applies a Session-owned cursor update.
func (i *inputField) setCursor(pos int, rev uint64) {
	i.rev = rev
	i.selected = false
	i.editor.setCursor(pos)
	i.scrollToCursor()
}

// setKeepOnSubmit applies the pushed keep_input preference.
// Turning it off releases the keep-input selection without clearing the draft.
func (i *inputField) setKeepOnSubmit(on bool) {
	i.keepOnSubmit = on
	if !on {
		i.selected = false
	}
}

// setBorder applies the layout leaf's normal-mode border setting.
func (i *inputField) setBorder(border ui.InputBorder) {
	if border == "" {
		border = ui.InputBorderHorizontal
	}
	i.border = border
}

// setBindings installs a registry snapshot used for matching and hints.
func (i *inputField) setBindings(keys input.Bindings) {
	i.keys = keys
	i.discardPending = false
}

// showPicker enters the requested picker mode and records the callback
// to settle when the picker closes.
func (i *inputField) showPicker(opts ui.PickerOptions) {
	// Completion/history pickers are single-line concepts. If a script
	// asks for one while a structured draft is active, settle its callback
	// immediately instead of layering conflicting input modes.
	if i.mode == modeDraftEditor {
		i.notify(ui.PickerSelectMsg{CallbackID: opts.CallbackID, Accepted: false})
		return
	}
	// Picker and search overlays are mutually exclusive; the newcomer
	// wins, the open search settles as cancelled.
	i.closeSearchIfOpen()
	i.closePickerIfOpen()

	i.pickerCB = opts.CallbackID
	i.pickerDismiss = opts.DismissOnSpace
	i.picker.setItems(opts.Items, opts.MatchDesc)
	if opts.Inline {
		i.mode = modePickerInline
		i.picker.setHeader("")
		i.picker.filter(i.value())
		return
	}
	i.mode = modePickerModal
	header := opts.Title
	if header != "" {
		header += ": "
	}
	i.picker.setHeader(header)
	i.picker.filter("")
}

// showSearch opens the scrollback-search overlay. Unlike the picker
// there is no callback to settle, so refusing while a structured draft
// is active is a plain no-op. An open picker settles first: overlays
// are mutually exclusive and the newcomer wins.
func (i *inputField) showSearch(opts ui.SearchOptions) {
	if i.mode == modeDraftEditor {
		return
	}
	i.closePickerIfOpen()
	if i.mode != modeSearch {
		var scope searchScope
		if i.host != nil {
			scope = i.host.openSearch()
		}
		i.search.open(opts.Query, scope)
		i.mode = modeSearch
	} else {
		i.search.reopen(opts.Query)
	}
	i.previewSearch()
}

// --- Local edit and draft operations ---

// value returns the current input text.
func (i *inputField) value() string { return i.editor.value() }

// cursor returns the cursor position.
func (i *inputField) cursor() int { return i.editor.cursor }

// cursorEnd moves the cursor to the end.
func (i *inputField) cursorEnd() {
	i.editor.cursorEnd()
	i.scrollToCursor()
}

// handleEditKey applies a local editing key and reports whether it had editing
// meaning. Unhandled keys belong to handleKey (notably plain Enter,
// Escape, Ctrl+C, and Ctrl+E). Draft editor mode remains sticky until
// submit/cancel so an edit can never silently change the draft's
// interpretation.
func (i *inputField) handleEditKey(msg tea.KeyPressMsg) bool {
	if i.selected {
		i.resolveSelection(msg)
	}
	revision := i.editor.revision
	if !i.editor.update(msg, i.width, i.mode == modeDraftEditor) {
		return false
	}
	i.afterEdit(i.editor.revision != revision)
	return true
}

// afterEdit dismisses a pending discard and keeps the window on the cursor.
// Draft text edits defer scrolling to setSize because layout may resize the
// draft editor first; cursor-only moves and command-line edits scroll now.
func (i *inputField) afterEdit(textChanged bool) {
	i.discardPending = false
	if i.mode != modeDraftEditor || !textChanged {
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
	i.selected = false
}

// selectAll marks the whole draft selected: Enter resends it and typing
// replaces it. Empty drafts have no selection.
func (i *inputField) selectAll() {
	if i.value() == "" {
		return
	}
	i.selected = true
}

// setValue sets the input text with the cursor at its end. Text that needs
// the draft editor opens it; an open draft editor stays open.
func (i *inputField) setValue(s string) {
	if s == "" {
		i.reset()
		return
	}
	i.selected = false
	if i.mode != modeDraftEditor && input.RequiresDraftEditor(s) {
		i.enterDraft()
	}
	i.editor.set(s, 0)
	i.editor.cursorEnd()
	i.afterEdit(true)
}

// reset clears the input and returns to the command line without disturbing an
// open picker overlay.
func (i *inputField) reset() {
	i.submissionMode = input.ModeCommand
	i.modeExplicit = false
	if i.mode == modeDraftEditor {
		i.mode = modeNormal
	}
	i.selected = false
	i.discardPending = false
	i.editor.set("", 0)
}

// setSubmissionMode makes an explicit choice without changing text, cursor,
// selection, or the draft editor. Pastes that open the draft editor respect
// this choice.
func (i *inputField) setSubmissionMode(mode input.SubmissionMode) {
	i.submissionMode = mode
	i.modeExplicit = true
	i.discardPending = false
}

// toggleSubmissionMode opens the draft editor when necessary so an explicit mode
// change is always visible, preserving text, cursor, and selection.
func (i *inputField) toggleSubmissionMode() {
	i.closePickerIfOpen()
	mode := input.ModeVerbatim
	if i.submissionMode == input.ModeVerbatim {
		mode = input.ModeCommand
	}
	i.setSubmissionMode(mode)
	i.mode = modeDraftEditor
}

// openDraftEditor replaces the active input with a canonical structured draft.
// It does not submit.
func (i *inputField) openDraftEditor(text string, cursor int) {
	i.closeSearchIfOpen()
	i.closePickerIfOpen()
	i.enterDraft()
	i.editor.set(text, cursor)
}

// enterDraft switches to the draft editor presentation, keeping the text.
// Without an explicit choice, structured drafts default to Verbatim.
func (i *inputField) enterDraft() {
	if !i.modeExplicit {
		i.submissionMode = input.ModeVerbatim
	}
	i.selected = false
	i.mode = modeDraftEditor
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
	if i.mode != modeDraftEditor && input.RequiresDraftEditor(text) {
		i.enterDraft()
	}
	i.editor.insert(text)
	i.afterEdit(true)
}

// --- Overlay lifecycle helpers ---

func (i *inputField) isOverlay() bool {
	return i.mode == modePickerModal || i.mode == modePickerInline || i.mode == modeSearch
}

func (i *inputField) isPicker() bool {
	return i.mode == modePickerModal || i.mode == modePickerInline
}

func (i *inputField) closePickerIfOpen() {
	if i.isPicker() {
		i.closePicker(false, "")
	}
}

// acceptPicker settles the picker with its highlighted item. In inline
// mode, input naming an item exactly accepts that item, whatever the
// ranking put first, and any other input is replaced by the item (as Tab
// does, without the space). It reports whether it replaced the input.
func (i *inputField) acceptPicker() bool {
	inline := i.mode == modePickerInline
	if inline {
		i.picker.selectValue(i.value())
	}
	item, ok := i.picker.selectedItem()
	if !ok {
		i.closePicker(false, "")
		return false
	}
	replaced := inline && i.value() != item.Value
	if replaced {
		i.setValue(item.Value)
		i.reportChanged()
	}
	i.closePicker(true, item.Value)
	return replaced
}

// previewInline shows the highlighted inline item in the input, so Enter
// submits it and typing continues from it. The picker keeps filtering on
// what was typed, so moving the highlight leaves the list as it is.
func (i *inputField) previewInline() {
	if item, ok := i.picker.selectedItem(); ok && i.value() != item.Value {
		i.setValue(item.Value)
		i.reportChanged()
	}
}

// cancelInline closes the inline picker and puts back what was typed,
// undoing any preview.
func (i *inputField) cancelInline() {
	typed := i.picker.query
	if typed != "" && i.value() != typed {
		i.setValue(typed)
		i.reportChanged()
	}
	i.closePicker(false, "")
}

// closePicker is the single exit path from either picker mode: resets
// the mode, hides the overlay, and settles the Lua callback - fired
// when accepted, cancelled otherwise. Every shown picker must end here
// or its callback is stranded on the session side.
func (i *inputField) closePicker(accepted bool, value string) {
	cb := i.pickerCB
	i.hidePicker()
	i.notify(ui.PickerSelectMsg{CallbackID: cb, Value: value, Accepted: accepted})
}

// hidePicker closes the picker overlay without notifying Session or clobbering
// an active draft editor.
func (i *inputField) hidePicker() {
	if i.isPicker() {
		i.mode = modeNormal
	}
	i.picker.reset()
	i.pickerCB = 0
	i.pickerDismiss = false
}

func (i *inputField) closeSearchIfOpen() {
	if i.mode == modeSearch {
		i.closeSearch(false)
	}
}

// previewSearch centers the output window on the current selection (live
// preview); with no match it restores the pre-search position so a
// query edit that empties the result set snaps back.
func (i *inputField) previewSearch() {
	if i.host == nil {
		return
	}
	m, ok := i.search.selectedMatch()
	i.host.previewSearch(m, ok)
}

// closeSearch is the single exit path from search mode: resets the
// mode, hides the overlay, and settles the output window exactly once -
// committed (stay at the match) or cancelled (restore the snapshot).
func (i *inputField) closeSearch(accepted bool) {
	i.hideSearch()
	if i.host == nil {
		return
	}
	if accepted {
		i.host.commitSearch()
	} else {
		i.host.cancelSearch()
	}
}

// hideSearch closes the search overlay. Query and match state persist
// in the widget for the next showSearch.
func (i *inputField) hideSearch() {
	if i.mode == modeSearch {
		i.mode = modeNormal
	}
}

func (i *inputField) notify(ev ui.UIEvent) {
	if i.host != nil {
		i.host.notifySession(ev)
	}
}
