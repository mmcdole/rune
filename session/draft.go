package session

import "github.com/mmcdole/rune/input"

// draftState mirrors UI edits while preserving newer edits made by Lua.
type draftState struct {
	text         string
	cursor       int    // UTF-8 byte offset exposed to Lua
	rev          uint64 // last session edit, including cursor moves
	textRev      uint64 // last session text replacement
	pushedCursor int    // rune offset sent to the editor
}

// applyUIDraft mirrors a UI edit unless Session has since replaced the text.
// A cursor-only push still applies to the incoming text. Use the same rune
// position the editor received, even if the byte offset changes.
func (s *Session) applyUIDraft(rev uint64, text string, cursor int) bool {
	if rev < s.draft.textRev {
		return false
	}
	if rev < s.draft.rev {
		cursor = input.RuneCursorToByte(text, s.draft.pushedCursor)
	}
	s.draft.text = text
	s.draft.cursor = cursor
	return true
}

// setInput applies an ordinary edit unless history supplies an explicit mode.
// Even equal text can reset the cursor or change the mode.
func (s *Session) setInput(text string, mode *input.SubmissionMode) {
	text = input.NormalizeDraftText(text)
	changed := text != s.draft.text
	s.draft.rev++
	s.draft.textRev = s.draft.rev
	s.draft.text = text
	s.draft.cursor = len(text)
	if mode == nil {
		s.ui.SetInput(text, s.draft.rev)
	} else {
		s.ui.SetInputSubmission(input.Submission{Text: text, Mode: *mode}, s.draft.rev)
	}
	// An observer can replace the draft again before this call returns.
	if changed {
		s.engine.NotifyDraftChanged(text)
	}
}

// setInputCursor clamps a UTF-8 byte offset from Lua and forwards the
// corresponding rune offset to the UI.
func (s *Session) setInputCursor(pos int) {
	pos = input.ClampByteCursor(s.draft.text, pos)
	s.draft.cursor = pos
	s.draft.rev++
	s.draft.pushedCursor = input.ByteCursorToRune(s.draft.text, pos)
	s.ui.SetInputCursor(s.draft.pushedCursor, s.draft.rev)
}
