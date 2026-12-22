package session

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

const historyLimit = 10000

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

// submit owns one accepted submission: update the draft, finish the prompt,
// then process each line through history expansion, input hooks, echo, and
// execution. Only the surviving lines become one grouped history entry.
func (s *Session) submit(event ui.InputSubmittedMsg) {
	// Store the draft left after Enter. Finish the server prompt before any
	// draft callback can print output or send another command.
	draftChanged := s.draft.text != event.NextDraft
	// A picker callback may have replaced the draft since Enter. Keep that
	// replacement while still executing the original submission.
	applied := s.applyUIDraft(event.Rev, event.NextDraft, len(event.NextDraft))
	s.finishPartialLine()

	// Draft notification and all submitted lines share one execution budget.
	finish := s.engine.BeginExecution()
	var executionErr error
	defer func() {
		if err := finish(executionErr); err != nil {
			s.printLocal(text.Red("[Error] " + err.Error()))
		}
	}()
	if applied && draftChanged {
		s.engine.NotifyDraftChanged(event.NextDraft)
	}

	submission := event.Submission
	if submission.Mode == input.ModeCommand && !input.ValidCommandText(submission.Text) {
		s.printLocal(text.Red("[WARNING] Input not run - invalid command text"))
		return
	}

	var history []string
	executionErr = s.runInputLines(submission.Lines(), submission.Mode, func(line string, hidden bool) {
		if hidden {
			return
		}
		history = append(history, line)
		if styled, show := s.engine.OnInputEcho(line); show {
			s.ui.Print(text.SanitizeDisplay(styled))
		}
		s.recordControlEntry(ctl.KindSend, line)
	})
	// Save the surviving lines together, so Up recalls one submitted block.
	// Waiting until now also keeps this entry out of its own history expansion.
	if len(history) > 0 {
		s.addHistorySubmission(input.Submission{Text: strings.Join(history, "\n"), Mode: submission.Mode})
	}
}

// runInputLines processes keyboard and normal IPC submissions in the caller's
// execution budget. The caller handles echo and bookkeeping after rewrites
// and before dispatch, which may already have effects when it fails.
func (s *Session) runInputLines(lines []string, mode input.SubmissionMode, beforeExecute func(text string, hidden bool)) error {
	for index, authored := range lines {
		if s.ctx.Err() != nil {
			break
		}
		// While the server hides input (a password prompt), the line is
		// neither echoed nor remembered, and input hooks are told so.
		hidden := !s.protocol.LocalEchoEnabled()
		// Expand history, then let input hooks rewrite or consume this line.
		line, keep, err := s.engine.ProcessSubmittedLine(input.Line{Text: authored, Mode: mode}, hidden)
		if err != nil {
			err = fmt.Errorf("input line %d: %w", index+1, err)
			// A bad line can be skipped; an expired budget stops the whole submission.
			if errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			s.engine.NotifyError(err.Error())
			continue
		}
		if !keep {
			continue
		}
		beforeExecute(line.Text, hidden)
		if err := s.engine.ExecuteInputLine(line, hidden); err != nil {
			// Execution may already have sent commands. Never retry it.
			return fmt.Errorf("input line %d: %w", index+1, err)
		}
	}
	return nil
}

// addHistorySubmission records the immutable submission as one history item.
// Adjacent entries dedupe only when both text and interpretation match.
func (s *Session) addHistorySubmission(entry input.Submission) {
	if entry.Text == "" {
		return
	}
	if len(s.history) > 0 && s.history[len(s.history)-1] == entry {
		return
	}
	// Pickers can retain a view of these entries. Append and reslice only:
	// clearing or shifting existing slots would change an open picker.
	s.history = append(s.history, entry)
	if len(s.history) > historyLimit {
		s.history = s.history[len(s.history)-historyLimit:]
	}
}
