package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestDraftModeTogglePreservesEditingState(t *testing.T) {
	for _, draft := range []string{"look;east", "/lua -- keep the newline\nrune.echo('hello')"} {
		t.Run(draft, func(t *testing.T) {
			h := newControllerHarness()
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
				if h.in.value() != draft || h.in.position() != 3 || !h.in.selected {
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
	h := newControllerHarness()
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
		t.Fatal("fresh structured paste must default to Verbatim")
	}
}

func TestAltEnterDoesNotOverrideSubmissionMode(t *testing.T) {
	h := newControllerHarness()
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
	h := newControllerHarness()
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
	h := newControllerHarness()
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
	h := newControllerHarness()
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
	h := newControllerHarness()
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
			h := newControllerHarness()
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
