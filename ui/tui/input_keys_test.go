package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	runetext "github.com/mmcdole/rune/text"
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

func TestModifiedEscapeDoesNotCancelInternalModes(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*inputHarness)
		mode  inputMode
	}{
		{
			name: "draft_editor",
			setup: func(h *inputHarness) {
				h.in.setText("first\nsecond", 0)
			},
			mode: modeDraftEditor,
		},
		{
			name: "modal picker",
			setup: func(h *inputHarness) {
				h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
			},
			mode: modePickerModal,
		},
		{
			name: "inline picker",
			setup: func(h *inputHarness) {
				h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: true})
			},
			mode: modePickerInline,
		},
		{
			name: "search",
			setup: func(h *inputHarness) {
				h.in.showSearch(ui.SearchOptions{})
			},
			mode: modeSearch,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newInputHarness()
			tt.setup(h)
			h.events = nil
			before := h.in.search.view

			h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyEsc, Mod: tea.ModShift})

			if h.in.mode != tt.mode {
				t.Fatalf("modified Escape changed mode to %v, want %v", h.in.mode, tt.mode)
			}
			if selects := h.pickerSelects(); len(selects) != 0 {
				t.Fatalf("modified Escape settled picker: %v", selects)
			}
			if h.in.search.view != before {
				t.Fatal("modified Escape changed the search preview")
			}
		})
	}
}

// TestCtrlEInDraftEditorRequestsExternalEditor verifies the current draft reaches Session.
func TestCtrlEInDraftEditorRequestsExternalEditor(t *testing.T) {
	h := newInputHarness()
	draft := "one\ntwo"
	h.in.setText(draft, 0)
	h.events = nil

	h.in.handleKey(ctrlPress('e'))

	if len(h.events) != 1 || h.events[0] != (ui.OpenEditorMsg{Text: draft}) {
		t.Fatalf("external editor events = %v", h.events)
	}

	if got := h.in.value(); got != draft {
		t.Fatalf("Ctrl+E changed draft to %q, want %q", got, draft)
	}
	if len(h.submitted) != 0 {
		t.Fatalf("Ctrl+E submitted input: %+v", h.submitted)
	}
}

// TestReboundHomeOverridesInputCursor pins the override path the docs
// promise: a user bind on "home" wins over the widget's cursor
// movement even while a draft is in progress (non-printable bound keys
// are never gated on empty input).
func TestReboundHomeOverridesInputCursor(t *testing.T) {
	h := newInputHarness()
	h.in.keys["home"] = input.Binding{Enabled: true}

	h.in.handleKey(textPress("look"))
	h.in.handleKey(keyPress(tea.KeyHome))

	if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("home") {
		t.Fatalf("expected one home bind dispatch, got %v", binds)
	}
	if pos := h.in.cursor(); pos != len("look") {
		t.Fatalf("bound home moved the cursor to %d, want untouched at %d", pos, len("look"))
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

func TestKeypadEnterSubmitsNormalAndDraftEditorInput(t *testing.T) {
	tests := []struct {
		name  string
		draft string
		want  input.Submission
	}{
		{name: "normal input", draft: "look north", want: input.Command("look north")},
		{name: "draft_editor", draft: "say one\nsay two", want: input.Verbatim("say one\nsay two")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newInputHarness()
			h.in.setText(tt.draft, 0)
			h.events = nil

			h.in.handleKey(keyPress(tea.KeyKpEnter))

			if len(h.submitted) != 1 || h.submitted[0] != tt.want {
				t.Fatalf("keypad Enter submissions = %+v, want [%+v]", h.submitted, tt.want)
			}
			if binds := h.executeBinds(); len(binds) != 0 {
				t.Fatalf("keypad Enter dispatched a Lua bind: %v", binds)
			}
		})
	}
}

func TestNumpadBindUsesSameNameAcrossInputEncodings(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.KeyPressMsg
	}{
		{name: "DECKPAM", msg: tea.KeyPressMsg{Code: tea.KeyKp8}},
		{name: "kitty", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Text: "8"}},
		{name: "win32", msg: tea.KeyPressMsg{Code: '8', BaseCode: tea.KeyKp8, Text: "8"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newInputHarness()
			h.in.keys["numpad8"] = input.Binding{Enabled: true}

			h.in.handleKey(tt.msg)

			if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("numpad8") {
				t.Fatalf("numpad binds = %v, want [numpad8]", binds)
			}
			if got := h.in.value(); got != "" {
				t.Fatalf("bound numpad key typed %q", got)
			}
		})
	}
}

