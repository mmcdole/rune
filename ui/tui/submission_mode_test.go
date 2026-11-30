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
			h.ctl.handlePaste(draft)
			h.ctl.input.setCursor(3)
			h.ctl.input.selectAll()
			originalMode := h.ctl.input.submissionMode
			eventCount := len(h.events)
			for range 2 {
				h.ctl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
				if !h.ctl.input.draft {
					t.Fatal("explicit mode switch must open and retain the draft editor")
				}
				if h.ctl.input.value() != draft || h.ctl.input.position() != 3 || !h.ctl.input.selected {
					t.Fatal("mode switch changed text, cursor, or selection")
				}
			}
			if h.ctl.input.submissionMode != originalMode || len(h.submitted) != 0 || len(h.events) != eventCount {
				t.Fatal("toggle must change only draft interpretation")
			}
		})
	}
}

func TestExplicitCommandModeSurvivesStructuredEdits(t *testing.T) {
	h := newControllerHarness()
	h.ctl.handlePaste("/lua -- comment\n")
	h.ctl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	h.ctl.handlePaste("\trune.echo('hello')\n")
	h.ctl.setText("/lua -- comment\nrune.echo('edited')")
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	want := input.Command("/lua -- comment\nrune.echo('edited')")
	if len(h.submitted) != 1 || h.submitted[0] != want {
		t.Fatalf("submissions = %+v", h.submitted)
	}
	if h.ctl.input.value() != "" || h.ctl.input.submissionMode != input.ModeCommand {
		t.Fatal("fresh draft must start in Command mode")
	}
	h.ctl.handlePaste("one\ntwo")
	if h.ctl.input.submissionMode != input.ModeVerbatim {
		t.Fatal("fresh structured paste must default to Verbatim")
	}
}

func TestAltEnterDoesNotOverrideSubmissionMode(t *testing.T) {
	h := newControllerHarness()
	h.ctl.handlePaste("first\nsecond")
	h.ctl.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
	if len(h.submitted) != 0 || h.ctl.input.submissionMode != input.ModeVerbatim {
		t.Fatal("Alt+Enter must not submit or change mode")
	}
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Verbatim("first\nsecond") {
		t.Fatalf("submit = %+v", h.submitted)
	}
}

func TestMultilineCommandHistoryRestoresModeAndNavigation(t *testing.T) {
	h := newControllerHarness()
	h.ctl.input.keys["down"] = input.Binding{Enabled: true}
	draft := input.Command("/lua -- comment\nrune.echo('hello')")
	h.ctl.setSubmission(draft)
	h.ctl.handleKey(keyPress(tea.KeyDown))
	if got := h.events[len(h.events)-1]; got != ui.ExecuteBindMsg("down") {
		t.Fatalf("history boundary event = %#v", got)
	}
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != draft {
		t.Fatalf("recalled submission = %+v", h.submitted)
	}
}

func TestKeepMultilineCommandSelectsAndReplacesWholeDraft(t *testing.T) {
	h := newControllerHarness()
	h.ctl.setKeepOnSubmit(true)
	draft := input.Command("/lua -- comment\nrune.echo('hello')")
	h.ctl.setSubmission(draft)
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	if !h.ctl.input.selected || h.nextDrafts[0] != draft.Text {
		t.Fatal("kept command was not selected")
	}
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 2 || h.submitted[1] != draft {
		t.Fatal("Enter did not resend retained command")
	}
	h.ctl.handleKey(textPress("look"))
	if h.ctl.input.value() != "look" || h.ctl.input.selected {
		t.Fatal("typing did not replace whole multiline command")
	}
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	h.ctl.handlePaste("one\ntwo")
	if h.ctl.input.value() != "one\ntwo" || h.ctl.input.submissionMode != input.ModeVerbatim {
		t.Fatal("pasting over kept command did not start a fresh draft")
	}
}

func TestModeShortcutsRespectOverlayCaptureAndAltGr(t *testing.T) {
	h := newControllerHarness()
	h.ctl.handlePaste("look")
	h.ctl.handleKey(altGrPress('v', "v"))
	if h.ctl.input.value() != "lookv" || h.ctl.input.submissionMode != input.ModeCommand {
		t.Fatal("AltGr text was treated as toggle")
	}
	h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
	h.ctl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	h.ctl.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
	if len(h.submitted) != 0 || h.ctl.input.submissionMode != input.ModeCommand {
		t.Fatal("modal keys affected underlying draft")
	}
	h.ctl.handleKey(keyPress(tea.KeyEsc))
	h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 2, Inline: true})
	h.ctl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	if h.ctl.input.overlay != overlayNone || h.ctl.input.submissionMode != input.ModeVerbatim {
		t.Fatal("inline toggle did not settle picker and change mode")
	}
}

func TestRejectedCommandPreservesDraftAndCanBeSentVerbatim(t *testing.T) {
	events := make(chan ui.UIEvent, 20)
	m := newModel(events)
	m.inputCtl.handlePaste("north\x1blook")
	m.inputCtl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	m.inputCtl.handleKey(keyPress(tea.KeyEnter))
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
	m.inputCtl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	m.inputCtl.handleKey(keyPress(tea.KeyEnter))
	msg, ok := (<-events).(ui.InputSubmittedMsg)
	if !ok || msg.Submission != input.Verbatim("north\x1blook") {
		t.Fatalf("verbatim retry = %#v", msg)
	}
}

func TestExternalEditorHintTracksBindingUpdates(t *testing.T) {
	m := newBareModel(t)
	m.input.setSize(100, 0)
	m.inputCtl.handlePaste("first\nsecond")
	for _, available := range []bool{false, true, false} {
		m.Update(updateBindsMsg{"ctrl+e": {Action: "input.open_editor", Enabled: available}})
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
	h.ctl.handlePaste("first\nsecond")
	h.ctl.handleKey(keyPress(tea.KeyEsc))
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 1 || h.submitted[0] != input.Verbatim("first\nsecond") {
		t.Fatalf("Enter after Escape = %+v", h.submitted)
	}
	if h.ctl.input.draft || h.ctl.input.value() != "" {
		t.Fatal("accepted submission retained draft editor")
	}
}

func TestDraftEditorWrapDoesNotSplitSlashCommand(t *testing.T) {
	for _, prefix := range []string{"/lua rune.echo('", "/echo "} {
		t.Run(prefix, func(t *testing.T) {
			h := newControllerHarness()
			h.ctl.input.setSize(30, 0)
			draft := prefix + strings.Repeat("long command ", 30)
			if strings.HasPrefix(prefix, "/lua") {
				draft += "')"
			}
			h.ctl.setSubmission(input.Command(draft))
			// Open the draft editor and return to Command mode at a narrow width.
			h.ctl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
			h.ctl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
			if h.ctl.input.measureHeight(30, 30) <= 3 {
				t.Fatal("test command did not wrap")
			}
			h.ctl.handleKey(keyPress(tea.KeyEnter))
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
	m.inputCtl.handlePaste(draft)
	m.inputCtl.handleKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	m.inputCtl.handleKey(keyPress(tea.KeyEnter))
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
