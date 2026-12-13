package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestInputValueAndCursorRoundTrip(t *testing.T) {
	in := newTestInput(40)

	in.setValue("hello world")
	if in.value() != "hello world" {
		t.Errorf("value = %q", in.value())
	}
	in.setCursor(5, 0)
	if in.cursor() != 5 {
		t.Errorf("position = %d, want 5", in.cursor())
	}
	in.cursorEnd()
	if in.cursor() != len("hello world") {
		t.Errorf("cursorEnd position = %d, want %d", in.cursor(), len("hello world"))
	}
	in.reset()
	if in.value() != "" {
		t.Errorf("reset should clear, got %q", in.value())
	}
}

func TestInputSetCursorReleasesWholeLineSelection(t *testing.T) {
	in := newTestInput(40)
	in.setValue("north")
	in.selectAll()

	in.setCursor(2, 0)

	if in.selected {
		t.Fatal("moving the cursor left the whole line selected")
	}
	if got := in.value(); got != "north" {
		t.Fatalf("moving the cursor changed input to %q", got)
	}
}

func TestInputSelectionReplacementUsesExactDeleteChords(t *testing.T) {
	tests := []struct {
		name string
		key  tea.KeyPressMsg
		want string
	}{
		{name: "backspace", key: tea.KeyPressMsg{Code: tea.KeyBackspace}, want: ""},
		{name: "delete", key: tea.KeyPressMsg{Code: tea.KeyDelete}, want: ""},
		{name: "shift backspace", key: tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModShift}, want: ""},
		{name: "alt backspace", key: tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt}, want: "north "},
		{name: "shift delete", key: tea.KeyPressMsg{Code: tea.KeyDelete, Mod: tea.ModShift}, want: "north east"},
		{name: "alt delete", key: tea.KeyPressMsg{Code: tea.KeyDelete, Mod: tea.ModAlt}, want: "north east"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInput(40)
			in.setValue("north east")
			in.selectAll()

			in.handleEditKey(tt.key)

			if got := in.value(); got != tt.want {
				t.Fatalf("input value = %q, want %q", got, tt.want)
			}
			if in.selected {
				t.Fatal("editing key left the input selected")
			}
		})
	}
}

func TestCommandLineLeavesMultilineKeysToDraftEditor(t *testing.T) {
	in := newTestInput(40)
	in.setValue("north")
	for _, key := range []tea.KeyPressMsg{
		{Code: tea.KeyTab}, {Code: tea.KeyUp}, {Code: tea.KeyDown}, {Code: tea.KeyPgUp},
	} {
		if in.handleEditKey(key) {
			t.Fatalf("%s was handled by the command line", key)
		}
	}
	if in.value() != "north" || in.mode == modeDraftEditor {
		t.Fatalf("multiline keys edited the command line: %q", in.value())
	}
}

func TestDeleteWordForward(t *testing.T) {
	in := newTestInput(40)
	in.setValue("cast fire ball")
	in.setCursor(5, 0)
	in.handleEditKey(tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt})
	if got := in.value(); got != "cast ball" {
		t.Fatalf("Alt+D left %q, want %q", got, "cast ball")
	}
}

func TestSetInputSubmissionMessageForcesVerbatimMode(t *testing.T) {
	m := newBareModel(t)
	next, _ := m.Update(setInputSubmissionMsg{submission: input.Verbatim("one line;still data")})
	m = next.(*model)

	if m.input.mode != modeDraftEditor {
		t.Fatal("explicit verbatim message did not enter draft editor")
	}
	if got := m.input.value(); got != "one line;still data" {
		t.Fatalf("input = %q", got)
	}
}

func TestPushedDraftSendsNothingBack(t *testing.T) {
	m := newBareModel(t)
	events := make(chan ui.UIEvent, 10)
	m.events.out = events
	m.Update(setInputMsg{text: "script edit", rev: 1})
	m.Update(setInputCursorMsg{pos: 3, rev: 2})
	select {
	case event := <-events:
		t.Fatalf("pushed draft produced %#v; Session already mirrors it", event)
	default:
	}
	if m.input.value() != "script edit" || m.input.cursor() != 3 {
		t.Fatalf("draft = %q at %d", m.input.value(), m.input.cursor())
	}
	// Typing after the edit reports the revision it builds on.
	m.Update(textPress("s"))
	if event := <-events; event != (ui.InputChangedMsg{Text: "scrsipt edit", Cursor: 4, Rev: 2}) {
		t.Fatalf("typing after the edit produced %#v", event)
	}
}

func TestDraftModeTogglePreservesEditingState(t *testing.T) {
	for _, draft := range []string{"look;east", "/lua -- keep the newline\nrune.echo('hello')"} {
		t.Run(draft, func(t *testing.T) {
			h := newInputHarness()
			h.in.handlePaste(draft)
			h.in.setCursor(3, 0)
			h.in.selectAll()
			originalMode := h.in.submissionMode
			eventCount := len(h.events)
			for range 2 {
				h.in.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
				if h.in.mode != modeDraftEditor {
					t.Fatal("explicit mode switch must open and retain the draft editor")
				}
				if h.in.value() != draft || h.in.cursor() != 3 || !h.in.selected {
					t.Fatal("mode switch changed text, cursor, or selection")
				}
			}
			if h.in.submissionMode != originalMode || len(h.submitted) != 0 || len(h.events) != eventCount {
				t.Fatal("toggle must change only draft interpretation")
			}
		})
	}
}