func TestModifiedNumpadBindUsesSameNameAcrossInputEncodings(t *testing.T) {
	encodings := []struct {
		name string
		msg  tea.KeyPressMsg
	}{
		{name: "DECKPAM", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Mod: tea.ModCtrl}},
		{name: "kitty", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Mod: tea.ModCtrl}},
		{name: "win32", msg: tea.KeyPressMsg{Code: '8', BaseCode: tea.KeyKp8, Text: "8", Mod: tea.ModCtrl}},
	}
	modes := []struct {
		name  string
		draft string
	}{
		{name: "normal", draft: "look"},
		{name: "draft_editor", draft: "say one\nsay two"},
	}

	for _, encoding := range encodings {
		for _, mode := range modes {
			t.Run(encoding.name+"/"+mode.name, func(t *testing.T) {
				h := newInputHarness()
				h.in.keys["ctrl+numpad8"] = input.Binding{Enabled: true}
				h.in.setText(mode.draft, 0)
				h.events = nil

				h.in.handleKey(encoding.msg)

				if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("ctrl+numpad8") {
					t.Fatalf("modified numpad binds = %v, want [ctrl+numpad8]", binds)
				}
				if got := h.in.value(); got != mode.draft {
					t.Fatalf("modified numpad key changed input to %q", got)
				}
			})
		}
	}
}

func TestNormalBoundKpNavigationWinsWithDraft(t *testing.T) {
	h := newInputHarness()
	h.in.keys["numpad8"] = input.Binding{Enabled: true}
	h.in.keys["up"] = input.Binding{Enabled: true}
	h.in.setText("look", 0)
	h.events = nil
	wantCursor := h.in.cursor()

	h.in.handleKey(keyPress(tea.KeyKpUp))

	if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("numpad8") {
		t.Fatalf("keypad Up binds = %v, want [numpad8]", binds)
	}
	if got := h.in.value(); got != "look" {
		t.Fatalf("bound keypad Up changed input to %q", got)
	}
	if got := h.in.cursor(); got != wantCursor {
		t.Fatalf("bound keypad Up moved cursor to %d, want %d", got, wantCursor)
	}
}

func TestUnboundKpNavigationActsAsNavigationKey(t *testing.T) {
	t.Run("bound base key dispatches", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["up"] = input.Binding{Enabled: true}

		h.in.handleKey(keyPress(tea.KeyKpUp))

		if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("up") {
			t.Fatalf("keypad Up binds = %v, want [up]", binds)
		}
	})

	t.Run("editing key moves the cursor", func(t *testing.T) {
		h := newInputHarness()
		h.in.setText("ab", 0)
		h.events = nil

		h.in.handleKey(keyPress(tea.KeyKpLeft))

		moved := false
		for _, ev := range h.events {
			if cur, ok := ev.(ui.CursorMovedMsg); ok && cur.Cursor == 1 {
				moved = true
			}
		}
		if !moved {
			t.Fatalf("keypad Left did not move the cursor: %v", h.events)
		}
	})
}

func TestDraftEditorKpNavigationUsesEditingBeforeBinds(t *testing.T) {
	t.Run("unmodified key stays local", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["numpad8"] = input.Binding{Enabled: true}
		h.in.setSize(80, 0)
		h.in.setText("one\ntwo", 0)
		h.events = nil

		h.in.handleKey(keyPress(tea.KeyKpUp))

		if binds := h.executeBinds(); len(binds) != 0 {
			t.Fatalf("draft editor dispatched keypad navigation bind: %v", binds)
		}
		if got := h.in.cursor(); got != 3 {
			t.Fatalf("keypad Up moved draft editor cursor to %d, want 3", got)
		}
		if got := h.in.value(); got != "one\ntwo" {
			t.Fatalf("keypad Up changed draft editor to %q", got)
		}
	})

	t.Run("consumed modified key stays local", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["ctrl+numpad7"] = input.Binding{Enabled: true}
		h.in.setText("one\ntwo", 0)
		h.events = nil

		h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyKpHome, Mod: tea.ModCtrl})

		if binds := h.executeBinds(); len(binds) != 0 {
			t.Fatalf("draft editor dispatched consumed keypad chord: %v", binds)
		}
		if got := h.in.cursor(); got != 0 {
			t.Fatalf("Ctrl+keypad Home moved draft editor cursor to %d, want 0", got)
		}
	})

	t.Run("unconsumed modified key keeps physical bind", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["ctrl+numpad8"] = input.Binding{Enabled: true}
		h.in.keys["ctrl+up"] = input.Binding{Enabled: true}
		h.in.setText("one\ntwo", 0)
		h.events = nil
		wantCursor := h.in.cursor()

		h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyKpUp, Mod: tea.ModCtrl})

		if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("ctrl+numpad8") {
			t.Fatalf("draft editor keypad chord binds = %v, want [ctrl+numpad8]", binds)
		}
		if got := h.in.cursor(); got != wantCursor {
			t.Fatalf("unconsumed keypad chord moved cursor to %d, want %d", got, wantCursor)
		}
	})

	t.Run("unconsumed unmodified key does not delegate", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["numpad5"] = input.Binding{Enabled: true}
		h.in.setText("one\ntwo", 0)
		h.events = nil

		h.in.handleKey(keyPress(tea.KeyKpBegin))

		if binds := h.executeBinds(); len(binds) != 0 {
			t.Fatalf("draft editor dispatched unmodified keypad bind: %v", binds)
		}
	})

	t.Run("unconsumed chord falls back to base bind", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["ctrl+up"] = input.Binding{Enabled: true}
		h.in.setText("one\ntwo", 0)
		h.events = nil

		h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyKpUp, Mod: tea.ModCtrl})

		if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("ctrl+up") {
			t.Fatalf("draft editor fallback binds = %v, want [ctrl+up]", binds)
		}
	})
}

