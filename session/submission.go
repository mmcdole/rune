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

// submit owns one accepted submission: update the draft, finish the prompt,
// then process each line through history expansion, input hooks, echo, and
// execution. Only the surviving lines become one grouped history entry.
func (s *Session) submit(event ui.InputSubmittedMsg) {
	// Store the draft left after Enter. Finish the server prompt before any
	// draft callback can print output or send another command.
	draftChanged := s.currentInput != event.NextDraft
	s.currentInput = event.NextDraft
	s.currentCursor = len(event.NextDraft)
	s.finishPartialLine()

	// Draft notification and all submitted lines share one execution budget.
	finish := s.engine.BeginExecution()
	var executionErr error
	defer func() {
		if err := finish(executionErr); err != nil {
			s.ui.Print(text.Red("[Error] " + err.Error()))
		}
	}()
	if draftChanged {
		s.engine.NotifyDraftChanged(event.NextDraft)
	}

	submission := event.Submission
	if submission.Mode == input.ModeCommand && !input.ValidCommandText(submission.Text) {
		s.ui.Print(text.Red("[WARNING] Input not run - invalid command text"))
		return
	}

	var history []string
	for index, authored := range submission.Lines() {
		if s.backgroundCtx.Err() != nil {
			break
		}
		// While the server hides input (a password prompt), the line is
		// neither echoed nor remembered, and input hooks are told so.
		hidden := !s.protocol.LocalEchoEnabled()
		// Expand history, then let input hooks rewrite or consume this line.
		line, keep, err := s.engine.ProcessSubmittedLine(input.Line{Text: authored, Mode: submission.Mode}, hidden)
		if err != nil {
			err = fmt.Errorf("input line %d: %w", index+1, err)
			// A bad line can be skipped; an expired budget stops the whole submission.
			if errors.Is(err, context.DeadlineExceeded) {
				executionErr = err
				break
			}
			s.engine.NotifyError(err.Error())
			continue
		}
		if !keep {
			continue
		}
		// Execution can fail partway, so record and echo first.
		if !hidden {
			history = append(history, line.Text)
			if styled, show := s.engine.OnEcho(line.Text); show {
				s.ui.Print(text.SanitizeDisplay(styled))
			}
			s.recordControlEntry(ctl.KindSend, text.StripANSI(line.Text), line.Text)
		}
		if err := s.engine.ExecuteInputLine(line, hidden); err != nil {
			// Execution may already have sent commands. Never retry it.
			executionErr = fmt.Errorf("input line %d: %w", index+1, err)
			break
		}
	}
	// Save the surviving lines together, so Up recalls one submitted block.
	// Waiting until now also keeps this entry out of its own history expansion.
	if len(history) > 0 {
		s.addHistorySubmission(input.Submission{Text: strings.Join(history, "\n"), Mode: submission.Mode})
	}
}

// addHistorySubmission records the immutable submission as one history item.
// Adjacent entries dedupe only when both text and interpretation match.
func (s *Session) addHistorySubmission(entry input.Submission) {
	if entry.Text == "" {
		return
	}
	if len(s.historyEntries) > 0 && s.historyEntries[len(s.historyEntries)-1] == entry {
		return
	}
	s.historyEntries = append(s.historyEntries, entry)
	if len(s.historyEntries) > historyLimit {
		s.historyEntries = s.historyEntries[len(s.historyEntries)-historyLimit:]
	}
}