func TestExplicitCommandModeSurvivesStructuredEdits(t *testing.T) {
	h := newInputHarness()
	h.in.handlePaste("/lua -- comment\n")
	h.in.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	h.in.handlePaste("\trune.echo('hello')\n")
	h.in.setText("/lua -- comment\nrune.echo('edited')", 0)
	h.in.handleKey(keyPress(tea.KeyEnter))
	want := input.Command("/lua -- comment\nrune.echo('edited')")
	if len(h.submitted) != 1 || h.submitted[0] != want {
		t.Fatalf("submissions = %+v", h.submitted)
	}
	if h.in.value() != "" || h.in.submissionMode != input.ModeCommand {
		t.Fatal("fresh draft must start in Command mode")
	}
	h.in.handlePaste("one\ntwo")
	if h.in.submissionMode != input.ModeVerbatim {
		t.Fatal("a fresh paste that opens the draft editor must default to Verbatim")
	}
}

func TestOneLineControlPasteEntersDraftEditorWithoutLosingData(t *testing.T) {
	h := newInputHarness()
	raw := "say\x1b]52;c;x\a\x00"

	h.in.handlePaste(raw)

	if got := h.in.value(); got != raw || h.in.mode != modeDraftEditor {
		t.Fatalf("control paste = %q, mode=%v; want exact verbatim draft", got, h.in.mode)
	}
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Verbatim(raw) {
		t.Fatalf("control submission = %+v, want exact verbatim", h.submitted)
	}
}

// TestMultilinePasteEntersDraftEditorLosslessly verifies bracketed paste is
// normalized only for newline convention. It must not submit or route source
// semicolons through command expansion merely because text was pasted.
func TestMultilinePasteEntersDraftEditorLosslessly(t *testing.T) {
	h := newInputHarness()
	pasted := "  player->command(\"turn on <channel>\");\r\n\t// PLAYER_SILENT  \r\n\r\nlast;  "
	want := "  player->command(\"turn on <channel>\");\n\t// PLAYER_SILENT  \n\nlast;  "

	h.in.handlePaste(pasted)

	if got := h.in.value(); got != want {
		t.Fatalf("pasted input:\n%q\nwant:\n%q", got, want)
	}
	if h.in.mode != modeDraftEditor {
		t.Fatal("multiline paste did not enter draft editor")
	}
	if len(h.submitted) != 0 {
		t.Fatalf("paste submitted without Enter: %+v", h.submitted)
	}
	changes := h.inputChanges()
	if len(changes) != 1 || changes[0].Text != want || changes[0].Cursor != len([]rune(want)) {
		t.Fatalf("input changes = %+v, want exact normalized draft", changes)
	}
}

// TestCtrlJInsertsDraftEditorNewline pins the portable terminal representation
// of Ctrl+Enter. It inserts LF and transitions an ordinary draft into the
// visible draft editor instead of submitting it or delegating to Lua.
func TestCtrlJInsertsDraftEditorNewline(t *testing.T) {
	h := newInputHarness()
	h.in.setText("hello", 0)
	h.events = nil

	h.in.handleKey(ctrlPress('j'))

	if got := h.in.value(); got != "hello\n" {
		t.Fatalf("input after Ctrl+J = %q, want %q", got, "hello\n")
	}
	if h.in.mode != modeDraftEditor {
		t.Fatal("Ctrl+J newline did not enter draft editor")
	}
	if len(h.submitted) != 0 {
		t.Fatalf("Ctrl+J submitted input: %+v", h.submitted)
	}
	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("Ctrl+J delegated to Lua instead of inserting LF: %v", binds)
	}
	changes := h.inputChanges()
	if len(changes) != 1 || changes[0].Text != "hello\n" || changes[0].Cursor != 6 {
		t.Fatalf("input changes = %+v, want hello\\n at cursor 6", changes)
	}
}

// TestCtrlEnterInDraftEditorInsertsNewline covers the unambiguous main and
// keypad events reported by terminals with keyboard enhancement support.
// Neither may fall through to ordinary Enter submission.
func TestCtrlEnterInDraftEditorInsertsNewline(t *testing.T) {
	tests := []struct {
		name string
		code rune
	}{
		{name: "main enter", code: tea.KeyEnter},
		{name: "keypad enter", code: tea.KeyKpEnter},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newInputHarness()
			h.in.setText("hello\nworld", 0)
			h.events = nil

			h.in.handleKey(ctrlPress(tt.code))

			if got := h.in.value(); got != "hello\nworld\n" {
				t.Fatalf("input after Ctrl+Enter = %q, want %q", got, "hello\nworld\n")
			}
			if len(h.submitted) != 0 {
				t.Fatalf("Ctrl+Enter submitted draft editor input: %+v", h.submitted)
			}
			changes := h.inputChanges()
			if len(changes) != 1 || changes[0].Text != "hello\nworld\n" || changes[0].Cursor != 12 {
				t.Fatalf("input changes = %+v, want hello\\nworld\\n at cursor 12", changes)
			}
		})
	}
}