func TestPickerKpNavigationFollowsModePolicy(t *testing.T) {
	t.Run("inline physical bind wins", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["numpad2"] = input.Binding{Enabled: true}
		h.in.keys["down"] = input.Binding{Enabled: true}
		h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: true})
		h.events = nil

		h.in.handleKey(keyPress(tea.KeyKpDown))

		if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("numpad2") {
			t.Fatalf("inline keypad binds = %v, want [numpad2]", binds)
		}
		selected, ok := h.in.picker.selectedItem()
		if !ok || selected.Value != "/connect" {
			t.Fatalf("inline physical bind moved selection to %+v", selected)
		}
	})

	t.Run("inline unbound key navigates locally", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["down"] = input.Binding{Enabled: true}
		h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: true})
		h.events = nil

		h.in.handleKey(keyPress(tea.KeyKpDown))

		if binds := h.executeBinds(); len(binds) != 0 {
			t.Fatalf("inline picker dispatched base bind: %v", binds)
		}
		selected, ok := h.in.picker.selectedItem()
		if !ok || selected.Value != "/disconnect" {
			t.Fatalf("inline keypad Down selected %+v, want /disconnect", selected)
		}
	})

	t.Run("modal always navigates locally", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["numpad2"] = input.Binding{Enabled: true}
		h.in.keys["down"] = input.Binding{Enabled: true}
		h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
		h.events = nil

		h.in.handleKey(keyPress(tea.KeyKpDown))

		if binds := h.executeBinds(); len(binds) != 0 {
			t.Fatalf("modal picker dispatched keypad bind: %v", binds)
		}
		selected, ok := h.in.picker.selectedItem()
		if !ok || selected.Value != "/disconnect" {
			t.Fatalf("modal keypad Down selected %+v, want /disconnect", selected)
		}
	})
}

// TestSearchModeTreatsKpNavigationAsNavigation guards both the trap-all rule
// and the direction of NumLock-off keypad navigation.
func TestSearchModeTreatsKpNavigationAsNavigation(t *testing.T) {
	h := newInputHarness()
	h.buf.append("thief one")
	h.buf.append("quiet row")
	h.buf.append("thief two")
	h.in.keys["numpad8"] = input.Binding{Enabled: true}
	h.in.keys["numpad2"] = input.Binding{Enabled: true}
	h.in.keys["up"] = input.Binding{Enabled: true}
	h.in.keys["down"] = input.Binding{Enabled: true}
	h.in.showSearch(ui.SearchOptions{Query: "thief"})
	h.events = nil

	selected, ok := h.in.search.selectedMatch()
	if !ok || selected.stripped != "thief two" {
		t.Fatalf("initial search selection = %+v, want thief two", selected)
	}

	h.in.handleKey(keyPress(tea.KeyKpUp))
	selected, ok = h.in.search.selectedMatch()
	if !ok || selected.stripped != "thief one" {
		t.Fatalf("keypad Up selected %+v, want thief one", selected)
	}

	h.in.handleKey(keyPress(tea.KeyKpDown))
	selected, ok = h.in.search.selectedMatch()
	if !ok || selected.stripped != "thief two" {
		t.Fatalf("keypad Down selected %+v, want thief two", selected)
	}
	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("search mode dispatched a keypad bind: %v", binds)
	}
}

