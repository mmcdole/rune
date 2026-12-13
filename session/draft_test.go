package session

import (
	"slices"
	"testing"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestSetInputSubmissionForwardsExplicitMode(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	want := input.Verbatim("café;still data")

	luaHost{s}.InputSetSubmission(want)

	if len(uiMock.submissions) != 1 || uiMock.submissions[0] != want {
		t.Fatalf("explicit input updates = %+v, want [%+v]", uiMock.submissions, want)
	}
	if got := s.draft.text; got != want.Text {
		t.Fatalf("Session input mirror = %q, want %q", got, want.Text)
	}
	if got, wantCursor := s.draft.cursor, len(want.Text); got != wantCursor {
		t.Fatalf("Session cursor mirror = %d, want %d", got, wantCursor)
	}
}

func TestInputCursorConvertsAtUIBoundary(t *testing.T) {
	s, _, uiMock := newTestSession(t)

	s.handleUIEvent(ui.InputChangedMsg{Text: "café gob", Cursor: 8})
	if got, want := s.draft.cursor, len("café gob"); got != want {
		t.Fatalf("cursor after input change = %d, want %d", got, want)
	}

	s.handleUIEvent(ui.CursorMovedMsg{Cursor: 4})
	if got, want := s.draft.cursor, len("café"); got != want {
		t.Fatalf("cursor after UI move = %d, want %d", got, want)
	}

	s.setInputCursor(4)
	if got, want := s.draft.cursor, 3; got != want {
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
			s.draft.text = "keep me"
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
			if s.draft.text != want {
				t.Fatalf("draft %q, want %q", s.draft.text, want)
			}
		})
	}
}

