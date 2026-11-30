package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestDefaultNewlineBindingsInBothInputModes(t *testing.T) {
	for _, msg := range []tea.KeyPressMsg{
		{Code: 'j', Mod: tea.ModCtrl}, {Code: tea.KeyEnter, Mod: tea.ModShift},
		{Code: tea.KeyEnter, Mod: tea.ModCtrl}, {Code: tea.KeyKpEnter, Mod: tea.ModShift},
	} {
		h := newControllerHarness()
		h.ctl.setText("hello")
		h.ctl.handleKey(msg)
		h.ctl.handleKey(msg)
		if h.ctl.input.value() != "hello\n\n" || len(h.submitted) != 0 {
			t.Fatalf("%v: draft %q, submissions %+v", msg, h.ctl.input.value(), h.submitted)
		}
	}
}

func TestInputBindingsChangeRoutingAndHints(t *testing.T) {
	m := newBareModel(t)
	m.input.setSize(120, 0)
	keys := input.Bindings{
		"ctrl+s":      {Action: "input.submit", Enabled: true},
		"shift+enter": {Action: "input.newline", Enabled: true, Order: 1},
		"ctrl+j":      {Action: "input.newline", Enabled: true, Order: 2},
		"ctrl+t":      {Action: "input.toggle_mode", Enabled: true},
	}
	m.Update(updateBindsMsg(keys))
	m.inputCtl.handlePaste("first\nsecond")
	m.input.setSize(120, 5)
	var labels string
	for _, lbl := range m.input.labels() {
		labels += lbl.text
	}
	for _, want := range []string{"Ctrl+S send", "Shift+Enter newline", "Ctrl+T command"} {
		if !strings.Contains(labels, want) {
			t.Fatalf("missing %s: %s", want, labels)
		}
	}
	if strings.Contains(labels, "Ctrl+J") || strings.Contains(labels, "Alt+Enter") {
		t.Fatalf("unexpected secondary hint: %s", labels)
	}
	h := newControllerHarness()
	h.ctl.input.setBindings(keys)
	h.ctl.handlePaste("first\nsecond")
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 0 {
		t.Fatal("old submit binding remained active")
	}
	h.ctl.handleKey(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if h.ctl.input.submissionMode != input.ModeCommand {
		t.Fatal("toggle did not change mode")
	}
	h.accept = false
	h.ctl.handleKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if h.ctl.input.value() != "first\nsecond" || h.submitted[0].Mode != input.ModeCommand {
		t.Fatal("rejected submit lost draft or mode")
	}
}

func TestInputActionsRespectModalPicker(t *testing.T) {
	h := newControllerHarness()
	h.ctl.input.setBindings(input.Bindings{
		"f1": {Action: "input.submit", Enabled: true},
		"f2": {Action: "input.newline", Enabled: true},
		"f3": {Action: "input.toggle_mode", Enabled: true},
	})
	h.ctl.setText("draft")
	h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
	for _, code := range []rune{tea.KeyF1, tea.KeyF2, tea.KeyF3} {
		h.ctl.handleKey(keyPress(code))
	}
	if h.ctl.input.value() != "draft" || len(h.submitted) != 0 || h.ctl.input.submissionMode != input.ModeCommand {
		t.Fatal("input action escaped modal picker")
	}
}

func TestInlinePickerEnterSelectsWithoutReboundSubmit(t *testing.T) {
	h := newControllerHarness()
	h.ctl.input.setBindings(input.Bindings{"ctrl+s": {Action: "input.submit", Enabled: true}})
	h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 2, Inline: true})
	h.ctl.handleKey(keyPress(tea.KeyEnter))
	if h.ctl.input.overlay != overlayNone || len(h.submitted) != 0 {
		t.Fatal("Enter must only settle the inline picker when submit is rebound")
	}
	h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 3, Inline: true})
	h.ctl.handleKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if h.ctl.input.overlay != overlayNone || len(h.submitted) != 1 {
		t.Fatal("configured submit must select and submit")
	}
}