func TestCtrlJLeavesInlinePickerForDraftEditor(t *testing.T) {
	h := newInputHarness()
	h.in.showPicker(ui.PickerOptions{
		Items:      pickerTestItems,
		CallbackID: 1,
		Inline:     true,
	})
	h.in.setText("/con", 0)
	h.events = nil

	h.in.handleKey(ctrlPress('j'))

	if got := h.in.value(); got != "/con\n" {
		t.Fatalf("input after Ctrl+J = %q, want %q", got, "/con\n")
	}
	if h.in.mode != modeDraftEditor {
		t.Fatalf("Ctrl+J left mode %v, want modeDraftEditor", h.in.mode)
	}
	selects := h.pickerSelects()
	if len(selects) != 1 || selects[0].CallbackID != 1 || selects[0].Accepted {
		t.Fatalf("picker cancellation = %+v, want one cancelled cb", selects)
	}
	if len(h.events) < 2 {
		t.Fatalf("events = %+v, want input update before picker cancellation", h.events)
	}
	if _, ok := h.events[0].(ui.InputChangedMsg); !ok {
		t.Fatalf("first event = %T, want InputChangedMsg", h.events[0])
	}
}

func TestDraftEditorModeStaysVerbatimAfterJoiningLines(t *testing.T) {
	h := newInputHarness()
	h.in.setText("one;\ntwo", 0)
	h.in.setCursor(len([]rune("one;\n")), 0)
	h.events = nil

	h.in.handleKey(keyPress(tea.KeyBackspace))
	if got := h.in.value(); got != "one;two" || h.in.mode != modeDraftEditor {
		t.Fatalf("joined draft = %q, mode=%v; want sticky verbatim", got, h.in.mode)
	}

	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Verbatim("one;two") {
		t.Fatalf("joined submission = %+v, want one verbatim literal", h.submitted)
	}
}

func TestDraftEditorEscapeRequiresConfirmation(t *testing.T) {
	h := newInputHarness()
	h.in.setSize(80, 0)
	draft := "first\nsecond"
	h.in.setText(draft, 0)
	h.events = nil

	h.in.handleKey(keyPress(tea.KeyEsc))
	if got := h.in.value(); got != draft || h.in.mode != modeDraftEditor {
		t.Fatalf("first Escape discarded draft: value=%q mode=%v", got, h.in.mode)
	}
	var labels string
	h.in.setSize(80, h.in.measureHeight(80, 100))
	for _, lbl := range h.in.labels() {
		labels += lbl.text
	}
	if !strings.Contains(labels, "Esc again to discard") {
		t.Fatalf("discard confirmation is not visible: %q", labels)
	}
	if len(h.events) != 0 {
		t.Fatalf("arming discard emitted state changes: %+v", h.events)
	}

	h.in.handleKey(keyPress(tea.KeyEsc))
	if got := h.in.value(); got != "" || h.in.mode == modeDraftEditor {
		t.Fatalf("confirmed discard left value=%q mode=%v", got, h.in.mode)
	}
	changes := h.inputChanges()
	if len(changes) != 1 || changes[0].Text != "" {
		t.Fatalf("confirmed discard changes = %+v", changes)
	}
}

func TestSetSubmissionForcesOneLineVerbatimDraftEditor(t *testing.T) {
	h := newInputHarness()
	h.in.setSubmission(input.Verbatim("say hello;look"), 0)

	if h.in.mode != modeDraftEditor {
		t.Fatal("one-line verbatim history entry did not force draft_editor mode")
	}
	if got := h.in.value(); got != "say hello;look" {
		t.Fatalf("restored input = %q", got)
	}

	// Ordinary script replacement while draft editor active keeps interpretation sticky.
	h.in.setText("edited;still verbatim", 0)
	if h.in.mode != modeDraftEditor {
		t.Fatal("ordinary SetText discarded restored verbatim mode")
	}
	h.submitted = nil
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Verbatim("edited;still verbatim") {
		t.Fatalf("submission = %+v, want sticky verbatim", h.submitted)
	}
}

func TestRecalledVerbatimHistoryFallsThroughAtVisualBoundaries(t *testing.T) {
	h := newInputHarness()
	h.in.keys["up"] = input.Binding{Enabled: true}
	h.in.keys["down"] = input.Binding{Enabled: true}
	h.in.setSize(40, 0)
	h.in.setSubmission(input.Verbatim("one\ntwo"), 0)
	h.events = nil

	// From the final visual row, Up remains a local cursor move.
	h.in.handleKey(keyPress(tea.KeyUp))
	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("interior Up delegated to history: %v", binds)
	}

	// At the first visual row, the next Up resumes Lua history navigation.
	h.events = nil
	h.in.handleKey(keyPress(tea.KeyUp))
	if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("up") {
		t.Fatalf("boundary Up binds = %v, want [up]", binds)
	}

	// Down mirrors the behavior: local inside the document, history at EOF.
	h.events = nil
	h.in.handleKey(keyPress(tea.KeyDown))
	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("interior Down delegated to history: %v", binds)
	}
	h.events = nil
	h.in.handleKey(keyPress(tea.KeyDown))
	if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("down") {
		t.Fatalf("boundary Down binds = %v, want [down]", binds)
	}
}

