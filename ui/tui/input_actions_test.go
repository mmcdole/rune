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
		h := newInputHarness()
		h.in.setText("hello", 0)
		h.in.handleKey(msg)
		h.in.handleKey(msg)
		if h.in.value() != "hello\n\n" || len(h.submitted) != 0 {
			t.Fatalf("%v: draft %q, submissions %+v", msg, h.in.value(), h.submitted)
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
	m.Update(input.Bindings(keys))
	m.input.handlePaste("first\nsecond")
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
	h := newInputHarness()
	h.in.setBindings(keys)
	h.in.handlePaste("first\nsecond")
	h.in.handleKey(keyPress(tea.KeyEnter))
	if len(h.submitted) != 0 {
		t.Fatal("old submit binding remained active")
	}
	h.in.handleKey(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if h.in.submissionMode != input.ModeCommand {
		t.Fatal("toggle did not change mode")
	}
	h.accept = false
	h.in.handleKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if h.in.value() != "first\nsecond" || h.submitted[0].Mode != input.ModeCommand {
		t.Fatal("rejected submit lost draft or mode")
	}
}

func TestInputActionsRespectModalPicker(t *testing.T) {
	h := newInputHarness()
	h.in.setBindings(input.Bindings{
		"f1": {Action: "input.submit", Enabled: true},
		"f2": {Action: "input.newline", Enabled: true},
		"f3": {Action: "input.toggle_mode", Enabled: true},
	})
	h.in.setText("draft", 0)
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
	for _, code := range []rune{tea.KeyF1, tea.KeyF2, tea.KeyF3} {
		h.in.handleKey(keyPress(code))
	}
	if h.in.value() != "draft" || len(h.submitted) != 0 || h.in.submissionMode != input.ModeCommand {
		t.Fatal("input action escaped modal picker")
	}
}

func TestInlinePickerEnterSelectsWithoutReboundSubmit(t *testing.T) {
	h := newInputHarness()
	h.in.setBindings(input.Bindings{"ctrl+s": {Action: "input.submit", Enabled: true}})
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 2, Inline: true})
	h.in.handleKey(keyPress(tea.KeyEnter))
	if h.in.mode != modeNormal || len(h.submitted) != 0 {
		t.Fatal("Enter must only settle the inline picker when submit is rebound")
	}
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 3, Inline: true})
	h.in.handleKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if h.in.mode != modeNormal || len(h.submitted) != 1 {
		t.Fatal("configured submit must select and submit")
	}
}

