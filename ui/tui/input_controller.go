package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// inputMode represents the current input handling mode.
type inputMode int

const (
	modeNormal       inputMode = iota // Standard text input
	modeDraftEditor                   // Lossless structured-text input
	modePickerModal                   // Modal picker traps all keys
	modePickerInline                  // Inline picker filters based on input
	modeSearch                        // Scrollback-search overlay traps all keys
)

// inputHost is the controller's connection to the owning model. Input routing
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

// inputController owns input transitions and Session effects:
// the active picker's Lua callback, and the invariant that every path
// out of a picker mode resets the mode, hides the overlay, and settles
// the callback (exactly one PickerSelectMsg per shown picker). It also
// reports user edits so Session can keep its draft mirror aligned.
type inputController struct {
	input *inputField

	// Picker callbacks belong to the Session contract, not the widget.
	pickerCB      int  // Lua callback ID to settle on close
	pickerDismiss bool // close inline picker once input contains a space
	historyRecall bool // unmodified draft restored from history
	keepOnSubmit  bool // keep_input: keep the sent command selected

	// rev is the latest Session edit applied here. Draft reports carry it so
	// Session can discard reports that edit already replaced.
	rev uint64

	host inputHost
}

// mode derives routing from the active widget, never a second mutable state.
func (c *inputController) mode() inputMode {
	switch c.input.overlay {
	case overlaySearch:
		return modeSearch
	case overlayPickerInline:
		return modePickerInline
	case overlayPickerModal:
		return modePickerModal
	}
	if c.input.draft {
		return modeDraftEditor
	}
	return modeNormal
}

// handleKey routes key presses.
//
// Cancel resolves in every context; modal overlays capture other actions.
// The UI handles editing and asks Session to submit or open the editor.
// Callback bindings go to Session and Lua. Normal input protects text-bearing keys
// while a draft is being typed. The draft editor owns ordinary editing mechanics.
// Unbound scroll keys retain a Go fallback for degraded-core operation.
func (c *inputController) handleKey(msg tea.KeyPressMsg) {
	msg = normalizeNumpadText(msg)
	mode := c.mode()
	action := c.inputAction(msg)
	cancel := action == "input.cancel"
	if mode == modeDraftEditor && !cancel {
		c.input.continueEditing()
	}
	// Ctrl+C remains an overlay interrupt; the configured cancel action works
	// in every context, including modal pickers and scrollback search.
	if cancel || (c.input.overlay != overlayNone && matchesKey(msg, 'c', tea.ModCtrl)) {
		switch mode {
		case modePickerModal, modePickerInline:
			c.closePicker(false, "")
		case modeSearch:
			c.closeSearch(false)
		case modeDraftEditor:
			if c.input.confirmDiscard() {
				c.cancelDraft()
			}
		default:
			oldText, oldCursor := c.input.value(), c.input.position()
			c.historyRecall = false
			c.input.reset()
			c.reportInputUpdate(oldText, oldCursor)
		}
		return
	}

	// Other input actions never act on a modal picker or search query.
	if mode != modePickerModal && mode != modeSearch {
		switch action {
		case "input.newline":
			// A newline is inserted like a pasted one: it opens the draft
			// editor from the command line, and an inline picker closes only
			// after Lua has seen the new draft.
			c.pasteIntoDraft("\n")
			return
		case "input.submit":
			if mode == modePickerInline {
				// Enter accepts the highlighted completion before submitting.
				c.acceptPicker()
			}
			c.submitInput()
			return
		case "input.open_editor":
			c.closePickerIfOpen()
			c.host.notifySession(ui.OpenEditorMsg{Text: c.input.value()})
			return
		case "input.toggle_mode":
			c.closePickerIfOpen()
			c.input.toggleSubmissionMode()
			c.historyRecall = false
			return
		}
		if c.applyEditAction(action) {
			return
		}
	}

	switch mode {
	case modeDraftEditor:
		c.handleDraftEditorKey(msg)
	case modePickerModal:
		c.handleModalKey(msg)
	case modePickerInline:
		c.handleInlineKey(msg)
	case modeSearch:
		c.handleSearchKey(msg)
	default:
		c.handleNormalKey(msg)
	}
}

