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
	m.events = events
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

func TestModeShortcutsRespectOverlayCaptureAndAltGr(t *testing.T) {
	h := newInputHarness()
	h.in.handlePaste("look")
	h.in.handleKey(altGrPress('v', "v"))
	if h.in.value() != "lookv" || h.in.submissionMode != input.ModeCommand {
		t.Fatal("AltGr text was treated as toggle")
	}
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
	h.in.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
	if len(h.submitted) != 0 || h.in.submissionMode != input.ModeCommand {
		t.Fatal("modal keys affected underlying draft")
	}
	h.in.handleKey(keyPress(tea.KeyEsc))
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 2, Inline: true})
	h.in.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	if h.in.mode != modeDraftEditor || h.in.submissionMode != input.ModeVerbatim {
		t.Fatal("inline toggle did not settle picker and change mode")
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

func TestExternalEditorHintTracksBindingUpdates(t *testing.T) {
	m := newBareModel(t)
	m.input.setSize(100, 0)
	m.input.handlePaste("first\nsecond")
	for _, available := range []bool{false, true, false} {
		m.Update(input.Bindings{"ctrl+e": {Action: "input.open_editor", Enabled: available}})
		m.input.setSize(100, 4)
		var labels string
		for _, lbl := range m.input.labels() {
			labels += lbl.text
		}
		if strings.Contains(labels, "Ctrl+E editor") != available {
			t.Fatalf("editor hint with binding=%v: %q", available, labels)
		}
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

func TestDraftReportsEachEditWhenQueueHasRoom(t *testing.T) {
	events := make(chan ui.UIEvent, 3)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	for _, letter := range []string{"a", "b", "c"} {
		m.Update(tea.PasteMsg{Content: letter})
	}
	for i, want := range []string{"a", "ab", "abc"} {
		if len(events) == 0 {
			t.Fatalf("missing edit %q", want)
		}
		if got := <-events; got != (ui.InputChangedMsg{Text: want, Cursor: i + 1}) {
			t.Fatalf("got %#v, want %q", got, want)
		}
	}
}

// Fill the queue with a resize and the first edit, leaving "a" in the editor.
func blockedDraft(t *testing.T) (*model, chan ui.UIEvent) {
	t.Helper()
	events := make(chan ui.UIEvent, 2)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(tea.PasteMsg{Content: "a"})
	if len(events) != cap(events) {
		t.Fatal("expected initial resize and draft report")
	}
	return m, events
}

func TestPendingTextSurvivesCursorMoveBeforeBind(t *testing.T) {
	m, events := blockedDraft(t)
	m.Update(tea.PasteMsg{Content: "b"})
	m.Update(tea.PasteMsg{Content: "界"})
	m.Update(keyPress(tea.KeyLeft))
	<-events
	<-events

	m.postInput(ui.ExecuteBindMsg("tab"))
	if len(events) != 2 {
		t.Fatalf("got %d events, want draft and bind", len(events))
	}
	edit, bind := <-events, <-events
	if edit != (ui.InputChangedMsg{Text: "ab界", Cursor: 2}) || bind != ui.ExecuteBindMsg("tab") {
		t.Fatalf("got %#v then %#v", edit, bind)
	}
}

func TestPendingCursorRetriesWithoutText(t *testing.T) {
	m, events := blockedDraft(t)
	m.Update(keyPress(tea.KeyLeft))
	<-events
	<-events
	m.Update(printLineMsg("unrelated"))
	if len(events) != 0 {
		t.Fatal("output retried cursor before tick")
	}
	m.Update(renderTick{})
	if len(events) != 1 || <-events != (ui.CursorMovedMsg{Cursor: 0}) {
		t.Fatal("expected only a cursor move")
	}
}

func TestSessionEditSupersedesPendingDraft(t *testing.T) {
	for _, msg := range []tea.Msg{
		setInputMsg{text: "script", rev: 1},
		setInputSubmissionMsg{submission: input.Command("history"), rev: 1},
	} {
		m, events := blockedDraft(t)
		m.Update(tea.PasteMsg{Content: "b"})
		m.Update(msg)
		<-events
		<-events
		m.Update(renderTick{})
		if len(events) != 0 {
			t.Fatalf("%T left an obsolete report queued", msg)
		}
	}
}

func TestSessionCursorMovePreservesOnlyPendingText(t *testing.T) {
	for _, textChanged := range []bool{true, false} {
		m, events := blockedDraft(t)
		if textChanged {
			m.Update(tea.PasteMsg{Content: "b"})
		} else {
			m.Update(keyPress(tea.KeyLeft))
		}
		m.Update(setInputCursorMsg{pos: 1, rev: 1})
		<-events
		<-events
		m.Update(renderTick{})
		if textChanged {
			if len(events) != 1 || <-events != (ui.InputChangedMsg{Text: "ab", Cursor: 1, Rev: 1}) {
				t.Fatal("missing text with Session cursor and revision")
			}
		} else if len(events) != 0 {
			t.Fatal("replayed a superseded cursor move")
		}
	}
}

func TestSubmitWaitsForPendingDraft(t *testing.T) {
	m, events := blockedDraft(t)
	m.Update(tea.PasteMsg{Content: "b"})
	<-events // room for the edit alone
	m.Update(keyPress(tea.KeyEnter))
	if m.input.value() != "ab" {
		t.Fatal("rejected submission lost the draft")
	}
	<-events
	if len(events) != 1 || <-events != (ui.InputChangedMsg{Text: "ab", Cursor: 2}) {
		t.Fatal("submission overtook the edit")
	}
	m.Update(keyPress(tea.KeyEnter))
	if m.input.value() != "" || len(events) != 1 || <-events != (ui.InputSubmittedMsg{Submission: input.Command("ab")}) {
		t.Fatal("retry did not deliver the submission exactly once")
	}
}

func TestBlockedDraftRetryDoesNotAllocate(t *testing.T) {
	m, _ := blockedDraft(t)
	m.Update(tea.PasteMsg{Content: strings.Repeat("x", 4096)})
	if allocs := testing.AllocsPerRun(100, func() { m.reportDraft() }); allocs != 0 {
		t.Fatalf("blocked draft retry allocated %v times", allocs)
	}
}

func TestPickerAcceptanceRequiresRoomForWholeAction(t *testing.T) {
	for _, tc := range []struct {
		inline bool
		key    rune
		want   int
	}{
		{false, tea.KeyEnter, 1},
		{true, tea.KeyEnter, 2},
		{true, tea.KeyTab, 2},
	} {
		ch := make(chan ui.UIEvent, tc.want)
		m := newModel(ch)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.Update(ui.PickerOptions{Inline: tc.inline, Items: pickerTestItems, CallbackID: 5})
		m.Update(keyPress(tc.key))
		if !m.input.isPicker() || m.input.value() != "" || len(ch) != 1 {
			t.Fatal("changed while full")
		}
		<-ch
		m.Update(keyPress(tc.key))
		if m.input.isPicker() || len(ch) != tc.want {
			t.Fatal("retry failed")
		}
		if tc.key == tea.KeyTab {
			if _, ok := (<-ch).(ui.InputChangedMsg); !ok {
				t.Fatal("missing edit")
			}
		}
		if e, ok := (<-ch).(ui.PickerSelectMsg); !ok || !e.Accepted || e.CallbackID != 5 {
			t.Fatal("missing acceptance")
		}
		if tc.inline && tc.key == tea.KeyEnter {
			if _, ok := (<-ch).(ui.InputSubmittedMsg); !ok {
				t.Fatal("missing submission")
			}
		}
	}
}

func TestPickerReplacementsRetryExactCancellationIDs(t *testing.T) {
	ch := make(chan ui.UIEvent, 1)
	m := newModel(ch)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for id := 1; id <= 100; id++ {
		m.Update(ui.PickerOptions{Items: pickerTestItems, CallbackID: id * 10})
	}
	m.Update(keyPress(tea.KeyEsc))
	<-ch
	for id := 1; id <= 100; id++ {
		m.Update(renderTick{})
		if len(ch) != 1 || <-ch != (ui.PickerSelectMsg{CallbackID: id * 10}) {
			t.Fatal("lost cancellation", id)
		}
	}
}

func TestDraftWaitsForSearchClose(t *testing.T) {
	ch := make(chan ui.UIEvent, 1)
	m := newModel(ch)
	m.renderInterval = defaultRenderInterval
	m.Update(ui.SearchOptions{})
	if len(ch) != 1 {
		t.Fatal("search not opened")
	}
	m.Update(keyPress(tea.KeyEsc))
	<-ch
	m.Update(tea.PasteMsg{Content: "look"})
	if len(ch) != 1 {
		t.Fatal("no event")
	}
	if got := <-ch; got != ui.SearchStateChangedMsg(false) {
		t.Errorf("edit overtook search close: %#v", got)
	}
	m.Update(renderTick{})
	if len(ch) != 1 || <-ch != (ui.InputChangedMsg{Text: "look", Cursor: 4}) {
		t.Fatal("missing draft after search close")
	}
}

func TestDeferredPickerCancellationDoesNotBlockSubmission(t *testing.T) {
	events := make(chan ui.UIEvent, 1)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(setInputMsg{text: "look", rev: 7})
	m.Update(ui.PickerOptions{Items: pickerTestItems, CallbackID: 9})
	m.Update(keyPress(tea.KeyEsc))
	<-events
	m.Update(keyPress(tea.KeyEnter))
	want := ui.InputSubmittedMsg{Submission: input.Command("look"), Rev: 7}
	if len(events) != 1 || <-events != want {
		t.Fatal("cleanup blocked the submission")
	}
	m.Update(renderTick{})
	if len(events) != 1 || <-events != (ui.PickerSelectMsg{CallbackID: 9}) {
		t.Fatal("lost deferred cancellation")
	}
	m.Update(renderTick{})
	if len(events) != 0 {
		t.Fatal("duplicate cancellation")
	}
}