func TestEditingRecalledVerbatimKeepsArrowsLocal(t *testing.T) {
	h := newInputHarness()
	h.in.keys["up"] = input.Binding{Enabled: true}
	h.in.setSubmission(input.Verbatim("one line"), 0)
	h.events = nil

	h.in.handleKey(textPress("!"))
	h.events = nil
	h.in.handleKey(keyPress(tea.KeyUp))

	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("edited recalled entry delegated Up to history: %v", binds)
	}
	if got := h.in.value(); got != "one line!" {
		t.Fatalf("edited recalled entry = %q, want %q", got, "one line!")
	}
}

func TestSetSubmissionCommandOverridesStickyDraftEditor(t *testing.T) {
	h := newInputHarness()
	h.in.setSubmission(input.Verbatim("same"), 0)
	h.in.setSubmission(input.Command("same"), 0)

	if h.in.mode != modeNormal {
		t.Fatal("explicit command recall did not leave sticky draft editor")
	}
	h.submitted = nil
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Command("same") {
		t.Fatalf("submission = %+v, want command", h.submitted)
	}
}

func TestMultilineCommandHistoryRestoresModeAndNavigation(t *testing.T) {
	h := newInputHarness()
	h.in.keys["down"] = input.Binding{Enabled: true}
	draft := input.Command("/lua -- comment\nrune.echo('hello')")
	h.in.setSubmission(draft, 0)
	h.in.handleKey(keyPress(tea.KeyDown))
	if got := h.events[len(h.events)-1]; got != ui.ExecuteBindMsg("down") {
		t.Fatalf("history boundary event = %#v", got)
	}
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != draft {
		t.Fatalf("recalled submission = %+v", h.submitted)
	}
}

// TestAcceptedSubmissionClearsLocalDraftOnce verifies the input field clears
// only its own draft. InputSubmittedMsg carries the same transition to Session,
// so a second InputChangedMsg would duplicate it.
func TestAcceptedSubmissionClearsLocalDraftOnce(t *testing.T) {
	h := newInputHarness()
	h.in.setText("look north", 0)
	h.events = nil

	h.in.handleKey(keyPress(tea.KeyEnter))

	if len(h.submitted) != 1 || h.submitted[0] != input.Command("look north") {
		t.Fatalf("expected submit of %q, got %v", "look north", h.submitted)
	}
	if got := h.in.value(); got != "" {
		t.Fatalf("expected input cleared after submit, got %q", got)
	}
	if len(h.nextDrafts) != 1 || h.nextDrafts[0] != "" {
		t.Fatalf("next drafts = %q, want one empty draft", h.nextDrafts)
	}
	if len(h.events) != 0 {
		t.Fatalf("accepted submission emitted redundant input event: %v", h.events)
	}
}

// TestFailedDraftEditorSubmissionRetainsDraft ensures backpressure cannot destroy
// the text the user just tried to submit. No cleared-state notification is
// valid until the receiver accepts ownership.
func TestFailedDraftEditorSubmissionRetainsDraft(t *testing.T) {
	h := newInputHarness()
	h.accept = false
	draft := "first;  \n\tsecond"
	h.in.setText(draft, 0)
	h.events = nil

	h.in.handleKey(keyPress(tea.KeyEnter))

	want := input.Verbatim(draft)
	if len(h.submitted) != 1 || h.submitted[0] != want {
		t.Fatalf("submission attempt = %+v, want [%+v]", h.submitted, want)
	}
	if got := h.in.value(); got != draft {
		t.Fatalf("failed submission changed draft to %q, want %q", got, draft)
	}
	if h.in.mode != modeDraftEditor {
		t.Fatal("failed submission exited draft editor")
	}
	if changes := h.inputChanges(); len(changes) != 0 {
		t.Fatalf("failed submission reported a text change: %+v", changes)
	}
}

func TestRejectedCommandPreservesDraftAndCanBeSentVerbatim(t *testing.T) {
	events := make(chan ui.UIEvent, 20)
	m := newModel(events)
	m.input.handlePaste("north\x1blook")
	m.input.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	m.input.handleKey(keyPress(tea.KeyEnter))
	if m.input.value() != "north\x1blook" || m.input.submissionMode != input.ModeCommand {
		t.Fatal("invalid command lost draft")
	}
	if m.output.scrollback.len() == 0 || !strings.Contains(m.output.scrollback.at(0), "Command not run") {
		t.Fatal("missing rejection feedback")
	}
	for len(events) > 0 {
		if _, ok := (<-events).(ui.InputSubmittedMsg); ok {
			t.Fatal("invalid command was queued")
		}
	}
	m.input.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	m.input.handleKey(keyPress(tea.KeyEnter))
	msg, ok := (<-events).(ui.InputSubmittedMsg)
	if !ok || msg.Submission != input.Verbatim("north\x1blook") {
		t.Fatalf("verbatim retry = %#v", msg)
	}
}

