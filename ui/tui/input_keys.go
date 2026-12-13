package tui

import (
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// inlinePickerLocalKeys are navigation keys the inline picker handles
// itself instead of forwarding to Lua binds.
var inlinePickerLocalKeys = map[string]bool{
	"up":    true,
	"down":  true,
	"tab":   true,
	"enter": true,
}

// --- Entry points ---

// handleKey routes key presses.
//
// Cancel resolves in every context; modal overlays capture other actions.
// The UI handles editing and asks Session to submit or open the editor.
// Callback bindings go to Session and Lua. Normal input protects text-bearing keys
// while a draft is being typed. The draft editor owns ordinary editing mechanics.
// Unbound scroll keys retain a Go fallback for degraded-core operation.
func (i *inputField) handleKey(msg tea.KeyPressMsg) {
	msg = normalizeNumpadText(msg)
	// Opening command completion mid-word must not turn letters into hotkeys.
	if i.mode == modePickerInline && i.pickerOptions.Prefix != "" && msg.Text != "" {
		i.editInline(msg)
		return
	}
	action := i.inputAction(msg)
	cancel := action == "input.cancel"
	if i.mode == modeDraftEditor && !cancel {
		i.discardPending = false
	}
	// Ctrl+C remains an overlay interrupt; the configured cancel action works
	// in every context, including modal pickers and scrollback search.
	if cancel || (i.isOverlay() && matchesKey(msg, 'c', tea.ModCtrl)) {
		switch i.mode {
		case modePickerModal, modePickerInline:
			i.cancelPicker()
		case modeSearch:
			i.closeSearch(false)
		case modeDraftEditor:
			// Arm on the first cancel and confirm on the second so large drafts
			// never disappear from one accidental keypress.
			if !i.discardPending {
				i.discardPending = true
				return
			}
			i.historyRecall = false
			i.reset()
			i.reportDraftChange(draftTextChanged)
		default:
			oldText, oldCursor := i.value(), i.cursor()
			i.historyRecall = false
			i.reset()
			i.reportInputUpdate(oldText, oldCursor)
		}
		return
	}

	// Other input actions never act on a modal picker or search query.
	if i.mode != modePickerModal && i.mode != modeSearch {
		switch action {
		case "input.command_picker":
			// Publish the edit before requesting choices. Lua never needs to
			// replace the draft, even when more keys arrive before the picker.
			if i.mode == modePickerInline {
				i.editInline(msg)
				return
			}
			i.forwardToInput(msg)
			i.dispatchBind("/")
			return
		case "input.newline":
			// A newline is inserted like a pasted one: it opens the draft
			// editor from the command line, and an inline picker closes only
			// after Lua has seen the new draft.
			i.pasteIntoDraft("\n")
			return
		case "input.submit":
			i.submitInput()
			return
		case "input.open_editor":
			i.closePickerIfOpen()
			i.postInput(ui.OpenEditorMsg{Text: i.value()})
			return
		case "input.toggle_mode":
			i.toggleSubmissionMode()
			i.historyRecall = false
			return
		}
		if i.applyEditAction(action) {
			return
		}
	}

	switch i.mode {
	case modeDraftEditor:
		i.handleDraftEditorKey(msg)
	case modePickerModal:
		i.handleModalKey(msg)
	case modePickerInline:
		i.handleInlineKey(msg)
	case modeSearch:
		i.handleSearchKey(msg)
	default:
		i.handleNormalKey(msg)
	}
}

// handlePaste routes one atomic bracketed-paste payload. It bypasses bind
// dispatch even when the payload is a single printable character.
func (i *inputField) handlePaste(text string) {
	switch i.mode {
	case modePickerModal:
		i.picker.typeText(text)
		return
	case modeSearch:
		i.search.typeText(text)
		i.previewSearch()
		return
	}
	i.pasteIntoDraft(text)
}

// selectOlderSearch and selectNewerSearch are the semantic navigation seam
// shared by keyboard and mouse input. Device handlers do not need to forge a
// different device's event or re-enter the full key dispatcher.
func (i *inputField) selectOlderSearch() bool {
	if i.mode != modeSearch {
		return false
	}
	i.search.selectOlder()
	i.previewSearch()
	return true
}

func (i *inputField) selectNewerSearch() bool {
	if i.mode != modeSearch {
		return false
	}
	i.search.selectNewer()
	i.previewSearch()
	return true
}

// --- Mode handlers ---

func (i *inputField) handleDraftEditorKey(msg tea.KeyPressMsg) {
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
	if i.historyRecall {
		// At the top or bottom visual row of an unmodified recalled entry,
		// hand Up/Down back to Lua history navigation.
		switch {
		case matchesKey(msg, tea.KeyUp, 0):
			if i.editor.layout(i.width).cursorRow <= 0 && i.dispatchBind("up") {
				return
			}
		case matchesKey(msg, tea.KeyDown, 0):
			if layout := i.editor.layout(i.width); layout.cursorRow >= len(layout.rows)-1 && i.dispatchBind("down") {
				return
			}
		}
	}

	oldValue := i.value()
	oldCursor := i.cursor()
	if i.handleEditKey(msg) {
		if i.reportInputUpdate(oldValue, oldCursor) {
			i.historyRecall = false
		}
		return
	}

	if physicalModified && i.dispatchBind(physicalKey) {
		return
	}

	// Non-editing chords remain scriptable in draft editor mode. In
	// particular, Ctrl+E reaches the external-editor bind.
	i.dispatchBind(keyToString(msg))
}

func (i *inputField) handleModalKey(msg tea.KeyPressMsg) {
	if info, ok := numpadNavigation(msg); ok {
		msg = info.navigationFallback(msg)
	}
	switch {
	case matchesKey(msg, tea.KeyUp, 0):
		i.picker.selectUp()

	case matchesKey(msg, tea.KeyDown, 0):
		i.picker.selectDown()

	case matchesEnterKey(msg, 0), matchesKey(msg, tea.KeyTab, 0):
		i.acceptPicker()

	case matchesKey(msg, tea.KeyBackspace, 0), matchesKey(msg, tea.KeyBackspace, tea.ModShift):
		i.picker.backspace()

	default:
		if msg.Text != "" {
			i.picker.typeText(msg.Text)
		}
	}
}

func (i *inputField) handleInlineKey(msg tea.KeyPressMsg) {
	// An exact physical numpad bind wins in the inline picker. Without one,
	// the NumLock-off form becomes the local navigation key engraved on it.
	if info, ok := numpadNavigation(msg); ok {
		if i.dispatchBind(keyToString(msg)) {
			return
		}
		msg = info.navigationFallback(msg)
	}
	keyStr := keyToString(msg)
	// Don't send picker navigation keys to Lua - handle them locally
	if !inlinePickerLocalKeys[keyStr] && i.dispatchBind(keyStr) {
		return
	}

	switch {
	case matchesKey(msg, tea.KeyUp, 0):
		i.picker.selectUp()
		return

	case matchesKey(msg, tea.KeyDown, 0):
		i.picker.selectDown()
		return

	case matchesKey(msg, tea.KeyTab, 0):
		result := i.pickerResult()
		if !result.Accepted {
			i.cancelPicker()
			return
		}
		text := input.NormalizeDraftText(result.Value + " ")
		edit := ui.InputChangedMsg{Text: text, Cursor: utf8.RuneCountInString(text), Rev: i.rev}
		if i.postInput(edit, result) {
			i.setValue(text)
			i.hidePicker()
		}
		return

	case matchesEnterKey(msg, 0):
		i.acceptPicker()
		return
	}

	if i.host != nil && i.host.handleScrollKey(msg) {
		return
	}

	i.editInline(msg)
}

func (i *inputField) editInline(msg tea.KeyPressMsg) {
	if i.forwardToInput(msg) {
		i.syncInlineFilter()
	}
}

// handleSearchKey traps all keys while the search overlay is open,
// like the modal picker: bound keys do not dispatch to Lua.
func (i *inputField) handleSearchKey(msg tea.KeyPressMsg) {
	if info, ok := numpadNavigation(msg); ok {
		msg = info.navigationFallback(msg)
	}
	switch {
	case matchesKey(msg, tea.KeyUp, 0):
		i.selectOlderSearch()

	case matchesKey(msg, tea.KeyDown, 0):
		i.selectNewerSearch()

	case matchesEnterKey(msg, 0):
		i.closeSearch(true)

	case matchesKey(msg, tea.KeyBackspace, 0), matchesKey(msg, tea.KeyBackspace, tea.ModShift):
		i.search.backspace()
		i.previewSearch()

	default:
		if msg.Text != "" {
			i.search.typeText(msg.Text)
			i.previewSearch()
		}
	}
}

func (i *inputField) handleNormalKey(msg tea.KeyPressMsg) {
	// A NumLock-off physical bind gets first refusal. If there is no such
	// bind, route the key through its ordinary navigation meaning, including
	// any Lua bind on that base key.
	if info, ok := numpadNavigation(msg); ok {
		if i.tryNormalBind(msg) {
			return
		}
		msg = info.navigationFallback(msg)
	}
	if i.tryNormalBind(msg) {
		return
	}
	// Unbound scroll keys: Go fallback (keeps degraded mode scrollable)
	if i.host != nil && i.host.handleScrollKey(msg) {
		return
	}

	i.forwardToInput(msg)
}

// --- Shared helpers ---

// Exact bindings win. An unbound numpad key falls back to Bubble Tea's
// collapsed name, so keypad Enter shares ordinary Enter; every other key has
// only its keyToString name. Printable actions obey the same typing
// protection as callbacks.
func (i *inputField) inputAction(msg tea.KeyPressMsg) string {
	msg.Mod &= keyModifiers
	if msg.Text != "" && (i.mode == modeDraftEditor ||
		(i.mode == modeNormal && i.value() != "" && !i.selected)) {
		return ""
	}
	binding, found := i.keys[keyToString(msg)]
	if _, numpad := numpadKey(msg); !found && numpad {
		if isEnterKey(msg) {
			msg.Code = tea.KeyEnter
			msg.BaseCode = 0
		}
		binding = i.keys[msg.Keystroke()]
	}
	if !binding.Enabled {
		return ""
	}
	return binding.Action
}

// applyEditAction runs a named editing action on the widget. These edits
// stay in the UI instead of round-tripping through Lua, so a held key always
// edits the text on screen.
func (i *inputField) applyEditAction(action string) bool {
	if action != "input.delete_word" && action != "input.word_left" && action != "input.word_right" {
		return false
	}
	wasInline := i.mode == modePickerInline
	oldValue, oldCursor := i.value(), i.cursor()
	i.selected = false
	switch action {
	case "input.delete_word":
		i.editor.deleteWordBack()
		i.afterEdit(true)
	case "input.word_left":
		i.editor.wordLeft()
		i.scrollToCursor()
	case "input.word_right":
		i.editor.wordRight()
		i.scrollToCursor()
	}
	if i.reportInputUpdate(oldValue, oldCursor) {
		i.historyRecall = false
		if wasInline {
			i.syncInlineFilter()
		}
	}
	return true
}

// submitInput transfers the current submission and its following draft as one
// event, then applies that same transition locally only after Session accepts
// ownership.
func (i *inputField) submitInput() {
	submission := input.Submission{Text: i.value(), Mode: i.submissionMode}
	keep := i.keepOnSubmit && submission.Mode == input.ModeCommand && submission.Text != ""
	nextDraft := ""
	if keep {
		nextDraft = submission.Text
	}
	// Hand off the text and its following draft together. If Session cannot
	// accept them, leave the draft editor untouched so the user can try again.
	msg := ui.InputSubmittedMsg{Submission: submission, NextDraft: nextDraft, Rev: i.rev}
	if i.mode == modePickerInline {
		if !i.postInput(i.pickerResult(), msg) {
			return
		}
		i.hidePicker()
	} else if !i.postInput(msg) {
		return
	}
	i.historyRecall = false
	if keep {
		// zMUD-style keep: the sent command stays in the line, selected,
		// so Enter resends it and typing replaces it. The accepted submission
		// already carries this post-submit draft to Session.
		i.selectAll()
		i.cursorEnd()
		return
	}
	i.reset()
}

func (i *inputField) pasteIntoDraft(text string) {
	i.historyRecall = false
	oldValue := i.value()
	oldCursor := i.cursor()
	wasInline := i.mode == modePickerInline

	i.insertPaste(text)
	i.reportInputUpdate(oldValue, oldCursor)

	if i.mode == modeDraftEditor {
		// InputChangedMsg is deliberately emitted before the callback so
		// Lua observes the newly pasted draft when cancellation runs.
		if wasInline {
			i.cancelPicker()
		}
		return
	}
	if wasInline {
		i.syncInlineFilter()
	}
}

// syncInlineFilter re-filters the inline picker after the input
// changed; closes it when the input is cleared, or - for pickers that
// opted in via dismiss_on_space - once the user types a space and moves
// on to arguments.
func (i *inputField) syncInlineFilter() {
	val := i.value()
	if !matchesPickerDraft(i.pickerOptions, val) {
		i.cancelPicker()
		return
	}
	i.picker.filter(val)
}

// tryNormalBind applies normal mode's typing-safety rule. Text-bearing
// keys dispatch only when the draft is empty or selected; non-text keys can
// remain useful as movement binds while a command is being edited.
func (i *inputField) tryNormalBind(msg tea.KeyPressMsg) bool {
	if msg.Text != "" && i.value() != "" && !i.selected {
		return false
	}
	return i.dispatchBind(keyToString(msg))
}

// dispatchBind sends key to Session if it exists in the current bind snapshot.
func (i *inputField) dispatchBind(key string) bool {
	if key == "" || !i.keys.Has(key) {
		return false
	}
	i.postInput(ui.ExecuteBindMsg(key))
	return true
}

// forwardToInput passes an editing key to the editor and reports
// the resulting text or cursor change to the session. Returns true if
// the text changed.
func (i *inputField) forwardToInput(msg tea.KeyPressMsg) bool {
	oldValue := i.value()
	oldCursor := i.cursor()
	i.handleEditKey(msg)
	return i.reportInputUpdate(oldValue, oldCursor)
}

// reportInputUpdate reports the current value/cursor relative to a snapshot.
// It returns true when text changed.
func (i *inputField) reportInputUpdate(oldValue string, oldCursor int) bool {
	newValue := i.value()
	newCursor := i.cursor()
	if newValue != oldValue {
		i.reportDraftChange(draftTextChanged)
		return true
	}
	if newCursor != oldCursor {
		i.reportDraftChange(draftCursorChanged)
	}
	return false
}

func (i *inputField) reportDraftChange(change draftChange) {
	if i.host != nil {
		i.host.draftChanged(change)
	}
}

func (i *inputField) draftEvent(change draftChange) ui.UIEvent {
	if change == draftTextChanged {
		return ui.InputChangedMsg{Text: i.value(), Cursor: i.cursor(), Rev: i.rev}
	}
	return ui.CursorMovedMsg{Cursor: i.cursor(), Rev: i.rev}
}
