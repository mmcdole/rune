package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

func TestPasteMessageRoutesAtomicallyToDraftEditor(t *testing.T) {
	events := make(chan ui.UIEvent, 4)
	m := newModel(events)

	next, _ := m.Update(tea.PasteMsg{Content: "say hello\nsay goodbye"})
	m = next.(*model)

	if m.input.mode != modeDraftEditor {
		t.Fatalf("paste mode = %v, want draft editor", m.input.mode)
	}
	if got := m.input.value(); got != "say hello\nsay goodbye" {
		t.Fatalf("pasted input = %q", got)
	}
	changed, ok := (<-events).(ui.InputChangedMsg)
	if !ok || changed.Text != "say hello\nsay goodbye" {
		t.Fatalf("paste event = %#v, want one atomic input change", changed)
	}
}

func TestAcceptedSubmissionFollowsDraftChangeOnOneUIEventLane(t *testing.T) {
	events := make(chan ui.UIEvent, 4)
	m := newModel(events)

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: "look"})
	m = next.(*model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	_ = next.(*model)

	changed, ok := (<-events).(ui.InputChangedMsg)
	if !ok || changed.Text != "look" {
		t.Fatalf("first event = %#v, want draft change to look", changed)
	}
	submitted, ok := (<-events).(ui.InputSubmittedMsg)
	if !ok || submitted.Submission != input.Command("look") {
		t.Fatalf("second event = %#v, want command submission", submitted)
	}
	if submitted.NextDraft != "" {
		t.Fatalf("next draft = %q, want empty", submitted.NextDraft)
	}
	select {
	case event := <-events:
		t.Fatalf("accepted submission emitted redundant event %#v", event)
	default:
	}
}

func TestKeptSubmissionCarriesPostSubmitDraftInOneAcceptedEvent(t *testing.T) {
	events := make(chan ui.UIEvent, 1)
	m := newModel(events)

	next, _ := m.Update(ui.Config{KeepInput: true})
	m = next.(*model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: "north"})
	m = next.(*model)

	// Drain the ordinary edit so the capacity-one queue can accept Enter.
	if changed, ok := (<-events).(ui.InputChangedMsg); !ok || changed.Text != "north" {
		t.Fatalf("draft event = %#v, want north", changed)
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(*model)

	got, ok := (<-events).(ui.InputSubmittedMsg)
	if !ok {
		t.Fatalf("event = %T, want InputSubmittedMsg", got)
	}
	if got.Submission != input.Command("north") {
		t.Fatalf("submission = %+v, want north command", got.Submission)
	}
	if got.NextDraft != "north" {
		t.Fatalf("next draft = %q, want north", got.NextDraft)
	}
	if got := m.input.value(); got != "north" || !m.input.selected {
		t.Fatalf("local input = %q selected=%v, want kept selection", got, m.input.selected)
	}
	if got := m.output.scrollback.len(); got != 0 {
		t.Fatalf("warning rows = %d, want none", got)
	}
	select {
	case event := <-events:
		t.Fatalf("kept submit emitted a second event %#v", event)
	default:
	}
}

func TestFullUIEventQueueRejectsSubmissionWithoutLosingDraft(t *testing.T) {
	events := make(chan ui.UIEvent, 1)
	m := newModel(events)

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: "look"})
	m = next.(*model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(*model)

	if got := m.input.value(); got != "look" {
		t.Fatalf("rejected submission changed draft to %q", got)
	}
	if got := m.output.scrollback.len(); got != 1 {
		t.Fatalf("warning rows = %d, want exactly one", got)
	}
	if warning := runetext.StripANSI(m.output.scrollback.at(0)); !strings.Contains(warning, "Input not sent - engine lagging") {
		t.Fatalf("warning = %q", warning)
	}
	if _, ok := (<-events).(ui.InputChangedMsg); !ok {
		t.Fatal("queue no longer contains the accepted draft change")
	}
}

