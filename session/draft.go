package session

import "github.com/mmcdole/rune/input"

// applyUIDraft mirrors a UI edit unless Session has since replaced the text.
// A cursor-only push still applies to the incoming text. Use the same rune
// position the editor received, even if the byte offset changes.
func (s *Session) applyUIDraft(rev uint64, text string, cursor int) bool {
	if rev < s.inputTextRev {
		return false
	}
	if rev < s.inputRev {
		cursor = input.RuneCursorToByte(text, s.pushedCursor)
	}
	s.currentInput = text
	s.currentCursor = cursor
	return true
}

// setInput applies an ordinary edit unless history supplies an explicit mode.
// Even equal text can reset the cursor or change the mode.
func (s *Session) setInput(text string, mode *input.SubmissionMode) {
	text = input.NormalizeDraftText(text)
	changed := text != s.currentInput
	s.inputRev++
	s.inputTextRev = s.inputRev
	s.currentInput = text
	s.currentCursor = len(text)
	if mode == nil {
		s.ui.SetInput(text, s.inputRev)
	} else {
		s.ui.SetInputSubmission(input.Submission{Text: text, Mode: *mode}, s.inputRev)
	}
	// An observer can replace the draft again before this call returns.
	if changed {
		s.engine.NotifyDraftChanged(text)
	}
}

// setInputCursor clamps a UTF-8 byte offset from Lua and forwards the
// corresponding rune offset to the UI.
func (s *Session) setInputCursor(pos int) {
	pos = input.ClampByteCursor(s.currentInput, pos)
	s.currentCursor = pos
	s.inputRev++
	s.pushedCursor = input.ByteCursorToRune(s.currentInput, pos)
	s.ui.SetInputCursor(s.pushedCursor, s.inputRev)
}