// applyEditAction runs a named editing action on the widget. These edits
// stay in the UI instead of round-tripping through Lua, so a held key always
// edits the text on screen.
func (c *inputController) applyEditAction(action string) bool {
	var edit func()
	switch action {
	case "input.delete_word":
		edit = c.input.deleteWordBackward
	case "input.word_left":
		edit = c.input.wordLeft
	case "input.word_right":
		edit = c.input.wordRight
	default:
		return false
	}
	wasInline := c.input.overlay == overlayPickerInline
	oldValue, oldCursor := c.input.value(), c.input.position()
	edit()
	if c.reportInputUpdate(oldValue, oldCursor) {
		c.historyRecall = false
		if wasInline {
			c.syncInlineFilter()
		}
	}
	return true
}

// reportChanged reports a user edit, which runs Session's draft observers.
func (c *inputController) reportChanged() {
	c.host.notifySession(ui.InputChangedMsg{Text: c.input.value(), Cursor: c.input.position(), Rev: c.rev})
}

// setText applies a Session-owned edit, which Session already mirrors. Lua editing
// binds (ctrl+u, ctrl+w) change input while the inline picker is open;
// keep its filter in sync, and close the picker (cancelling its
// callback) when the input is cleared.
func (c *inputController) setText(text string) {
	c.closeSearchIfOpen()
	c.historyRecall = false
	wasInline := c.input.overlay == overlayPickerInline
	c.input.setValue(text)

	if c.input.draft {
		c.closePickerIfOpen()
		return
	}
	if wasInline {
		c.syncInlineFilter()
	}
}

// setSubmission applies a Session-owned history recall.
// Unlike setText, an explicit command entry exits sticky draft editor mode, while
// verbatim is forced even for one safe, non-empty physical line.
func (c *inputController) setSubmission(submission input.Submission) {
	c.closeSearchIfOpen()
	c.historyRecall = true
	c.input.reset()
	c.input.setSubmissionMode(submission.Mode)

	if submission.Mode == input.ModeVerbatim {
		c.input.openDraftEditor(submission.Text, len(submission.Text))
	} else {
		c.input.setValue(submission.Text)
	}

	c.closePickerIfOpen()
}

// tryNormalBind applies normal mode's typing-safety rule. Text-bearing
// keys dispatch only when the draft is empty or selected; non-text keys can
// remain useful as movement binds while a command is being edited.
func (c *inputController) tryNormalBind(msg tea.KeyPressMsg) bool {
	key := keyToString(msg)
	if key == "" || !c.input.keys.Has(key) {
		return false
	}
	if msg.Text != "" && c.input.value() != "" && !c.input.selected {
		return false
	}
	c.host.notifySession(ui.ExecuteBindMsg(key))
	return true
}

func (c *inputController) handleNormalKey(msg tea.KeyPressMsg) {
	// A NumLock-off physical bind gets first refusal. If there is no such
	// bind, route the key through its ordinary navigation meaning, including
	// any Lua bind on that base key.
	if info, ok := numpadNavigation(msg); ok {
		if c.tryNormalBind(msg) {
			return
		}
		msg = info.navigationFallback(msg)
	}
	if c.tryNormalBind(msg) {
		return
	}
	// Unbound scroll keys: Go fallback (keeps degraded mode scrollable)
	if c.host.handleScrollKey(msg) {
		return
	}

	c.forwardToInput(msg)
}

func (c *inputController) handleDraftEditorKey(msg tea.KeyPressMsg) {
	// The draft editor owns editing mechanics. Give NumLock-off keypad keys their
	// semantic navigation meaning first, but retain the physical name so an
	// unconsumed modified chord can still be delegated to Lua.
	physicalKey := ""
	physicalModified := false
	if info, ok := numpadNavigation(msg); ok {
		physicalKey = keyToString(msg)
		physicalModified = msg.Mod&keyModifiers != 0
		msg = info.navigationFallback(msg)
	}
	if c.historyRecall {
		key := ""
		delta := 0
		switch {
		case matchesKey(msg, tea.KeyUp, 0):
			key, delta = "up", -1
		case matchesKey(msg, tea.KeyDown, 0):
			key, delta = "down", 1
		}
		if key != "" && !c.input.canMoveDraftEditorVertically(delta) && c.input.keys.Has(key) {
			c.host.notifySession(ui.ExecuteBindMsg(key))
			return
		}
	}

	oldValue := c.input.value()
	oldCursor := c.input.position()
	if c.input.handleKey(msg) {
		if c.reportInputUpdate(oldValue, oldCursor) {
			c.historyRecall = false
		}
		return
	}

	if physicalModified && physicalKey != "" && c.input.keys.Has(physicalKey) {
		c.host.notifySession(ui.ExecuteBindMsg(physicalKey))
		return
	}

	// Non-editing chords remain scriptable in draft editor mode. In
	// particular, Ctrl+E reaches the external-editor bind.
	if keyStr := keyToString(msg); keyStr != "" && c.input.keys.Has(keyStr) {
		c.host.notifySession(ui.ExecuteBindMsg(keyStr))
	}
}

