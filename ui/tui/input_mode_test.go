package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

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
			name:     "inline enter accepts",
			inline:   true,
			key:      keyPress(tea.KeyEnter),
			accepted: true,
			value:    "/connect",
		},
		{
			name:     "inline keypad enter accepts",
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
	previews := len(h.previews)

	h.in.handlePaste("thief")
	h.in.setSize(80, h.in.measureHeight(80, ui.MaxLayoutCells))

	view := runetext.StripANSI(h.in.view())
	if !strings.Contains(view, "Search: thief") {
		t.Fatalf("search view after paste does not contain query: %q", view)
	}
	if len(h.previews) != previews+1 || !h.previews[len(h.previews)-1] {
		t.Fatalf("search paste previews = %v, want one additional match preview", h.previews)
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
			cancels := h.cancels

			h.in.handleKey(tea.KeyPressMsg{Code: tea.KeyEsc, Mod: tea.ModShift})

			if h.in.mode != tt.mode {
				t.Fatalf("modified Escape changed mode to %v, want %v", h.in.mode, tt.mode)
			}
			if selects := h.pickerSelects(); len(selects) != 0 {
				t.Fatalf("modified Escape settled picker: %v", selects)
			}
			if h.cancels != cancels {
				t.Fatalf("modified Escape cancelled search: got %d cancels, want %d", h.cancels, cancels)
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

// TestSearchSettledOnEveryExit mirrors the picker invariant for search:
// every path out of modeSearch resets the mode and settles the
// output window exactly once - one commitSearch or one cancelSearch.
func TestSearchSettledOnEveryExit(t *testing.T) {
	cases := []struct {
		name    string
		exit    func(h *inputHarness)
		commits int
		cancels int
	}{
		{
			name:    "escape cancels",
			exit:    func(h *inputHarness) { h.in.handleKey(keyPress(tea.KeyEsc)) },
			cancels: 1,
		},
		{
			name:    "ctrl+c cancels",
			exit:    func(h *inputHarness) { h.in.handleKey(ctrlPress('c')) },
			cancels: 1,
		},
		{
			name:    "enter commits",
			exit:    func(h *inputHarness) { h.in.handleKey(keyPress(tea.KeyEnter)) },
			commits: 1,
		},
		{
			name:    "keypad enter commits",
			exit:    func(h *inputHarness) { h.in.handleKey(keyPress(tea.KeyKpEnter)) },
			commits: 1,
		},
		{
			name:    "SetText cancels once",
			exit:    func(h *inputHarness) { h.in.setText("go north", 0) },
			cancels: 1,
		},
		{
			name: "opening a picker cancels the search",
			exit: func(h *inputHarness) {
				h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1})
			},
			cancels: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newInputHarness()
			h.buf.append("a thief passes")
			h.in.showSearch(ui.SearchOptions{Query: "thief"})
			if h.in.mode != modeSearch {
				t.Fatalf("expected modeSearch after ShowSearch, got %v", h.in.mode)
			}
			if h.opens != 1 {
				t.Fatalf("expected one openSearch, got %d", h.opens)
			}

			tc.exit(h)

			if h.commits != tc.commits || h.cancels != tc.cancels {
				t.Fatalf("commits/cancels = %d/%d, want %d/%d",
					h.commits, h.cancels, tc.commits, tc.cancels)
			}
			if tc.name == "opening a picker cancels the search" {
				if h.in.mode != modePickerModal {
					t.Fatalf("expected modePickerModal after picker-over-search, got %v", h.in.mode)
				}
			} else if h.in.mode != modeNormal {
				t.Fatalf("expected modeNormal after exit, got %v", h.in.mode)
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
	if len(h.previews) != 1 || !h.previews[0] {
		t.Fatalf("open should preview the newest match, previews = %v", h.previews)
	}

	h.in.handleKey(keyPress(tea.KeyDown))
	h.in.handleKey(keyPress(tea.KeyUp))
	if len(h.previews) != 3 {
		t.Fatalf("selection moves should re-preview, previews = %v", h.previews)
	}

	// Editing the query re-previews; a query with no matches previews
	// ok=false (restores the snapshot).
	h.in.handleKey(textPress("zzz"))
	last := h.previews[len(h.previews)-1]
	if last {
		t.Fatal("no-match query must preview ok=false")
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
	if h.opens != 0 || len(h.previews) != 0 {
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

var inlineTestItems = append([]ui.PickerItem{
	{Text: "/gmcp", Description: "GMCP status and debugging", Value: "/gmcp"},
}, pickerTestItems...)

func newInlineHarness(typed string) *inputHarness {
	h := newInputHarness()
	h.in.showPicker(ui.PickerOptions{Items: inlineTestItems, CallbackID: 1, Inline: true, MatchDesc: true})
	h.in.setText(typed, 0)
	return h
}

// TestInlinePickerEnterCompletesBeforeSubmitting verifies that Enter on input
// that is not yet the highlighted item replaces the input with that item and
// submits nothing; the next Enter submits it.
func TestInlinePickerEnterCompletesBeforeSubmitting(t *testing.T) {
	tests := []struct {
		name  string
		typed string
		want  string
	}{
		{name: "partial name", typed: "/disc", want: "/disconnect"},
		{name: "description-only match", typed: "/status", want: "/gmcp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newInlineHarness(tt.typed)

			h.in.handleKey(keyPress(tea.KeyEnter))

			if len(h.submitted) != 0 || h.in.value() != tt.want || h.in.mode != modeNormal {
				t.Fatalf("value %q, submitted %v, mode %v; want %q, nothing submitted, picker closed",
					h.in.value(), h.submitted, h.in.mode, tt.want)
			}
			sel := h.pickerSelects()
			if len(sel) != 1 || !sel[0].Accepted || sel[0].Value != tt.want {
				t.Fatalf("picker result %+v, want accepted %q", sel, tt.want)
			}

			h.in.handleKey(keyPress(tea.KeyEnter))

			if len(h.submitted) != 1 || h.submitted[0] != input.Command(tt.want) {
				t.Fatalf("second Enter submitted %v, want [%q]", h.submitted, tt.want)
			}
		})
	}
}

// TestInlinePickerEnterSubmitsExactInput verifies that input naming an item
// exactly is submitted at once, even when another item is highlighted.
func TestInlinePickerEnterSubmitsExactInput(t *testing.T) {
	h := newInlineHarness("/connect")
	h.in.picker.selected = len(h.in.picker.filtered) - 1

	h.in.handleKey(keyPress(tea.KeyEnter))

	if len(h.submitted) != 1 || h.submitted[0] != input.Command("/connect") {
		t.Fatalf("submitted %v, want [\"/connect\"]", h.submitted)
	}
}

// TestInlinePickerArrowsPreviewInInput verifies that moving the highlight
// shows the item in the input without refiltering the list, that Enter then
// submits it, and that typing continues from it.
func TestInlinePickerArrowsPreviewInInput(t *testing.T) {
	h := newInlineHarness("/")
	listed := len(h.in.picker.filtered)

	h.in.handleKey(keyPress(tea.KeyDown))

	want := h.in.picker.filtered[1].Value
	if h.in.value() != want || len(h.in.picker.filtered) != listed || h.in.mode != modePickerInline {
		t.Fatalf("value %q, %d listed, mode %v; want %q, %d listed, picker open",
			h.in.value(), len(h.in.picker.filtered), h.in.mode, want, listed)
	}
	changes := h.inputChanges()
	if len(changes) == 0 || changes[len(changes)-1].Text != want {
		t.Fatalf("preview not reported to Session: %+v", changes)
	}

	h.in.handleKey(keyPress(tea.KeyEnter))

	if len(h.submitted) != 1 || h.submitted[0] != input.Command(want) {
		t.Fatalf("submitted %v, want [%q]", h.submitted, want)
	}

	h = newInlineHarness("/")
	h.in.handleKey(keyPress(tea.KeyDown))
	want = h.in.value() + "x"
	h.in.handleKey(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if h.in.value() != want || len(h.submitted) != 0 {
		t.Fatalf("typing after a preview: value %q, submitted %v; want %q", h.in.value(), h.submitted, want)
	}
}

// TestInlinePickerEscapeRestoresTyped verifies that cancelling the inline
// picker after a preview puts back what was typed.
func TestInlinePickerEscapeRestoresTyped(t *testing.T) {
	h := newInlineHarness("/con")
	h.in.handleKey(keyPress(tea.KeyDown))
	if h.in.value() == "/con" {
		t.Fatal("Down did not preview an item")
	}

	h.in.handleKey(keyPress(tea.KeyEsc))

	if h.in.value() != "/con" || h.in.mode != modeNormal || len(h.submitted) != 0 {
		t.Fatalf("value %q, mode %v, submitted %v; want \"/con\", picker closed, nothing submitted",
			h.in.value(), h.in.mode, h.submitted)
	}
	sel := h.pickerSelects()
	if len(sel) != 1 || sel[0].Accepted {
		t.Fatalf("picker result %+v, want one cancel", sel)
	}
}

// TestInlinePickerEnterCompletesWithoutReboundSubmit verifies that Enter
// leaves the accepted item in the input when submit is bound elsewhere.
func TestInlinePickerEnterCompletesWithoutReboundSubmit(t *testing.T) {
	h := newInputHarness()
	h.in.setBindings(input.Bindings{"ctrl+s": {Action: "input.submit", Enabled: true}})
	h.in.showPicker(ui.PickerOptions{Items: pickerTestItems, CallbackID: 1, Inline: true})
	h.in.setText("/disc", 0)

	h.in.handleKey(keyPress(tea.KeyEnter))

	if len(h.submitted) != 0 || h.in.value() != "/disconnect" {
		t.Fatalf("value %q, submitted %v; want \"/disconnect\" and no submit", h.in.value(), h.submitted)
	}
	changes := h.inputChanges()
	if len(changes) == 0 || changes[len(changes)-1].Text != "/disconnect" {
		t.Fatalf("completion not reported to Session: %+v", changes)
	}
}