func TestScriptDraftChangesNotifyBeforeReturning(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  local seen = {}
  rune.hooks.on("input_changed", function(text)
   assert(rune.input.get() == text)
   seen[#seen + 1] = text
  end)
  rune.input.set("first")
  assert(#seen == 1 and seen[1] == "first")
  rune.input.set("first")
  assert(#seen == 1, "unchanged text notified twice")
  rune.input.set("second")
  assert(#seen == 2 and seen[2] == "second")
 `)
	if s.draft.text != "second" {
		t.Fatalf("draft = %q", s.draft.text)
	}
}

func TestDraftObserverCanEditDraftSynchronously(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  local seen = {}
  rune.hooks.on("input_changed", function(text)
   seen[#seen + 1] = text
   if text == "first" then rune.input.set("second") end
  end)
  rune.input.set("first")
  assert(table.concat(seen, "|") == "first|second")
  assert(rune.input.get() == "second")
 `)
	if s.draft.text != "second" {
		t.Fatalf("draft = %q", s.draft.text)
	}
}

func TestScriptDraftObserversSeeCanonicalText(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  local seen
  rune.hooks.on("input_changed", function(text) seen = text end)
  rune.input.set("one\r\ntwo\rthree")
  assert(seen == "one\ntwo\nthree")
  assert(rune.input.get() == seen)
 `)
	if s.draft.text != "one\ntwo\nthree" {
		t.Fatalf("draft = %q", s.draft.text)
	}
}

func TestCompletionUsesDraftAfterEarlierHookEditsIt(t *testing.T) {
	s, _, _ := newTestSession(t)
	userInput(s, "goblin kitten kitchen")
	assertSessionLua(t, s.engine, `
		rune.hooks.on("input_changed", function(text)
			if text == "go" then rune.input.set("ki") end
		end, {priority = 10})
		rune.input.set("go")
	`)
	// The outer event still says "go" when completion runs. Both Tab
	// presses must use the matches for the replacement draft.
	for _, want := range []string{"kitchen ", "kitten "} {
		s.engine.HandleKeyBind("tab")
		if s.draft.text != want || s.draft.cursor != len(want) {
			t.Fatalf("after Tab: %q at %d, want %q at %d", s.draft.text, s.draft.cursor, want, len(want))
		}
	}
}

func TestSameTextRestoreAndEditorStillApplyDraft(t *testing.T) {
	s, _, display := newTestSession(t)
	assertSessionLua(t, s.engine, `
		changes = {}
		rune.hooks.on("input_changed", function(text)
			changes[#changes + 1] = text
		end)
		rune.input.set("café\r\nlook")
		rune.input.set_cursor(0)
		rune._input.restore("café\rlook", "verbatim")
		assert(#changes == 1 and changes[1] == "café\nlook")
	`)
	want := input.Verbatim("café\nlook")
	if len(display.submissions) != 1 || display.submissions[0] != want || s.draft.cursor != len(want.Text) || s.draft.rev != 3 {
		t.Fatalf("restore = %+v, cursor %d revision %d", display.submissions, s.draft.cursor, s.draft.rev)
	}
	display.openEditorFn = func(string) (string, bool) { return "café\r\nlook", true }
	s.handleUIEvent(ui.OpenEditorMsg{})
	display.openEditorFn = func(string) (string, bool) { return "new\rdraft", true }
	s.handleUIEvent(ui.OpenEditorMsg{})
	assertSessionLua(t, s.engine, `assert(#changes == 2 and changes[2] == "new\ndraft")`)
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
	if s.draft.text != "script edit" || s.draft.cursor != 3 {
		t.Fatalf("mirror = %q at %d", s.draft.text, s.draft.cursor)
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
	if s.draft.text != "go " || s.draft.cursor != 3 {
		t.Fatalf("mirror = %q at %d, want %q at 3", s.draft.text, s.draft.cursor, "go ")
	}
	assertSessionLua(t, s.engine, `rune.input.set(rune.input.get() .. "east")`)
	if s.draft.text != "go east" {
		t.Fatalf("third edit built on %q", s.draft.text)
	}
}

func TestQueuedTextSurvivesCursorPush(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.handleUIEvent(ui.InputChangedMsg{Text: "ab", Cursor: 2})
	rev := s.draft.rev
	s.setInputCursor(1)
	// Both edits were queued before the editor saw the cursor move. Clamp
	// each independently, even when the first edit temporarily empties it.
	s.handleUIEvent(ui.InputChangedMsg{Text: "", Cursor: 0, Rev: rev})
	s.handleUIEvent(ui.InputChangedMsg{Text: "界b", Cursor: 2, Rev: rev})
	if s.draft.text != "界b" || s.draft.cursor != len("界") {
		t.Fatalf("got %q cursor %d", s.draft.text, s.draft.cursor)
	}
	s.handleUIEvent(ui.CursorMovedMsg{Cursor: 2, Rev: rev})
	if s.draft.cursor != len("界") {
		t.Fatal("stale cursor replaced the script cursor")
	}
}

type pickerDraftDisplay struct {
	*mockUI
	picker ui.PickerOptions
	edit   string
}

func (r *pickerDraftDisplay) ShowPicker(p ui.PickerOptions)    { r.picker = p }
func (r *pickerDraftDisplay) SetInput(text string, rev uint64) { r.edit = text }

func TestInlinePickerEditSurvivesSubmission(t *testing.T) {
	s, net, m := newTestSession(t)
	net.connected = true
	display := &pickerDraftDisplay{mockUI: m}
	s.ui = display
	assertSessionLua(t, s.engine, `
 rune.ui.picker.show({mode="inline",items={"look"},on_select=function() rune.input.set("next") end})
 `)
	rev := s.draft.rev
	s.handleUIEvent(ui.PickerSelectMsg{CallbackID: display.picker.CallbackID, Value: "look", Accepted: true})
	if display.edit != "next" || s.draft.text != "next" {
		t.Fatal("callback did not edit draft")
	}
	s.handleUIEvent(ui.InputSubmittedMsg{Submission: input.Command("look"), Rev: rev})
	if got := net.drainSent(); !slices.Equal(got, []string{"look"}) {
		t.Fatalf("original submission = %q", got)
	}
	if display.edit != s.draft.text {
		t.Fatalf("last SetInput = %q; Session draft = %q", display.edit, s.draft.text)
	}
}