// handlePaste routes one atomic bracketed-paste payload. It bypasses bind
// dispatch even when the payload is a single printable character.
func (c *inputController) handlePaste(text string) {
	switch c.input.overlay {
	case overlayPickerModal:
		c.input.picker.filter(c.input.picker.query + text)
		return
	case overlaySearch:
		c.input.search.typeRunes([]rune(text))
		c.previewSearch()
		return
	}
	c.pasteIntoDraft(text)
}

func (c *inputController) pasteIntoDraft(text string) {
	c.historyRecall = false
	oldValue := c.input.value()
	oldCursor := c.input.position()
	wasInline := c.input.overlay == overlayPickerInline

	c.input.insertPaste(text)
	c.reportInputUpdate(oldValue, oldCursor)

	if c.input.draft {
		// InputChangedMsg is deliberately emitted before the callback so
		// Lua observes the newly pasted draft when cancellation runs.
		c.closePickerIfOpen()
		return
	}
	if wasInline {
		c.syncInlineFilter()
	}
}

func (c *inputController) cancelDraft() {
	c.historyRecall = false
	c.input.reset()
	c.reportChanged()
}

// Exact bindings win. An unbound numpad key falls back to Bubble Tea's
// collapsed name, so keypad Enter shares ordinary Enter; every other key has
// only its keyToString name. Printable actions obey the same typing
// protection as callbacks.
func (c *inputController) inputAction(msg tea.KeyPressMsg) string {
	msg.Mod &= keyModifiers
	mode := c.mode()
	if msg.Text != "" && (mode == modeDraftEditor ||
		(mode == modeNormal && c.input.value() != "" && !c.input.selected)) {
		return ""
	}
	binding, found := c.input.keys[keyToString(msg)]
	if _, numpad := numpadKey(msg); !found && numpad {
		if isEnterKey(msg) {
			msg.Code = tea.KeyEnter
			msg.BaseCode = 0
		}
		binding = c.input.keys[msg.Keystroke()]
	}
	if !binding.Enabled {
		return ""
	}
	return binding.Action
}

// forwardToInput passes an editing key to the input and reports
// the resulting text or cursor change to the session. Returns true if
// the text changed.
func (c *inputController) forwardToInput(msg tea.KeyPressMsg) bool {
	oldValue := c.input.value()
	oldCursor := c.input.position()
	c.input.handleKey(msg)
	return c.reportInputUpdate(oldValue, oldCursor)
}

// reportInputUpdate reports the current value/cursor relative to a snapshot.
// It returns true when text changed.
func (c *inputController) reportInputUpdate(oldValue string, oldCursor int) bool {
	newValue := c.input.value()
	newCursor := c.input.position()
	if newValue != oldValue {
		c.reportChanged()
		return true
	}
	if newCursor != oldCursor {
		c.host.notifySession(ui.CursorMovedMsg{Cursor: newCursor, Rev: c.rev})
	}
	return false
}

// setKeepOnSubmit applies the pushed keep_input preference.
// Turning it off releases the keep-input selection without clearing the draft.
func (c *inputController) setKeepOnSubmit(on bool) {
	c.keepOnSubmit = on
	if !on {
		c.input.deselect()
	}
}

