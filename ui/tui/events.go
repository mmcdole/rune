package tui

import "github.com/mmcdole/rune/ui"

// Text reports include the cursor, so they supersede cursor-only reports.
type draftChange uint8

const (
	draftUnchanged draftChange = iota
	draftCursorChanged
	draftTextChanged
)

// sessionEvents is the only sender on Session's buffered event channel.
// It records only accepted values so the next tick can retry failed reports.
type sessionEvents struct {
	out chan<- ui.UIEvent

	size             ui.WindowSizeChangedMsg
	outputSize       ui.OutputSizeChangedMsg
	searching        bool
	scroll           ui.ScrollStateChangedMsg
	pendingDraft     draftChange
	cancelledPickers []int
}

// postInput sends a whole action or leaves it to the user to retry. Once
// it fits, the only concurrent change possible is Session freeing more space.
func (e *sessionEvents) postInput(size ui.WindowSizeChangedMsg, in *inputField, action ...ui.UIEvent) bool {
	if !e.reportInput(size, in) || cap(e.out)-len(e.out) < len(action) {
		return false
	}
	for _, event := range action {
		e.out <- event
	}
	return true
}

// flush retries pending reports after a frame. Picker cleanup can wait
// behind user actions. Output size and scroll state must follow the frame
// the user sees.
func (e *sessionEvents) flush(size ui.WindowSizeChangedMsg, in *inputField, outputSize ui.OutputSizeChangedMsg, scroll ui.ScrollStateChangedMsg) bool {
	if !e.reportInput(size, in) {
		return false
	}
	for len(e.cancelledPickers) > 0 {
		if !e.tryPost(ui.PickerSelectMsg{CallbackID: e.cancelledPickers[0]}) {
			return false
		}
		e.cancelledPickers = e.cancelledPickers[1:]
	}
	e.cancelledPickers = nil
	if outputSize != e.outputSize {
		if !e.tryPost(outputSize) {
			return false
		}
		e.outputSize = outputSize
	}
	if scroll != e.scroll {
		if !e.tryPost(scroll) {
			return false
		}
		e.scroll = scroll
	}
	return true
}

func (e *sessionEvents) cancelPicker(id int) {
	if len(e.cancelledPickers) == 0 && e.tryPost(ui.PickerSelectMsg{CallbackID: id}) {
		return
	}
	e.cancelledPickers = append(e.cancelledPickers, id)
}

func (e *sessionEvents) draftChanged(size ui.WindowSizeChangedMsg, in *inputField, change draftChange) {
	if e.pendingDraft != draftTextChanged {
		e.pendingDraft = change
	}
	e.reportInput(size, in)
}

// A text replacement supersedes the entire pending edit. A cursor push
// keeps unsent text and reports it with the new position and revision.
func (e *sessionEvents) supersede(change draftChange) {
	if change == draftTextChanged || e.pendingDraft == draftCursorChanged {
		e.pendingDraft = draftUnchanged
	}
}

// Lua draft hooks can read window size and search activity.
func (e *sessionEvents) reportInput(size ui.WindowSizeChangedMsg, in *inputField) bool {
	if !e.reportState(size, in.mode == modeSearch) {
		return false
	}
	if e.pendingDraft == draftUnchanged {
		return true
	}
	// Avoid materializing a large draft until there's room to send it.
	if cap(e.out) > 0 && len(e.out) == cap(e.out) {
		return false
	}
	if !e.tryPost(in.draftEvent(e.pendingDraft)) {
		return false
	}
	e.pendingDraft = draftUnchanged
	return true
}

func (e *sessionEvents) reportState(size ui.WindowSizeChangedMsg, searching bool) bool {
	if size != e.size {
		if !e.tryPost(size) {
			return false
		}
		e.size = size
	}
	if searching != e.searching {
		if !e.tryPost(ui.SearchStateChangedMsg(searching)) {
			return false
		}
		e.searching = searching
	}
	return true
}

func (e *sessionEvents) tryPost(event ui.UIEvent) bool {
	select {
	case e.out <- event:
		return true
	default:
		return false
	}
}