func TestActionsFollowPendingWindowState(t *testing.T) {
	for _, action := range []ui.UIEvent{ui.ExecuteBindMsg("tab"), ui.OpenEditorMsg{}, ui.InputSubmittedMsg{}} {
		events := make(chan ui.UIEvent, 2)
		m := newModel(events)
		m.renderInterval = defaultRenderInterval
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		if len(events) != 2 {
			t.Fatal("resize waited for render tick")
		}
		<-events
		<-events
		if !m.postInput(action) || len(events) != 2 {
			t.Fatalf("expected both resize and %T", action)
		}
		first, second := <-events, <-events
		if first != (ui.WindowSizeChangedMsg{Width: 100, Height: 24}) || second != action {
			t.Fatalf("got %#v then %#v, want latest resize then %T", first, second, action)
		}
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

// TestDraftEditorEnterSubmitsVerbatimExactAndClears verifies mode and content
// cross the input boundary together; command separators and whitespace
// are still untouched when ownership transfers to the session.
func TestDraftEditorEnterSubmitsVerbatimExactAndClears(t *testing.T) {
	h := newInputHarness()
	draft := "  say one; say two  \n\t#2 north  \n\n/quit"
	h.in.setText(draft, 0)
	h.events = nil

	h.in.handleKey(keyPress(tea.KeyEnter))

	want := input.Verbatim(draft)
	if len(h.submitted) != 1 || h.submitted[0] != want {
		t.Fatalf("submissions = %+v, want [%+v]", h.submitted, want)
	}
	if got := h.in.value(); got != "" {
		t.Fatalf("accepted draft was not cleared: %q", got)
	}
	if h.in.mode == modeDraftEditor {
		t.Fatal("accepted draft left draft editor active")
	}
	if changes := h.inputChanges(); len(changes) != 0 {
		t.Fatalf("accepted submission emitted redundant input changes: %+v", changes)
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

func TestAltEnterDoesNotOverrideSubmissionMode(t *testing.T) {
	h := newInputHarness()
	h.in.handlePaste("first\nsecond")
	h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
	if len(h.submitted) != 0 || h.in.submissionMode != input.ModeVerbatim {
		t.Fatal("Alt+Enter must not submit or change mode")
	}
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Verbatim("first\nsecond") {
		t.Fatalf("submit = %+v", h.submitted)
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

func TestEscapeConfirmationDoesNotConsumeSubmit(t *testing.T) {
	h := newInputHarness()
	h.in.handlePaste("first\nsecond")
	h.in.handleKey(keyPress(tea.KeyEsc))
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Verbatim("first\nsecond") {
		t.Fatalf("Enter after Escape = %+v", h.submitted)
	}
	if h.in.mode == modeDraftEditor || h.in.value() != "" {
		t.Fatal("accepted submission retained draft editor")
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

func TestPasteToggleSubmitsCommandLines(t *testing.T) {
	events := make(chan ui.UIEvent, 20)
	m := newModel(events)
	draft := "north\nlook\n/echo done"
	m.input.handlePaste(draft)
	m.input.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	m.input.handleKey(keyPress(tea.KeyEnter))
	for len(events) > 0 {
		if msg, ok := (<-events).(ui.InputSubmittedMsg); ok {
			if msg.Submission != input.Command(draft) {
				t.Fatalf("submission = %+v", msg.Submission)
			}
			return
		}
	}
	t.Fatal("multiline command was not submitted")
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

// TestKeepOnSubmitSelectedFiresPrintableBind pins the key policy: a
// fully selected line counts as empty, so printable hotkeys keep firing.
func TestKeepOnSubmitSelectedFiresPrintableBind(t *testing.T) {
	h := submitKept(t, "north")
	h.in.keys["n"] = input.Binding{Enabled: true}

	h.in.handleKey(textPress("n"))

	binds := h.executeBinds()
	if len(binds) != 1 || string(binds[0]) != "n" {
		t.Fatalf("expected bind %q to fire over selection, got %v", "n", binds)
	}
	if got := h.in.value(); got != "north" {
		t.Fatalf("bind dispatch must not touch the kept text, got %q", got)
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