func TestUnboundDECKPAMKeysTypeTheirCharacters(t *testing.T) {
	h := newInputHarness()

	h.in.handleKey(keyPress(tea.KeyKp8))
	h.in.handleKey(keyPress(tea.KeyKpMinus))
	h.in.handleKey(keyPress(tea.KeyKpEqual))

	if got := h.in.value(); got != "8-=" {
		t.Fatalf("unbound DECKPAM input = %q, want %q", got, "8-=")
	}
	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("unbound DECKPAM keys dispatched binds: %v", binds)
	}
}

func TestBoundNumpadEnterPrecedesSubmit(t *testing.T) {
	tests := []struct {
		name  string
		draft string
	}{
		{name: "normal", draft: "look"},
		{name: "draft_editor", draft: "say one\nsay two"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newInputHarness()
			h.in.keys["numpad_enter"] = input.Binding{Enabled: true}
			h.in.setText(tt.draft, 0)
			h.events = nil

			h.in.handleKey(keyPress(tea.KeyKpEnter))

			if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("numpad_enter") {
				t.Fatalf("numpad Enter binds = %v, want [numpad_enter]", binds)
			}
			if len(h.submitted) != 0 {
				t.Fatalf("bound numpad Enter submitted input: %+v", h.submitted)
			}
			if got := h.in.value(); got != tt.draft {
				t.Fatalf("bound numpad Enter changed draft to %q, want %q", got, tt.draft)
			}
		})
	}
}

func TestBoundCtrlNumpadEnterOverridesDefaultNewline(t *testing.T) {
	h := newInputHarness()
	h.in.keys["ctrl+numpad_enter"] = input.Binding{Enabled: true}
	h.in.setText("hello", 0)
	h.events = nil

	h.in.handleKey(ctrlPress(tea.KeyKpEnter))

	if got := h.in.value(); got != "hello" {
		t.Fatalf("input after Ctrl+numpad Enter = %q, want %q", got, "hello")
	}
	if binds := h.executeBinds(); len(binds) != 1 || binds[0] != ui.ExecuteBindMsg("ctrl+numpad_enter") {
		t.Fatalf("Ctrl+numpad Enter binding: %v", binds)
	}
}

// TestBracketedPasteBypassesPrintableBind guards the atomic-paste path: a
// one-character paste must be inserted as data even when that same printable
// key is configured as a hotkey for an empty input line.
func TestBracketedPasteBypassesPrintableBind(t *testing.T) {
	h := newInputHarness()
	h.in.keys["j"] = input.Binding{Enabled: true}

	h.in.handlePaste("j")

	if got := h.in.value(); got != "j" {
		t.Fatalf("pasted input = %q, want %q", got, "j")
	}
	if h.in.mode == modeDraftEditor {
		t.Fatal("single-line paste should retain the ordinary input UI")
	}
	if binds := h.executeBinds(); len(binds) != 0 {
		t.Fatalf("paste activated printable bind: %v", binds)
	}
	changes := h.inputChanges()
	if len(changes) != 1 || changes[0].Text != "j" || changes[0].Cursor != 1 {
		t.Fatalf("input changes = %+v, want one change to j at cursor 1", changes)
	}
}

func TestPasteMsgFiltersModalPickerWithoutChangingDraft(t *testing.T) {
	h := newInputHarness()
	h.in.showPicker(ui.PickerOptions{
		Items:      pickerTestItems,
		CallbackID: 1,
	})

	h.in.handlePaste("dis")

	if got := h.in.picker.query; got != "dis" {
		t.Fatalf("picker query after paste = %q, want %q", got, "dis")
	}
	if got := h.in.value(); got != "" {
		t.Fatalf("modal paste changed hidden draft to %q", got)
	}
	if h.in.mode != modePickerModal {
		t.Fatalf("modal paste changed mode to %v", h.in.mode)
	}
}

func TestPasteMsgEditsSearchQueryWithoutChangingDraft(t *testing.T) {
	h := newInputHarness()
	h.buf.append("a thief passes")
	h.in.showSearch(ui.SearchOptions{})

	h.in.handlePaste("thief")
	h.in.setSize(80, h.in.measureHeight(80, ui.MaxLayoutCells))

	view := runetext.StripANSI(h.in.view())
	if !strings.Contains(view, "Search: thief") {
		t.Fatalf("search view after paste does not contain query: %q", view)
	}
	if h.in.search.output.highlight == nil {
		t.Fatal("pasted query did not highlight a match")
	}
	if got := h.in.value(); got != "" {
		t.Fatalf("search paste changed hidden draft to %q", got)
	}
	if h.in.mode != modeSearch {
		t.Fatalf("search paste changed mode to %v", h.in.mode)
	}
}