// submitInput transfers the current submission and its following draft as one
// event, then applies that same transition locally only after Session accepts
// ownership.
func (c *inputController) submitInput() {
	submission := input.Submission{Text: c.input.value(), Mode: c.input.submissionMode}
	keep := c.keepOnSubmit && submission.Mode == input.ModeCommand && submission.Text != ""
	nextDraft := ""
	if keep {
		nextDraft = submission.Text
	}
	// Hand off the text and its following draft together. If Session cannot
	// accept them, leave the draft editor untouched so the user can try again.
	if !c.host.submit(ui.InputSubmittedMsg{Submission: submission, NextDraft: nextDraft}) {
		return
	}
	c.historyRecall = false
	if keep {
		// zMUD-style keep: the sent command stays in the line, selected,
		// so Enter resends it and typing replaces it. The accepted submission
		// already carries this post-submit draft to Session.
		c.input.selectAll()
		c.input.cursorEnd()
		return
	}
	c.input.reset()
}

// --- Picker overlay ---

// showPicker enters the requested picker mode and records the callback
// to settle when the picker closes.
func (c *inputController) showPicker(opts ui.PickerOptions) {
	// Completion/history pickers are single-line concepts. If a script
	// asks for one while a structured draft is active, settle its callback
	// immediately instead of layering conflicting input modes.
	if c.input.draft {
		c.host.notifySession(ui.PickerSelectMsg{CallbackID: opts.CallbackID, Accepted: false})
		return
	}
	// Picker and search overlays are mutually exclusive; the newcomer
	// wins, the open search settles as cancelled.
	c.closeSearchIfOpen()
	c.closePickerIfOpen()

	c.pickerCB = opts.CallbackID
	c.pickerDismiss = opts.DismissOnSpace
	c.input.showPicker(opts)
}

func (c *inputController) closePickerIfOpen() {
	if c.input.overlay == overlayPickerModal || c.input.overlay == overlayPickerInline {
		c.closePicker(false, "")
	}
}

func (c *inputController) acceptPicker() {
	if item, ok := c.input.picker.selectedItem(); ok {
		c.closePicker(true, item.Value)
	} else {
		c.closePicker(false, "")
	}
}

// closePicker is the single exit path from either picker mode: resets
// the mode, hides the overlay, and settles the Lua callback - fired
// when accepted, cancelled otherwise. Every shown picker must end here
// or its callback is stranded on the session side.
func (c *inputController) closePicker(accepted bool, value string) {
	c.input.hidePicker()
	c.host.notifySession(ui.PickerSelectMsg{CallbackID: c.pickerCB, Value: value, Accepted: accepted})
	c.pickerCB = 0
	c.pickerDismiss = false
}

// inlinePickerLocalKeys are navigation keys the inline picker handles
// itself instead of forwarding to Lua binds.
var inlinePickerLocalKeys = map[string]bool{
	"up":    true,
	"down":  true,
	"tab":   true,
	"enter": true,
}

func (c *inputController) handleInlineKey(msg tea.KeyPressMsg) {
	// An exact physical numpad bind wins in the inline picker. Without one,
	// the NumLock-off form becomes the local navigation key engraved on it.
	if info, ok := numpadNavigation(msg); ok {
		if key := keyToString(msg); key != "" && c.input.keys.Has(key) {
			c.host.notifySession(ui.ExecuteBindMsg(key))
			return
		}
		msg = info.navigationFallback(msg)
	}
	keyStr := keyToString(msg)
	// Don't send picker navigation keys to Lua - handle them locally
	if keyStr != "" && c.input.keys.Has(keyStr) && !inlinePickerLocalKeys[keyStr] {
		c.host.notifySession(ui.ExecuteBindMsg(keyStr))
		return
	}

	switch {
	case matchesKey(msg, tea.KeyUp, 0):
		c.input.picker.selectUp()
		return

	case matchesKey(msg, tea.KeyDown, 0):
		c.input.picker.selectDown()
		return

	case matchesKey(msg, tea.KeyTab, 0):
		if item, ok := c.input.picker.selectedItem(); ok {
			c.input.setValue(item.Value + " ")
			// Report the completed text before the selection fires so
			// the session's input state is fresh inside the callback.
			c.reportChanged()
			c.closePicker(true, item.Value)
		} else {
			c.closePicker(false, "")
		}
		return

	case matchesEnterKey(msg, 0):
		c.acceptPicker()
		return
	}

	if c.host.handleScrollKey(msg) {
		return
	}

	if c.forwardToInput(msg) {
		c.syncInlineFilter()
	}
}