func TestBindingReplacementRemovalAndDisabledHints(t *testing.T) {
	m := newBareModel(t)
	bindings := input.DefaultBindings()
	bindings["enter"] = input.Binding{Enabled: true} // Lua callback
	m.Update(updateBindsMsg(bindings))
	m.inputCtl.setText("draft")
	m.inputCtl.handleKey(keyPress(tea.KeyEnter))
	if m.input.value() != "draft" || m.input.keys.Hint("submit") != "" {
		t.Fatal("callback replacement retained submit behavior or hint")
	}
	bindings = input.DefaultBindings()
	binding := bindings["ctrl+j"]
	binding.Enabled = false
	bindings["ctrl+j"] = binding
	m.Update(updateBindsMsg(bindings))
	m.inputCtl.handleKey(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	if m.input.value() != "draft" || m.input.keys.Hint("newline") != "Shift+Enter" {
		t.Fatal("disabled binding acted or remained the hint")
	}
	m.Update(updateBindsMsg{})
	m.inputCtl.handleKey(keyPress(tea.KeyEnter))
	if m.input.value() != "draft" || m.input.keys.Hint("submit") != "" {
		t.Fatal("empty snapshot resurrected defaults")
	}
}

func TestNamedActionRespectsTypingAndPhysicalKeypad(t *testing.T) {
	h := newControllerHarness()
	bindings := input.DefaultBindings()
	bindings["j"] = input.Binding{Action: "input.submit", Enabled: true}
	bindings["numpad_enter"] = input.Binding{Action: "input.newline", Enabled: true}
	h.ctl.input.setBindings(bindings)
	h.ctl.setText("draft")
	h.ctl.handleKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if h.ctl.input.value() != "draftj" || len(h.submitted) != 0 {
		t.Fatal("named binding swallowed typed text")
	}
	h.ctl.handleKey(keyPress(tea.KeyKpEnter))
	if h.ctl.input.value() != "draftj\n" || len(h.submitted) != 0 {
		t.Fatal("physical keypad action lost to Enter default")
	}
}

func TestReboundCancelAcrossInputContexts(t *testing.T) {
	for _, context := range []string{"normal", "draft_editor", "inline", "modal", "search"} {
		t.Run(context, func(t *testing.T) {
			h := newControllerHarness()
			bindings := input.DefaultBindings()
			delete(bindings, "esc")
			bindings["ctrl+g"] = input.Binding{Action: "input.cancel", Enabled: true}
			h.ctl.input.setBindings(bindings)
			h.ctl.setText("draft")
			switch context {
			case "draft_editor":
				h.ctl.setText("first\nsecond")
			case "inline", "modal":
				h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: context == "inline"})
			case "search":
				h.ctl.showSearch(ui.SearchOptions{})
			}
			mode, draft := h.ctl.mode(), h.ctl.input.value()
			h.ctl.handleKey(keyPress(tea.KeyEsc))
			if h.ctl.mode() != mode || h.ctl.input.value() != draft {
				t.Fatal("unbound Escape still cancels")
			}
			h.ctl.handleKey(ctrlPress('g'))
			if context == "draft_editor" {
				if h.ctl.input.value() != draft {
					t.Fatal("first cancel discarded draft editor")
				}
				h.ctl.handleKey(ctrlPress('g'))
			}
			if h.ctl.mode() != modeNormal {
				t.Fatal("cancel did not close context")
			}
			if context == "normal" || context == "draft_editor" {
				if h.ctl.input.value() != "" {
					t.Fatal("cancel did not clear draft")
				}
			} else if h.ctl.input.value() != draft {
				t.Fatal("overlay cancel changed draft")
			}
			if context == "inline" || context == "modal" {
				if events := h.pickerSelects(); len(events) != 1 || events[0].Accepted {
					t.Fatalf("picker completion: %+v", events)
				}
			}
			if context == "search" && h.cancels != 1 {
				t.Fatal("search view was not restored")
			}
		})
	}
}

func TestExternalEditorAndCancelHintsFollowActions(t *testing.T) {
	m := newBareModel(t)
	m.input.setSize(140, 0)
	bindings := input.DefaultBindings()
	delete(bindings, "esc")
	delete(bindings, "ctrl+e")
	bindings["ctrl+g"] = input.Binding{Action: "input.cancel", Enabled: true}
	bindings["f2"] = input.Binding{Action: "input.open_editor", Enabled: true}
	m.Update(updateBindsMsg(bindings))
	m.inputCtl.handlePaste("first\nsecond")
	m.input.setSize(140, 5)
	labels := func() string {
		var s string
		for _, lbl := range m.input.labels() {
			s += lbl.text
		}
		return s
	}
	if s := labels(); !strings.Contains(s, "Ctrl+G×2 discard") || !strings.Contains(s, "F2 editor") || strings.Contains(s, "Esc") || strings.Contains(s, "Ctrl+E") {
		t.Fatalf("hints: %s", s)
	}
	m.inputCtl.handleKey(ctrlPress('g'))
	if s := labels(); !strings.Contains(s, "Ctrl+G again to discard") {
		t.Fatalf("confirmation: %s", s)
	}
	// Any unrelated key dismisses confirmation; the next cancel only arms it.
	m.inputCtl.handleKey(keyPress(tea.KeyLeft))
	m.inputCtl.handleKey(ctrlPress('g'))
	if m.input.value() == "" {
		t.Fatal("intervening key did not dismiss confirmation")
	}
	bindings["ctrl+g"] = input.Binding{Action: "input.cancel", Enabled: false}
	bindings["f2"] = input.Binding{Enabled: true} // replacement callback
	m.Update(updateBindsMsg(bindings))
	if s := labels(); strings.Contains(s, "discard") || strings.Contains(s, "editor") {
		t.Fatalf("inactive hints: %s", s)
	}
	m.inputCtl.handleKey(ctrlPress('g'))
	if m.input.value() == "" {
		t.Fatal("disabled cancel discarded draft")
	}
}

