package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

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

// Fill the queue with the output size and the first edit, leaving "a" in the editor.
func blockedDraft(t *testing.T) (*model, chan ui.UIEvent) {
	t.Helper()
	events := make(chan ui.UIEvent, 2)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	<-events // the terminal size, leaving the output size
	m.Update(tea.PasteMsg{Content: "a"})
	if len(events) != cap(events) {
		t.Fatal("expected output size and draft report")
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
	if allocs := testing.AllocsPerRun(100, func() { m.events.reportInput(m.windowSize(), m.input) }); allocs != 0 {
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
		m.events.outputSize = m.outputSize() // already reported
		for len(ch) > 1 {
			<-ch
		}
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
	m.events.outputSize = m.outputSize() // already reported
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

func TestOutputSizeFollowsLayout(t *testing.T) {
	events := make(chan ui.UIEvent, 32)
	m := newModel(events)
	addPane(t, m, "status")
	reports := func() (sizes []ui.OutputSizeChangedMsg) {
		for len(events) > 0 {
			if size, ok := (<-events).(ui.OutputSizeChangedMsg); ok {
				sizes = append(sizes, size)
			}
		}
		return sizes
	}
	layout := func(hideOutput, hideStatus bool) {
		m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
			Type: ui.LayoutTypeColumn,
			Children: []ui.LayoutNode{
				{Type: ui.LayoutTypeRow, Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone, Hidden: hideOutput},
					{Type: ui.LayoutTypePane, Name: "status", Size: ui.Cells(20), Border: ui.PaneBorderNone, Hidden: hideStatus},
				}},
				{Type: ui.LayoutTypeInput},
			},
		}}))
	}
	expect := func(step string, want ...ui.OutputSizeChangedMsg) {
		t.Helper()
		if got := reports(); !slices.Equal(got, want) {
			t.Fatalf("%s reported %v, want %v", step, got, want)
		}
	}

	layout(true, false)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	expect("starting with the output hidden")

	layout(false, true)
	full := ui.OutputSizeChangedMsg{Width: 80, Height: m.output.height}
	if full.Height <= 0 || full.Height >= 24 {
		t.Fatalf("output height = %d, want room left for the input", full.Height)
	}
	reports()

	layout(false, false)
	expect("opening a side pane", ui.OutputSizeChangedMsg{Width: 60, Height: full.Height})
	layout(true, false)
	expect("hiding the output")
	layout(false, true)
	expect("restoring the output", full)

	m.throttled = true
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	layout(true, false)
	m.Update(renderTick{})
	expect("resizing and hiding before the next frame")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	layout(false, true)
	expect("restoring the same size")

	m.Update(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
	if got := reports(); len(got) != 1 || got[0].Height >= full.Height {
		t.Fatalf("opening a picker reported %v, want one shorter output", got)
	}
	m.Update(keyPress(tea.KeyEsc))
	expect("closing the picker", full)
}