func TestBindingReplacementRemovalAndDisabledHints(t *testing.T) {
	m := newBareModel(t)
	bindings := input.DefaultBindings()
	bindings["enter"] = input.Binding{Enabled: true} // Lua callback
	m.Update(input.Bindings(bindings))
	m.input.setText("draft", 0)
	m.input.handleKey(keyPress(tea.KeyEnter))
	if m.input.value() != "draft" || m.input.keys.Hint("submit") != "" {
		t.Fatal("callback replacement retained submit behavior or hint")
	}
	bindings = input.DefaultBindings()
	binding := bindings["ctrl+j"]
	binding.Enabled = false
	bindings["ctrl+j"] = binding
	m.Update(input.Bindings(bindings))
	m.input.handleKey(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	if m.input.value() != "draft" || m.input.keys.Hint("newline") != "Shift+Enter" {
		t.Fatal("disabled binding acted or remained the hint")
	}
	m.Update(input.Bindings{})
	m.input.handleKey(keyPress(tea.KeyEnter))
	if m.input.value() != "draft" || m.input.keys.Hint("submit") != "" {
		t.Fatal("empty snapshot resurrected defaults")
	}
}

func TestNamedActionRespectsTypingAndPhysicalKeypad(t *testing.T) {
	h := newInputHarness()
	bindings := input.DefaultBindings()
	bindings["j"] = input.Binding{Action: "input.submit", Enabled: true}
	bindings["numpad_enter"] = input.Binding{Action: "input.newline", Enabled: true}
	h.in.setBindings(bindings)
	h.in.setText("draft", 0)
	h.in.handleKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if h.in.value() != "draftj" || len(h.submitted) != 0 {
		t.Fatal("named binding swallowed typed text")
	}
	h.in.handleKey(keyPress(tea.KeyKpEnter))
	if h.in.value() != "draftj\n" || len(h.submitted) != 0 {
		t.Fatal("physical keypad action lost to Enter default")
	}
}

func TestReboundCancelAcrossInputContexts(t *testing.T) {
	for _, context := range []string{"normal", "draft_editor", "inline", "modal", "search"} {
		t.Run(context, func(t *testing.T) {
			h := newInputHarness()
			bindings := input.DefaultBindings()
			delete(bindings, "esc")
			bindings["ctrl+g"] = input.Binding{Action: "input.cancel", Enabled: true}
			h.in.setBindings(bindings)
			h.in.setText("draft", 0)
			switch context {
			case "draft_editor":
				h.in.setText("first\nsecond", 0)
			case "inline", "modal":
				h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: context == "inline"})
			case "search":
				h.in.showSearch(ui.SearchOptions{})
			}
			mode, draft := h.in.mode, h.in.value()
			h.in.handleKey(keyPress(tea.KeyEsc))
			if h.in.mode != mode || h.in.value() != draft {
				t.Fatal("unbound Escape still cancels")
			}
			h.in.handleKey(ctrlPress('g'))
			if context == "draft_editor" {
				if h.in.value() != draft {
					t.Fatal("first cancel discarded draft editor")
				}
				h.in.handleKey(ctrlPress('g'))
			}
			if h.in.mode != modeNormal {
				t.Fatal("cancel did not close context")
			}
			if context == "normal" || context == "draft_editor" {
				if h.in.value() != "" {
					t.Fatal("cancel did not clear draft")
				}
			} else if h.in.value() != draft {
				t.Fatal("overlay cancel changed draft")
			}
			if context == "inline" || context == "modal" {
				if events := h.pickerSelects(); len(events) != 1 || events[0].Accepted {
					t.Fatalf("picker completion: %+v", events)
				}
			}
			if context == "search" && !h.in.search.view.restore {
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
	m.Update(input.Bindings(bindings))
	m.input.handlePaste("first\nsecond")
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
	m.input.handleKey(ctrlPress('g'))
	if s := labels(); !strings.Contains(s, "Ctrl+G again to discard") {
		t.Fatalf("confirmation: %s", s)
	}
	// Any unrelated key dismisses confirmation; the next cancel only arms it.
	m.input.handleKey(keyPress(tea.KeyLeft))
	m.input.handleKey(ctrlPress('g'))
	if m.input.value() == "" {
		t.Fatal("intervening key did not dismiss confirmation")
	}
	bindings["ctrl+g"] = input.Binding{Action: "input.cancel", Enabled: false}
	bindings["f2"] = input.Binding{Enabled: true} // replacement callback
	m.Update(input.Bindings(bindings))
	if s := labels(); strings.Contains(s, "discard") || strings.Contains(s, "editor") {
		t.Fatalf("inactive hints: %s", s)
	}
	m.input.handleKey(ctrlPress('g'))
	if m.input.value() == "" {
		t.Fatal("disabled cancel discarded draft")
	}
}

func TestReboundExternalEditorUsesDraftAndRespectsOverlays(t *testing.T) {
	for _, context := range []string{"normal", "draft_editor", "inline", "modal", "search"} {
		t.Run(context, func(t *testing.T) {
			h := newInputHarness()
			bindings := input.DefaultBindings()
			delete(bindings, "ctrl+e")
			bindings["f2"] = input.Binding{Action: "input.open_editor", Enabled: true}
			h.in.setBindings(bindings)
			h.in.setText("draft", 0)
			switch context {
			case "draft_editor":
				h.in.setText("first\nsecond", 0)
			case "inline", "modal":
				h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: context == "inline"})
			case "search":
				h.in.showSearch(ui.SearchOptions{})
			}
			h.events = nil
			h.in.handleKey(ctrlPress('e'))
			h.in.handleKey(keyPress(tea.KeyF2))
			count := 0
			for _, event := range h.events {
				if editor, ok := event.(ui.OpenEditorMsg); ok {
					count++
					if editor.Text != h.in.value() {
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
	m.Update(input.Bindings{"ctrl+g": {Action: "input.cancel", Enabled: true}})
	m.input.showSearch(ui.SearchOptions{})
	m.input.setSize(100, 8)
	if view := m.input.view(); !strings.Contains(view, "Ctrl+G cancel") || strings.Contains(view, "Esc cancel") {
		t.Fatalf("search hint: %s", view)
	}
	m.Update(input.Bindings{})
	m.input.setSize(100, 8)
	if view := m.input.view(); strings.Contains(view, "cancel") {
		t.Fatalf("unbound search hint: %s", view)
	}
}

// A held editing key repeats faster than a Session round trip, so the default
// word actions edit the widget directly instead of asking Lua to.
func TestDefaultWordActionsEditInputDirectly(t *testing.T) {
	h := newInputHarness()
	h.in.setBindings(input.DefaultBindings())
	h.in.setText("go north west", 0)
	h.events = nil
	for _, want := range []string{"go north ", "go ", "", ""} {
		h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
		if got := h.in.value(); got != want {
			t.Fatalf("after alt+backspace: %q, want %q", got, want)
		}
	}

	h.in.setText("say hi there", 0)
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
		h.in.handleKey(step.key)
		if got, pos := h.in.value(), h.in.cursor(); got != step.text || pos != step.cursor {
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
	h := newInputHarness()
	h.in.setBindings(input.Bindings{"f2": {Action: "input.delete_word", Enabled: true}})
	h.in.handlePaste("say\nhello world")
	h.in.handleKey(keyPress(tea.KeyF2))
	if got := h.in.value(); got != "say\nhello " || h.in.mode != modeDraftEditor {
		t.Fatalf("draft editor delete_word = %q", got)
	}

	h = newInputHarness()
	h.in.setBindings(input.Bindings{"f2": {Action: "input.delete_word", Enabled: true}})
	h.in.setText("cast mis", 0)
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 4, Inline: true})
	h.in.handleKey(keyPress(tea.KeyF2))
	if got := h.in.value(); got != "cast " || h.in.mode != modePickerInline || h.in.picker.query != "cast " {
		t.Fatalf("inline delete_word = %q, query %q", got, h.in.picker.query)
	}
	h.in.handleKey(keyPress(tea.KeyF2))
	if h.in.mode != modeNormal {
		t.Fatal("clearing the input must close the inline picker")
	}
	if got := h.pickerSelects(); len(got) != 1 || got[0].CallbackID != 4 || got[0].Accepted {
		t.Fatalf("picker settlement = %+v", got)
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