func (c *inputController) handleModalKey(msg tea.KeyPressMsg) {
	if info, ok := numpadNavigation(msg); ok {
		msg = info.navigationFallback(msg)
	}
	switch {
	case matchesKey(msg, tea.KeyUp, 0):
		c.input.picker.selectUp()

	case matchesKey(msg, tea.KeyDown, 0):
		c.input.picker.selectDown()

	case matchesEnterKey(msg, 0), matchesKey(msg, tea.KeyTab, 0):
		c.acceptPicker()

	case matchesKey(msg, tea.KeyBackspace, 0), matchesKey(msg, tea.KeyBackspace, tea.ModShift):
		query := []rune(c.input.picker.query)
		if len(query) > 0 {
			c.input.picker.filter(string(query[:len(query)-1]))
		}

	default:
		if msg.Text != "" {
			c.input.picker.filter(c.input.picker.query + msg.Text)
		}
	}
}

// syncInlineFilter re-filters the inline picker after the input
// changed; closes it when the input is cleared, or - for pickers that
// opted in via dismiss_on_space - once the user types a space and moves
// on to arguments.
func (c *inputController) syncInlineFilter() {
	val := c.input.value()
	if val == "" || (c.pickerDismiss && strings.ContainsRune(val, ' ')) {
		c.closePicker(false, "")
		return
	}
	c.input.picker.filter(val)
}

// --- Search overlay ---

// showSearch opens the scrollback-search overlay. Unlike the picker
// there is no callback to settle, so refusing while a structured draft
// is active is a plain no-op. An open picker settles first: overlays
// are mutually exclusive and the newcomer wins.
func (c *inputController) showSearch(opts ui.SearchOptions) {
	if c.input.draft {
		return
	}
	c.closePickerIfOpen()
	if c.input.overlay != overlaySearch {
		scope := c.host.openSearch()
		c.input.showSearch(opts.Query, scope)
	} else {
		c.input.search.reopen(opts.Query)
	}
	c.previewSearch()
}

func (c *inputController) closeSearchIfOpen() {
	if c.input.overlay == overlaySearch {
		c.closeSearch(false)
	}
}

// handleSearchKey traps all keys while the search overlay is open,
// like the modal picker: bound keys do not dispatch to Lua.
func (c *inputController) handleSearchKey(msg tea.KeyPressMsg) {
	if info, ok := numpadNavigation(msg); ok {
		msg = info.navigationFallback(msg)
	}
	switch {
	case matchesKey(msg, tea.KeyUp, 0):
		c.selectOlderSearch()

	case matchesKey(msg, tea.KeyDown, 0):
		c.selectNewerSearch()

	case matchesEnterKey(msg, 0):
		c.closeSearch(true)

	case matchesKey(msg, tea.KeyBackspace, 0), matchesKey(msg, tea.KeyBackspace, tea.ModShift):
		c.input.search.backspace()
		c.previewSearch()

	default:
		if msg.Text != "" {
			c.input.search.typeRunes([]rune(msg.Text))
			c.previewSearch()
		}
	}
}

// selectOlderSearch and selectNewerSearch are the semantic navigation seam
// shared by keyboard and mouse input. Device handlers do not need to forge a
// different device's event or re-enter the full key dispatcher.
func (c *inputController) selectOlderSearch() bool {
	if c.input.overlay != overlaySearch {
		return false
	}
	c.input.search.selectOlder()
	c.previewSearch()
	return true
}

func (c *inputController) selectNewerSearch() bool {
	if c.input.overlay != overlaySearch {
		return false
	}
	c.input.search.selectNewer()
	c.previewSearch()
	return true
}

// previewSearch centers the output window on the current selection (live
// preview); with no match it restores the pre-search position so a
// query edit that empties the result set snaps back.
func (c *inputController) previewSearch() {
	m, ok := c.input.search.selectedMatch()
	c.host.previewSearch(m, ok)
}

// closeSearch is the single exit path from search mode: resets the
// mode, hides the overlay, and settles the output window exactly once -
// committed (stay at the match) or cancelled (restore the snapshot).
func (c *inputController) closeSearch(accepted bool) {
	c.input.hideSearch()
	if accepted {
		c.host.commitSearch()
	} else {
		c.host.cancelSearch()
	}
}
