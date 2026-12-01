package session

import (
	"testing"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestSetInputSubmissionForwardsExplicitMode(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	want := input.Verbatim("café;still data")

	s.setInputSubmission(want)

	if len(uiMock.submissions) != 1 || uiMock.submissions[0] != want {
		t.Fatalf("explicit input updates = %+v, want [%+v]", uiMock.submissions, want)
	}
	if got := s.currentInput; got != want.Text {
		t.Fatalf("Session input mirror = %q, want %q", got, want.Text)
	}
	if got, wantCursor := s.currentCursor, len(want.Text); got != wantCursor {
		t.Fatalf("Session cursor mirror = %d, want %d", got, wantCursor)
	}
}

func TestInputCursorConvertsAtUIBoundary(t *testing.T) {
	s, _, uiMock := newTestSession(t)

	s.handleUIEvent(ui.InputChangedMsg{Text: "café gob", Cursor: 8})
	if got, want := s.currentCursor, len("café gob"); got != want {
		t.Fatalf("cursor after input change = %d, want %d", got, want)
	}

	s.handleUIEvent(ui.CursorMovedMsg{Cursor: 4})
	if got, want := s.currentCursor, len("café"); got != want {
		t.Fatalf("cursor after UI move = %d, want %d", got, want)
	}

	s.setInputCursor(4)
	if got, want := s.currentCursor, 3; got != want {
		t.Fatalf("cursor inside UTF-8 sequence = %d, want %d", got, want)
	}
	if got, want := uiMock.inputCursor[len(uiMock.inputCursor)-1], 3; got != want {
		t.Fatalf("widget cursor = %d, want %d", got, want)
	}

	s.setInputCursor(len("café"))
	if got, want := uiMock.inputCursor[len(uiMock.inputCursor)-1], 4; got != want {
		t.Fatalf("widget cursor after multibyte text = %d, want %d", got, want)
	}
}

func TestSearchStateIsIndependentFromScrollState(t *testing.T) {
	s, _, _ := newTestSession(t)

	s.handleUIEvent(ui.SearchStateChangedMsg(true))
	if !s.clientState.SearchActive {
		t.Fatal("search-active UI event did not update client state")
	}
	if s.clientState.Scrolled {
		t.Fatal("search marked output as scrolled")
	}

	s.handleUIEvent(ui.SearchStateChangedMsg(false))
	if s.clientState.SearchActive {
		t.Fatal("search-close UI event left client state active")
	}
}

func TestNamedEditorAppliesOnlySuccessfulResults(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		ok           bool
	}{
		{"multiline", "north\neast\n\tkill goblin  ", true},
		{"empty", "", true},
		{"cancelled", "ignored", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, display := newTestSession(t)
			s.currentInput = "keep me"
			display.openEditorFn = func(initial string) (string, bool) {
				if initial != "UI draft" {
					t.Fatalf("editor received %q", initial)
				}
				return tc.result, tc.ok
			}
			s.handleUIEvent(ui.OpenEditorMsg{Text: "UI draft"})
			want := "keep me"
			if tc.ok {
				want = tc.result
			}
			if s.currentInput != want {
				t.Fatalf("draft %q, want %q", s.currentInput, want)
			}
		})
	}
}

func TestAppliedDraftSupersedesQueuedTypingWithoutNotifyingAgain(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  changes = {}
  rune.hooks.on("input_changed", function(text) changes[#changes + 1] = text end)
  rune.input.set("script edit")
  rune.input.set_cursor(3)
 `)
	// The UI had already queued typing before it received the script's edit,
	// which then replaced that typing on screen. Observers never see it.
	s.handleUIEvent(ui.InputChangedMsg{Text: "older typing", Cursor: 12})
	if s.currentInput != "script edit" || s.currentCursor != 3 {
		t.Fatalf("mirror = %q at %d", s.currentInput, s.currentCursor)
	}
	assertSessionLua(t, s.engine, `assert(table.concat(changes, "|") == "script edit")`)

	// Typing after the edit is current and reaches observers.
	s.handleUIEvent(ui.InputChangedMsg{Text: "script edits", Cursor: 12, Rev: 2})
	assertSessionLua(t, s.engine, `assert(table.concat(changes, "|") == "script edit|script edits")`)
}

// A held key can run a second script edit before the UI applies the first.
// A report the UI made in between must not roll the mirror back, or the next
// edit repeats work the second one already did.
func TestStaleDraftReportKeepsNewerScriptEdit(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.handleUIEvent(ui.InputChangedMsg{Text: "go north west", Cursor: 13})
	assertSessionLua(t, s.engine, `rune.input.set("go north ")`)
	assertSessionLua(t, s.engine, `rune.input.set("go ")`)
	// The UI reports a cursor move made after applying only the first edit.
	s.handleUIEvent(ui.CursorMovedMsg{Cursor: 9, Rev: 1})
	if s.currentInput != "go " || s.currentCursor != 3 {
		t.Fatalf("mirror = %q at %d, want %q at 3", s.currentInput, s.currentCursor, "go ")
	}
	assertSessionLua(t, s.engine, `rune.input.set(rune.input.get() .. "east")`)
	if s.currentInput != "go east" {
		t.Fatalf("third edit built on %q", s.currentInput)
	}
}