func TestDraftEditorWrapDoesNotSplitSlashCommand(t *testing.T) {
	for _, prefix := range []string{"/lua rune.echo('", "/echo "} {
		t.Run(prefix, func(t *testing.T) {
			h := newInputHarness()
			h.in.setSize(30, 0)
			draft := prefix + strings.Repeat("long command ", 30)
			if strings.HasPrefix(prefix, "/lua") {
				draft += "')"
			}
			h.in.setSubmission(input.Command(draft), 0)
			// Open the draft editor and return to Command mode at a narrow width.
			h.in.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
			h.in.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
			if h.in.measureHeight(30, 30) <= 3 {
				t.Fatal("test command did not wrap")
			}
			h.in.handleKey(keyPress(tea.KeyEnter))
			if len(h.submitted) != 1 || h.submitted[0] != input.Command(draft) {
				t.Fatalf("wrapped submission = %+v", h.submitted)
			}
		})
	}
}

func TestKeepOnSubmitKeepsCommandSelectedAndResends(t *testing.T) {
	h := submitKept(t, "north")

	if got := h.in.value(); got != "north" {
		t.Fatalf("expected kept input %q, got %q", "north", got)
	}
	if !h.in.selected {
		t.Fatal("kept input must be selected")
	}
	// The kept draft is part of the accepted submission transition, so it
	// cannot be dropped as a second notification.
	if len(h.nextDrafts) != 1 || h.nextDrafts[0] != "north" {
		t.Fatalf("next drafts = %q, want [north]", h.nextDrafts)
	}
	if changes := h.inputChanges(); len(changes) != 0 {
		t.Fatalf("kept submit emitted redundant input changes: %v", changes)
	}

	// Enter again resends and stays kept.
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 2 || h.submitted[1] != input.Command("north") {
		t.Fatalf("expected resend of %q, got %v", "north", h.submitted)
	}
	if !h.in.selected {
		t.Fatal("resend must keep the selection")
	}
	if len(h.nextDrafts) != 2 || h.nextDrafts[1] != "north" {
		t.Fatalf("resend next drafts = %q, want two copies of north", h.nextDrafts)
	}
}

func TestKeepMultilineCommandSelectsAndReplacesWholeDraft(t *testing.T) {
	h := newInputHarness()
	h.in.setKeepOnSubmit(true)
	draft := input.Command("/lua -- comment\nrune.echo('hello')")
	h.in.setSubmission(draft, 0)
	h.in.handleKey(keyPress(tea.KeyEnter))
	if !h.in.selected || h.nextDrafts[0] != draft.Text {
		t.Fatal("kept command was not selected")
	}
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 2 || h.submitted[1] != draft {
		t.Fatal("Enter did not resend retained command")
	}
	h.in.handleKey(textPress("look"))
	if h.in.value() != "look" || h.in.selected {
		t.Fatal("typing did not replace whole multiline command")
	}
	h.in.handleKey(keyPress(tea.KeyEnter))
	h.in.handlePaste("one\ntwo")
	if h.in.value() != "one\ntwo" || h.in.submissionMode != input.ModeVerbatim {
		t.Fatal("pasting over kept command did not start a fresh draft")
	}
}

func TestKeepOnSubmitTypingReplacesSelection(t *testing.T) {
	h := submitKept(t, "north")

	h.in.handleKey(textPress("s"))

	if got := h.in.value(); got != "s" {
		t.Fatalf("typing over selection: input = %q, want %q", got, "s")
	}
	if h.in.selected {
		t.Fatal("typing must clear the selection")
	}
}

func TestKeepOnSubmitBackspaceClearsSelection(t *testing.T) {
	h := submitKept(t, "north")

	h.in.handleKey(keyPress(tea.KeyBackspace))

	if got := h.in.value(); got != "" {
		t.Fatalf("backspace over selection: input = %q, want empty", got)
	}
	if h.in.selected {
		t.Fatal("backspace must clear the selection")
	}
}

func TestKeepOnSubmitArrowDeselectsInPlace(t *testing.T) {
	h := submitKept(t, "north")

	h.in.handleKey(keyPress(tea.KeyLeft))

	if got := h.in.value(); got != "north" {
		t.Fatalf("cursor movement must keep the text, got %q", got)
	}
	if h.in.selected {
		t.Fatal("cursor movement must deselect")
	}
	if got := h.in.cursor(); got != 4 {
		t.Fatalf("Left cursor position = %d, want 4", got)
	}
}

func TestKeepOnSubmitPasteReplacesSelection(t *testing.T) {
	h := submitKept(t, "north")

	h.in.handlePaste("say hi")

	if got := h.in.value(); got != "say hi" {
		t.Fatalf("paste over selection: input = %q, want %q", got, "say hi")
	}
	if h.in.selected {
		t.Fatal("paste must clear the selection")
	}
}

func TestKeepOnSubmitEmptySubmissionStaysClear(t *testing.T) {
	h := newInputHarness()
	h.in.setKeepOnSubmit(true)

	h.in.handleKey(keyPress(tea.KeyEnter))

	if got := h.in.value(); got != "" || h.in.selected {
		t.Fatalf("empty submission must not keep anything, got %q selected=%v",
			got, h.in.selected)
	}
	if len(h.nextDrafts) != 1 || h.nextDrafts[0] != "" {
		t.Fatalf("next drafts = %q, want one empty draft", h.nextDrafts)
	}
}