func TestReboundExternalEditorUsesDraftAndRespectsOverlays(t *testing.T) {
	for _, context := range []string{"normal", "draft_editor", "inline", "modal", "search"} {
		t.Run(context, func(t *testing.T) {
			h := newControllerHarness()
			bindings := input.DefaultBindings()
			delete(bindings, "ctrl+e")
			bindings["f2"] = input.Binding{Action: "input.open_editor", Enabled: true}
			h.ctl.input.setBindings(bindings)
			h.ctl.setText("draft")
			switch context {
			case "draft_editor":
				h.ctl.setText("first\nsecond")
			case "inline", "modal":
				h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: context == "inline"})
			case "search":
				h.ctl.showSearch(ui.SearchOptions{})
			}
			h.events = nil
			h.ctl.handleKey(ctrlPress('e'))
			h.ctl.handleKey(keyPress(tea.KeyF2))
			count := 0
			for _, event := range h.events {
				if editor, ok := event.(ui.OpenEditorMsg); ok {
					count++
					if editor.Text != h.ctl.input.value() {
						t.Fatal("editor got dirty draft")
					}
				}
			}
			want := 1
			if context == "modal" || context == "search" {
				want = 0
			}
			if count != want {
				t.Fatalf("editor requests %d, want %d", count, want)
			}
		})
	}
}

func TestSearchCancelHintUsesBindingSnapshot(t *testing.T) {
	m := newBareModel(t)
	m.input.setSize(100, 0)
	m.Update(updateBindsMsg{"ctrl+g": {Action: "input.cancel", Enabled: true}})
	m.inputCtl.showSearch(ui.SearchOptions{})
	m.input.setSize(100, 8)
	if view := m.input.view(); !strings.Contains(view, "Ctrl+G cancel") || strings.Contains(view, "Esc cancel") {
		t.Fatalf("search hint: %s", view)
	}
	m.Update(updateBindsMsg{})
	m.input.setSize(100, 8)
	if view := m.input.view(); strings.Contains(view, "cancel") {
		t.Fatalf("unbound search hint: %s", view)
	}
}

// A held editing key repeats faster than a Session round trip, so the default
// word actions edit the widget directly instead of asking Lua to.
func TestDefaultWordActionsEditInputDirectly(t *testing.T) {
	h := newControllerHarness()
	h.ctl.input.setBindings(input.DefaultBindings())
	h.ctl.setText("go north west")
	h.events = nil
	for _, want := range []string{"go north ", "go ", "", ""} {
		h.ctl.handleKey(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
		if got := h.ctl.input.value(); got != want {
			t.Fatalf("after alt+backspace: %q, want %q", got, want)
		}
	}

	h.ctl.setText("say hi there")
	for _, step := range []struct {
		key    tea.KeyPressMsg
		text   string
		cursor int
	}{
		{tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt}, "say hi there", 7},
		{tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModCtrl}, "say hi there", 4},
		{tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModAlt}, "say hi there", 7},
		{ctrlPress('w'), "say there", 4},
		{tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModCtrl}, "say there", 9},
	} {
		h.ctl.handleKey(step.key)
		if got, pos := h.ctl.input.value(), h.ctl.input.position(); got != step.text || pos != step.cursor {
			t.Fatalf("after %v: %q at %d, want %q at %d", step.key, got, pos, step.text, step.cursor)
		}
	}

	for _, event := range h.events {
		if bind, ok := event.(ui.ExecuteBindMsg); ok {
			t.Fatalf("word action went to Lua as bind %q", bind)
		}
	}
	last := h.events[len(h.events)-1]
	if last != (ui.CursorMovedMsg{Cursor: 9}) {
		t.Fatalf("last event = %#v, want the cursor move reported to Session", last)
	}
}

func TestWordActionsInDraftEditorAndInlinePicker(t *testing.T) {
	h := newControllerHarness()
	h.ctl.input.setBindings(input.Bindings{"f2": {Action: "input.delete_word", Enabled: true}})
	h.ctl.handlePaste("say\nhello world")
	h.ctl.handleKey(keyPress(tea.KeyF2))
	if got := h.ctl.input.value(); got != "say\nhello " || !h.ctl.input.draft {
		t.Fatalf("draft editor delete_word = %q", got)
	}

	h = newControllerHarness()
	h.ctl.input.setBindings(input.Bindings{"f2": {Action: "input.delete_word", Enabled: true}})
	h.ctl.setText("cast mis")
	h.ctl.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 4, Inline: true})
	h.ctl.handleKey(keyPress(tea.KeyF2))
	if got := h.ctl.input.value(); got != "cast " || h.ctl.input.overlay != overlayPickerInline || h.ctl.input.picker.query != "cast " {
		t.Fatalf("inline delete_word = %q, query %q", got, h.ctl.input.picker.query)
	}
	h.ctl.handleKey(keyPress(tea.KeyF2))
	if h.ctl.input.overlay != overlayNone {
		t.Fatal("clearing the input must close the inline picker")
	}
	if got := h.pickerSelects(); len(got) != 1 || got[0].CallbackID != 4 || got[0].Accepted {
		t.Fatalf("picker settlement = %+v", got)
	}
}