func TestAltGrTextIsTypedInEveryInputMode(t *testing.T) {
	msg := altGrPress('q', "@")

	t.Run("normal", func(t *testing.T) {
		h := newInputHarness()
		h.in.keys["ctrl+alt+q"] = input.Binding{Enabled: true}
		h.in.setText("say ", 0)
		h.events = nil

		h.in.handleKey(msg)

		if got := h.in.value(); got != "say @" {
			t.Fatalf("AltGr input = %q, want %q", got, "say @")
		}
		if binds := h.executeBinds(); len(binds) != 0 {
			t.Fatalf("AltGr text dispatched a chord bind: %v", binds)
		}
	})

	t.Run("inline picker", func(t *testing.T) {
		h := newInputHarness()
		h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: true})
		h.in.setText("/", 0)
		h.events = nil

		h.in.handleKey(msg)

		if got := h.in.value(); got != "/@" {
			t.Fatalf("inline AltGr input = %q, want %q", got, "/@")
		}
	})

	t.Run("modal picker", func(t *testing.T) {
		h := newInputHarness()
		h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})

		h.in.handleKey(msg)

		if got := h.in.picker.query; got != "@" {
			t.Fatalf("modal AltGr query = %q, want %q", got, "@")
		}
	})

	t.Run("search", func(t *testing.T) {
		h := newInputHarness()
		h.in.showSearch(ui.SearchOptions{})

		h.in.handleKey(msg)
		h.in.setSize(80, h.in.measureHeight(80, ui.MaxLayoutCells))

		if view := runetext.StripANSI(h.in.view()); !strings.Contains(view, "Search: @") {
			t.Fatalf("search after AltGr input does not contain query: %q", view)
		}
	})

	t.Run("draft_editor", func(t *testing.T) {
		h := newInputHarness()
		h.in.setText("say\n", 0)
		h.events = nil

		h.in.handleKey(altGrPress('h', "ħ"))

		if got := h.in.value(); got != "say\nħ" {
			t.Fatalf("draft editor AltGr input = %q, want %q", got, "say\nħ")
		}
	})
}

// Regression for #134: a terminal can report Shift+Backspace separately.
func TestShiftBackspaceDeletesInEveryInputMode(t *testing.T) {
	for _, mode := range []string{"normal", "draft_editor", "inline", "modal", "search", "selected", "selected draft_editor"} {
		for _, tc := range []struct {
			name   string
			text   string
			cursor int
			want   string
		}{
			{"end", "HELLOÉ", 6, "HELLO"},
			{"middle", "HELLOÉ", 3, "HELOÉ"},
			{"start", "HELLOÉ", 0, "HELLOÉ"},
			{"empty", "", 0, ""},
		} {
			// Overlay queries append and delete at the end; they have no cursor.
			if (mode == "modal" || mode == "search") && (tc.name == "middle" || tc.name == "start") {
				continue
			}
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				h := newInputHarness()
				in := h.in
				in.setValue(tc.text)
				in.setCursor(tc.cursor, 0)
				value := in.value
				want := tc.want
				switch mode {
				case "draft_editor", "selected draft_editor":
					in.openDraftEditor(tc.text, tc.cursor)
				case "inline", "modal":
					h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, Inline: mode == "inline"})
					if mode == "modal" {
						in.picker.filter(tc.text)
						value = func() string { return in.picker.query }
					}
				case "search":
					h.in.showSearch(ui.SearchOptions{Query: tc.text})
					value = func() string { return in.search.query }
				}
				if mode == "selected" || mode == "selected draft_editor" {
					in.selectAll()
					want = ""
				}
				h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModShift})
				if got := value(); got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
			})
		}
	}
}

func TestShiftBackspaceBindingPrecedence(t *testing.T) {
	for _, mode := range []string{"normal", "inline", "draft_editor"} {
		t.Run(mode, func(t *testing.T) {
			h := newInputHarness()
			h.in.keys["shift+backspace"] = input.Binding{Enabled: true}
			h.in.setValue("HELLO")
			h.in.cursorEnd()
			if mode == "inline" {
				h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, Inline: true})
			}
			if mode == "draft_editor" {
				h.in.openDraftEditor("HELLO", 5)
			}
			h.events = nil
			h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModShift})
			var binds int
			for _, ev := range h.events {
				if key, ok := ev.(ui.ExecuteBindMsg); ok && string(key) == "shift+backspace" {
					binds++
				}
			}
			want, wantBinds := "HELLO", 1
			if mode == "draft_editor" {
				want, wantBinds = "HELL", 0
			}
			if got := h.in.value(); got != want || binds != wantBinds {
				t.Fatalf("text=%q binds=%d, want text=%q binds=%d", got, binds, want, wantBinds)
			}
		})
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