func TestKeepOnSubmitVerbatimStillClears(t *testing.T) {
	h := newInputHarness()
	h.in.setKeepOnSubmit(true)
	want := input.Verbatim("say one\nsay two")
	h.in.setSubmission(want, 0)

	h.in.handleKey(keyPress(tea.KeyEnter))

	if len(h.submitted) != 1 || h.submitted[0] != want {
		t.Fatalf("expected verbatim submit, got %v", h.submitted)
	}
	if got := h.in.value(); got != "" || h.in.selected {
		t.Fatalf("verbatim submit must clear, got %q selected=%v",
			got, h.in.selected)
	}
	if len(h.nextDrafts) != 1 || h.nextDrafts[0] != "" {
		t.Fatalf("verbatim next drafts = %q, want one empty draft", h.nextDrafts)
	}
}

func TestDisablingKeepReleasesSelection(t *testing.T) {
	h := submitKept(t, "north")

	h.in.setKeepOnSubmit(false)

	if h.in.selected {
		t.Fatal("disabling keep_input must release the selection")
	}
	if got := h.in.value(); got != "north" {
		t.Fatalf("disabling keep_input must not clear the text, got %q", got)
	}
}

// submitKept submits text with keep-on-submit active and returns the
// harness in the kept-selected state.
func submitKept(t *testing.T, text string) *inputHarness {
	t.Helper()
	h := newInputHarness()
	h.in.setKeepOnSubmit(true)
	h.in.setText(text, 0)
	h.events = nil

	h.in.handleKey(keyPress(tea.KeyEnter))

	if len(h.submitted) != 1 || h.submitted[0] != input.Command(text) {
		t.Fatalf("expected submit of %q, got %v", text, h.submitted)
	}
	return h
}

func TestReplacingPickerSettlesBothCallbacks(t *testing.T) {
	for _, inline := range []bool{false, true} {
		h := newInputHarness()
		h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: inline})
		h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 2})
		h.in.handleKey(keyPress(tea.KeyEsc))
		got := h.pickerSelects()
		if len(got) != 2 || got[0].CallbackID != 1 || got[1].CallbackID != 2 || got[0].Accepted || got[1].Accepted {
			t.Fatalf("replacement must settle both callbacks exactly once: %+v", got)
		}
	}
}

// TestPickerCallbackSettledOnEveryExit verifies that every path out of picker
// mode sends exactly one accepted or cancelled PickerSelectMsg and resets the
// mode, including exits with no selected item.
func TestPickerCallbackSettledOnEveryExit(t *testing.T) {
	cases := []struct {
		name     string
		inline   bool
		setup    func(h *inputHarness)
		key      tea.KeyPressMsg
		accepted bool
		value    string
	}{
		{
			name:     "modal escape cancels",
			key:      keyPress(tea.KeyEsc),
			accepted: false,
		},
		{
			name:     "modal ctrl+c cancels",
			key:      ctrlPress('c'),
			accepted: false,
		},
		{
			name:     "modal enter accepts selection",
			key:      keyPress(tea.KeyEnter),
			accepted: true,
			value:    "/connect",
		},
		{
			name:     "modal keypad enter accepts selection",
			key:      keyPress(tea.KeyKpEnter),
			accepted: true,
			value:    "/connect",
		},
		{
			name: "modal enter with no match cancels",
			setup: func(h *inputHarness) {
				h.in.picker.filter("zzz")
			},
			key:      keyPress(tea.KeyEnter),
			accepted: false,
		},
		{
			name:     "inline escape cancels",
			inline:   true,
			key:      keyPress(tea.KeyEsc),
			accepted: false,
		},
		{
			name:     "inline tab accepts selection",
			inline:   true,
			key:      keyPress(tea.KeyTab),
			accepted: true,
			value:    "/connect",
		},
		{
			name:   "inline tab with no match cancels",
			inline: true,
			setup: func(h *inputHarness) {
				h.in.setText("zzz", 0)
			},
			key:      keyPress(tea.KeyTab),
			accepted: false,
		},
		{
			name:     "inline enter accepts and submits",
			inline:   true,
			key:      keyPress(tea.KeyEnter),
			accepted: true,
			value:    "/connect",
		},
		{
			name:     "inline keypad enter accepts and submits",
			inline:   true,
			key:      keyPress(tea.KeyKpEnter),
			accepted: true,
			value:    "/connect",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newInputHarness()
			h.in.showPicker(ui.PickerOptions{
				Items:      pickerTestItems,
				CallbackID: 1,
				Inline:     tc.inline,
			})
			if tc.setup != nil {
				tc.setup(h)
			}

			h.in.handleKey(tc.key)

			selects := h.pickerSelects()
			if len(selects) != 1 {
				t.Fatalf("expected exactly one PickerSelectMsg, got %d: %v", len(selects), selects)
			}
			sel := selects[0]
			if sel.CallbackID != 1 || sel.Accepted != tc.accepted || sel.Value != tc.value {
				t.Fatalf("got %+v, want {CallbackID: 1, Accepted: %v, Value: %q}",
					sel, tc.accepted, tc.value)
			}
			if h.in.mode != modeNormal {
				t.Fatalf("expected modeNormal after exit, got %v", h.in.mode)
			}
		})
	}
}

// TestInlineTabReportsCompletedInput verifies a Tab completion reports
// the new input text to the session before the selection callback
// fires, so the callback observes fresh input state.
func TestInlineTabReportsCompletedInput(t *testing.T) {
	h := newInputHarness()
	h.in.showPicker(ui.PickerOptions{
		Items:      pickerTestItems,
		CallbackID: 1,
		Inline:     true,
	})
	h.in.setText("/con", 0)
	h.events = nil

	h.in.handleKey(keyPress(tea.KeyTab))

	changedAt, selectAt := -1, -1
	for i, ev := range h.events {
		switch ev.(type) {
		case ui.InputChangedMsg:
			if changedAt == -1 {
				changedAt = i
			}
		case ui.PickerSelectMsg:
			selectAt = i
		}
	}
	if changedAt == -1 {
		t.Fatal("tab completion did not report the changed input")
	}
	if selectAt == -1 {
		t.Fatal("tab completion did not settle the picker callback")
	}
	if changedAt > selectAt {
		t.Fatal("InputChangedMsg must precede PickerSelectMsg so the callback sees fresh input")
	}
	ic := h.events[changedAt].(ui.InputChangedMsg)
	if ic.Text != "/connect " {
		t.Fatalf("expected completed input %q, got %q", "/connect ", ic.Text)
	}
	if got := h.in.value(); got != "/connect " {
		t.Fatalf("expected input %q after completion, got %q", "/connect ", got)
	}
}

func TestSlashTypingDoesNotWaitForCompletion(t *testing.T) {
	// Delay Lua's response until after each possible prefix, including Enter.
	for reply := 0; reply <= 5; reply++ {
		h := newInputHarness()
		h.in.keys["/"] = input.Binding{Action: "input.command_picker", Enabled: true}
		h.in.keys["q"] = input.Binding{Enabled: true}
		h.in.keys["u"] = input.Binding{Action: "input.cancel", Enabled: true}
		h.in.handleKey(textPress("/"))
		if h.in.value() != "/" || len(h.events) != 2 ||
			h.events[0] != (ui.InputChangedMsg{Text: "/", Cursor: 1}) || h.events[1] != ui.ExecuteBindMsg("/") {
			t.Fatalf("expected a local edit before requesting completion, got %v", h.events)
		}
		for n, key := range []tea.KeyPressMsg{textPress("q"), textPress("u"), textPress("i"), textPress("t"), keyPress(tea.KeyEnter)} {
			if reply == n {
				h.in.showPicker(commandPicker())
				if h.in.mode != modePickerInline {
					t.Fatalf("picker missing for %q", h.in.value())
				}
			}
			h.in.handleKey(key)
		}
		if reply == 5 {
			h.in.showPicker(commandPicker())
		}
		if len(h.submitted) != 1 || h.submitted[0] != input.Command("/quit") || h.in.isPicker() {
			t.Fatalf("reply after %d keys: submitted %+v, mode %v", reply, h.submitted, h.in.mode)
		}
	}
}

func commandPicker() ui.PickerOptions {
	return ui.PickerOptions{
		Inline: true, Prefix: "/", DismissOnSpace: true, CallbackID: 7,
		Items: []ui.PickerItem{{Text: "/quit", Value: "/quit"}},
	}
}

func TestDelayedCommandPickerRequiresActiveCommand(t *testing.T) {
	for _, draft := range []string{"", "look", "/say hello"} {
		h := newInputHarness()
		h.in.setText(draft, 0)
		h.in.showPicker(commandPicker())
		if h.in.isPicker() || len(h.events) != 1 || h.events[0] != (ui.PickerSelectMsg{CallbackID: 7}) {
			t.Fatalf("late picker for %q: %v", draft, h.events)
		}
	}
}

func TestCommandPickerFiltersCurrentDraft(t *testing.T) {
	h := newInputHarness()
	h.in.keys["/"] = input.Binding{Action: "input.command_picker", Enabled: true}
	h.in.setText("old", 1)
	h.in.selectAll()
	h.in.handleKey(textPress("/"))
	h.in.handleKey(textPress("q"))
	opts := commandPicker()
	opts.Items = append([]ui.PickerItem{{Text: "/help", Value: "/help"}}, opts.Items...)
	h.in.showPicker(opts)
	h.in.handleKey(keyPress(tea.KeyTab))
	if got := h.in.value(); got != "/quit " {
		t.Fatalf("completed %q", got)
	}
}

func TestCommandPickerClosesWhenSlashIsDeleted(t *testing.T) {
	h := newInputHarness()
	h.in.setText("/q", 1)
	h.in.showPicker(commandPicker())
	h.in.handleKey(keyPress(tea.KeyHome))
	h.in.handleKey(keyPress(tea.KeyDelete))
	if h.in.value() != "q" || h.in.isPicker() {
		t.Fatalf("after deleting prefix: %q, mode %v", h.in.value(), h.in.mode)
	}
	if got := h.pickerSelects(); len(got) != 1 || got[0] != (ui.PickerSelectMsg{CallbackID: 7}) {
		t.Fatalf("picker cancellation = %+v", got)
	}
}

func TestSearchSettledOnEveryExit(t *testing.T) {
	cases := []struct {
		name     string
		exit     func(h *inputHarness)
		accept   bool
		wantMode inputMode
	}{
		{
			name: "escape cancels",
			exit: func(h *inputHarness) { h.in.handleKey(keyPress(tea.KeyEsc)) },
		},
		{
			name: "ctrl+c cancels",
			exit: func(h *inputHarness) { h.in.handleKey(ctrlPress('c')) },
		},
		{
			name:   "enter commits",
			exit:   func(h *inputHarness) { h.in.handleKey(keyPress(tea.KeyEnter)) },
			accept: true,
		},
		{
			name:   "keypad enter commits",
			exit:   func(h *inputHarness) { h.in.handleKey(keyPress(tea.KeyKpEnter)) },
			accept: true,
		},
		{
			name: "SetText cancels",
			exit: func(h *inputHarness) { h.in.setText("go north", 0) },
		},
		{
			name: "opening a picker cancels the search",
			exit: func(h *inputHarness) {
				h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
			},
			wantMode: modePickerModal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newInputHarness()
			h.buf.append("a thief passes")
			for range 20 {
				h.buf.append("quiet")
			}
			h.in.showSearch(ui.SearchOptions{Query: "thief"})
			if h.in.mode != modeSearch {
				t.Fatalf("expected modeSearch after ShowSearch, got %v", h.in.mode)
			}
			s := h.in.search
			s.applyPosition(false)
			if s.output.highlight == nil || s.output.live {
				t.Fatal("missing initial preview")
			}
			tc.exit(h)
			s.applyPosition(false)
			if h.in.mode != tc.wantMode {
				t.Fatalf("mode = %v, want %v", h.in.mode, tc.wantMode)
			}
			if (s.output.highlight != nil) != tc.accept || s.output.live == tc.accept {
				t.Fatalf("highlight = %v, live = %v after exit", s.output.highlight, s.output.live)
			}
		})
	}
}

// TestSearchOpensWithPreviewAndSteps verifies opening previews the
// newest match and Up/Down re-preview as the selection steps.
func TestSearchOpensWithPreviewAndSteps(t *testing.T) {
	h := newInputHarness()
	h.buf.append("thief one")
	h.buf.append("quiet row")
	h.buf.append("thief two")

	h.in.showSearch(ui.SearchOptions{Query: "thief"})
	output := h.in.search.output
	check := func(index int) {
		t.Helper()
		if output.highlight == nil || output.highlight.seq != h.buf.seq(index) {
			t.Fatalf("highlight = %+v, want line %d", output.highlight, index)
		}
	}
	check(2)
	h.in.handleKey(keyPress(tea.KeyUp))
	check(0)
	h.in.handleKey(keyPress(tea.KeyDown))
	check(2)
	h.in.handleKey(textPress("zzz"))
	if output.highlight != nil {
		t.Fatal("no-match query retained the highlight")
	}
}

// TestSearchTrapsBoundKeys verifies modeSearch behaves like the modal
// picker: bound keys edit the query instead of dispatching to Lua.
func TestSearchTrapsBoundKeys(t *testing.T) {
	h := newInputHarness()
	h.buf.append("j marks the spot")
	h.in.keys["j"] = input.Binding{Enabled: true}
	h.in.keys["ctrl+t"] = input.Binding{Enabled: true}

	h.in.showSearch(ui.SearchOptions{})
	h.in.handleKey(textPress("j"))
	h.in.handleKey(ctrlPress('t'))

	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("search mode must not dispatch binds, got %v", binds)
	}
	if h.in.mode != modeSearch {
		t.Fatalf("unhandled chords must not exit search mode, got %v", h.in.mode)
	}
}

// TestSearchIgnoredWhileDraftEditorActive verifies ShowSearch over a structured
// draft is a no-op: no mode change, no effects.
func TestSearchIgnoredWhileDraftEditorActive(t *testing.T) {
	h := newInputHarness()
	h.in.setText("line one\nline two", 0)
	if h.in.mode != modeDraftEditor {
		t.Fatalf("expected modeDraftEditor, got %v", h.in.mode)
	}

	h.in.showSearch(ui.SearchOptions{Query: "thief"})

	if h.in.mode != modeDraftEditor {
		t.Fatalf("search must not open over a draft editor, got %v", h.in.mode)
	}
	if h.in.search.query != "" || h.in.search.view.positionPending {
		t.Fatal("refused ShowSearch must produce zero effects")
	}
}

// TestSearchOverPickerSettlesPickerFirst verifies the picker's callback
// settles exactly once (cancelled) when search opens over it.
func TestSearchOverPickerSettlesPickerFirst(t *testing.T) {
	h := newInputHarness()
	h.buf.append("a thief passes")
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})

	h.in.showSearch(ui.SearchOptions{Query: "thief"})

	selects := h.pickerSelects()
	if len(selects) != 1 || selects[0].Accepted {
		t.Fatalf("picker must settle cancelled exactly once, got %v", selects)
	}
	if h.in.mode != modeSearch {
		t.Fatalf("expected modeSearch, got %v", h.in.mode)
	}
}

// --- keep-in-input (keep_input config) ---
