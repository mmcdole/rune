package session

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/input"
	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// --- Draft and cursor synchronization ---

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

// --- Submission, input hooks and echo ---

func TestLocalEchoSanitizesHookOutputForDisplayAndControl(t *testing.T) {
	s, _, display := newTestSession(t)
	assertSessionLua(t, s.engine, `
		rune.hooks.on("input_echo", function()
			return "\27]52;c;ignored\7\27[2J\27[32mSafe\27[0m\7"
		end, {priority = 150})
	`)
	const want = "\x1b[32mSafe\x1b[0m"
	for _, enabled := range []bool{false, true} {
		if enabled {
			s.ctlBuf = ctl.NewOutputBuffer(4)
		}
		assertSessionLua(t, s.engine, `rune.input.echo("look")`)
		if got := display.drainPrinted(); !slices.Equal(got, []string{want}) {
			t.Fatalf("control enabled=%v: printed %q, want %q", enabled, got, want)
		}
	}
	got := s.ctlBuf.Query(ctl.OutputQuery{})
	if len(got) != 1 || got[0].Kind != ctl.KindLocal || got[0].Raw != want || got[0].Text != "Safe" {
		t.Fatalf("unexpected local output: %+v", got)
	}
}

func TestInputRewriteControlsEchoHistoryAndDispatch(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("rewrite input", `
		history_seen_by_input = -1
		history_seen_by_echo = -1
		rune.hooks.on("input", function(text)
			history_seen_by_input = #rune.history.get()
			assert(text == "north")
			return "east"
		end, { name = "test-rewrite", priority = 90 })
		rune.hooks.on("input_echo", function(text)
			history_seen_by_echo = #rune.history.get()
		end, { name = "test-history-before-echo", priority = 90 })
	`); err != nil {
		t.Fatal(err)
	}

	s.handleUIEvent(ui.InputSubmittedMsg{
		Submission: input.Command("north"),
		NextDraft:  "north",
	})

	if got := s.draft.text; got != "north" {
		t.Fatalf("retained editor draft = %q, want authored text", got)
	}
	if got := net.drainSent(); !slices.Equal(got, []string{"east"}) {
		t.Fatalf("wire submission = %q, want rewritten text", got)
	}
	if got := s.history; !slices.Equal(got, []input.Submission{input.Command("east")}) {
		t.Fatalf("history = %+v, want rewritten submission", got)
	}
	printed := uiMock.drainPrinted()
	if len(printed) != 1 || runetext.StripANSI(printed[0]) != "> east" {
		t.Fatalf("echo = %q, want rewritten submission", printed)
	}
	assertSessionLua(t, s.engine, `
		assert(history_seen_by_input == 0)
		assert(history_seen_by_echo == 0)
	`)
}

// TestInputHookEchoesWithInputEcho verifies the composition pattern from
// #128: an input hook consumes a line, echoes it with rune.input.echo, and
// the echo reaches the screen once and the session log through log-input-echo.
func TestInputHookEchoesWithInputEcho(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	logPath := filepath.Join(t.TempDir(), "echo.log")
	userInput(s, "/log start "+logPath)
	uiMock.drainPrinted()

	if err := s.engine.DoString("echo hook", `
		rune.hooks.on("input", function(text, ctx)
			if ctx.hidden or text ~= "twice" then return end
			rune.input.echo(text)
			rune.history.add(text)
			rune.send("look;look")
			return false
		end, { name = "test-echo-hook", priority = 60 })
	`); err != nil {
		t.Fatal(err)
	}
	userInput(s, "twice")

	if got := net.drainSent(); !slices.Equal(got, []string{"look", "look"}) {
		t.Fatalf("sent %q, want look twice", got)
	}
	printed := uiMock.drainPrinted()
	if len(printed) != 1 || runetext.StripANSI(printed[0]) != "> twice" {
		t.Fatalf("echo = %q, want one \"> twice\"", printed)
	}
	s.log.Stop()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "twice") {
		t.Errorf("log-input-echo did not log the echoed line:\n%s", data)
	}
}

func TestConsumedInputHasNoEchoHistoryOrDispatch(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("consume input", `
		rune.hooks.on("input", function()
			rune.echo("input rejected")
			return false
		end, { name = "test-consume", priority = 90 })
	`); err != nil {
		t.Fatal(err)
	}

	submitTestSubmission(s, input.Command("north"))

	if sent := net.drainSent(); len(sent) != 0 {
		t.Fatalf("consumed input sent %q", sent)
	}
	if history := s.history; len(history) != 0 {
		t.Fatalf("consumed input entered history: %+v", history)
	}
	printed := uiMock.drainPrinted()
	if len(printed) != 1 || !contains(printed, "input rejected") {
		t.Fatalf("printed = %q, want only consuming handler feedback (no local echo)", printed)
	}
}

func TestControlCommandRewriteHasNoEchoHistoryOrDispatch(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("rewrite command as multiline text", `
		rune.hooks.on("input", function()
			return "east\027west"
		end, { name = "test-structured-rewrite", priority = 90 })
	`); err != nil {
		t.Fatal(err)
	}

	submitTestSubmission(s, input.Command("north"))

	if sent := net.drainSent(); len(sent) != 0 {
		t.Fatalf("structured command rewrite sent %q", sent)
	}
	if history := s.history; len(history) != 0 {
		t.Fatalf("structured command rewrite entered history: %+v", history)
	}
	printed := uiMock.drainPrinted()
	if !contains(printed, "command rewrite must be valid command text") {
		t.Fatalf("structured command rewrite produced no useful error: %q", printed)
	}
	if len(printed) != 1 {
		t.Fatalf("structured command rewrite printed unexpected lines (local echo?): %q", printed)
	}
}

func TestSubmissionEventAppliesNextDraftBeforeInputHooks(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("observe submission ordering", `
		observed = {}
		rune.hooks.on("input_changed", function(text)
			observed[#observed + 1] = "changed:" .. text .. ":" .. rune.input.get()
		end, { priority = 1 })
		rune.hooks.on("input", function(text)
			observed[#observed + 1] = "input:" .. text .. ":" .. rune.input.get()
		end, { priority = 1 })
	`); err != nil {
		t.Fatal(err)
	}

	s.handleUIEvent(ui.InputSubmittedMsg{
		Submission: input.Command("café"),
		NextDraft:  "café",
	})

	if got := s.draft.text; got != "café" {
		t.Fatalf("input after accepted submission = %q, want retained draft", got)
	}
	if got := s.draft.cursor; got != len("café") {
		t.Fatalf("cursor after accepted submission = %d, want end", got)
	}
	assertSessionLua(t, s.engine, `
		assert(#observed == 2, "observed " .. table.concat(observed, " | "))
		assert(observed[1] == "changed:café:café", observed[1])
		assert(observed[2] == "input:café:café", observed[2])
	`)
}

func TestVerbatimSubmissionPreservesPhysicalLines(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	assertSessionLua(t, s.engine, `rune.alias.exact("aliased", "expanded")`)

	text := "  say hi;look  \r\n\t#2 north\r\n\r/quit\naliased\ntrailing  \n"
	submitTestSubmission(s, input.Verbatim(text))

	want := []string{"  say hi;look  ", "\t#2 north", "", "/quit", "aliased", "trailing  ", ""}
	got := net.drainSent()
	if len(got) != len(want) {
		t.Fatalf("sent %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sent[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	if history := s.history; len(history) != 1 || history[0] != input.Verbatim(strings.Join(want, "\n")) {
		t.Fatalf("structured history = %+v, want one verbatim submission", history)
	}
	echoed := uiMock.drainPrinted()
	if len(echoed) != len(want) {
		t.Fatalf("echoed %d physical lines, want %d: %q", len(echoed), len(want), echoed)
	}
	for _, line := range echoed {
		if strings.ContainsAny(line, "\r\n") {
			t.Fatalf("echo contains embedded line break: %q", line)
		}
	}
	select {
	case <-uiMock.done:
		t.Fatal("verbatim /quit was interpreted as a client command")
	default:
	}
}

func TestSubmissionEchoVisualizesControlsWithoutChangingWireData(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	raw := "safe\x1b]52;c;payload\a\tend\nnext\x00"
	submitTestSubmission(s, input.Verbatim(raw))

	wantSent := []string{"safe\x1b]52;c;payload\a\tend", "next\x00"}
	if got := net.drainSent(); len(got) != len(wantSent) || got[0] != wantSent[0] || got[1] != wantSent[1] {
		t.Fatalf("wire data = %q, want exact %q", got, wantSent)
	}

	echoed := uiMock.drainPrinted()
	if len(echoed) != 2 {
		t.Fatalf("echoed %d lines, want 2: %q", len(echoed), echoed)
	}
	plain := runetext.StripANSI(strings.Join(echoed, "\n"))
	for _, want := range []string{"␛]52", "␇", "\t", "␀"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("safe echo missing %q: %q", want, plain)
		}
	}
}

// --- Command batches and execution limits ---

func TestCommandBatchProcessesLinesAndKeepsHistory(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	source := "/lua rune.alias.exact('batch', 'answer 42')\n\tbatch\n/lua -- comment ends on this line\nbatch;look\n\n"
	submitTestSubmission(s, input.Command(source))
	if got := net.drainSent(); !slices.Equal(got, []string{"answer 42", "answer 42", "look"}) {
		t.Fatalf("batch output = %q", got)
	}
	if got := s.history; !slices.Equal(got, []input.Submission{input.Command(strings.Join(input.Command(source).Lines(), "\n"))}) {
		t.Fatalf("history = %+v", got)
	}
	if got := uiMock.drainPrinted(); len(got) != 4 {
		t.Fatalf("echo = %q", got)
	}
}

func TestLongSingleLineLuaExecutesOnce(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	payload := strings.Repeat("wrapped text ", 40)
	source := "/lua rune.send_raw('" + payload + "')"
	submitTestSubmission(s, input.Command(source))
	if got := net.drainSent(); !slices.Equal(got, []string{payload}) {
		t.Fatalf("long command sent %q", got)
	}
}

func TestSubmissionProcessesEachLineBeforeTheNextHook(t *testing.T) {
	for _, mode := range []input.SubmissionMode{input.ModeCommand, input.ModeVerbatim} {
		t.Run(mode.String(), func(t *testing.T) {
			s, net, _ := newTestSession(t)
			net.connected = true
			if err := s.engine.DoString("line ordering", `
				seen = {}
				rune.hooks.on("input", function(line, context)
					assert(not line:find("[\r\n]"))
					assert(#rune.history.get() == 0)
					seen[#seen + 1] = "input:" .. line
					if line == "skip" then return false end
					return line .. "!"
				end, {priority = 10})
				rune.hooks.on("input_echo", function(line)
					assert(#rune.history.get() == 0)
					seen[#seen + 1] = "echo:" .. line
				end, {priority = 10})
				local dispatch = rune.input._execute_input_line
				function rune.input._execute_input_line(line, mode, hidden)
					seen[#seen + 1] = "dispatch:" .. line
					return dispatch(line, mode, hidden)
				end
			`); err != nil {
				t.Fatal(err)
			}
			submitTestSubmission(s, input.Submission{Text: "first\nskip\nlast", Mode: mode})
			if got := net.drainSent(); !slices.Equal(got, []string{"first!", "last!"}) {
				t.Fatalf("sent %q", got)
			}
			assertSessionLua(t, s.engine, `assert(table.concat(seen, "|") == "input:first|echo:first!|dispatch:first!|input:skip|input:last|echo:last!|dispatch:last!")`)
			want := []input.Submission{{Text: "first!\nlast!", Mode: mode}}
			if got := s.history; !slices.Equal(got, want) {
				t.Fatalf("history = %+v", got)
			}
		})
	}
}

func TestEarlierCommandCanInstallHookForFollowingLines(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	submitTestSubmission(s, input.Command("/lua rune.hooks.on('input', function(line) if line == 'look' then return 'score' end end)\nlook"))
	if got := net.drainSent(); !slices.Equal(got, []string{"score"}) {
		t.Fatalf("sent %q", got)
	}
}

func TestHistoryExpansionSeesScriptHistoryAdditions(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	s.addHistorySubmission(input.Command("look"))
	submitTestSubmission(s, input.Command("/lua rune.history.add('score')\n!\n!missing\nnorth\n!"))
	if got := net.drainSent(); !slices.Equal(got, []string{"score", "north", "score"}) {
		t.Fatalf("sent %q", got)
	}
	want := []input.Submission{input.Command("look"), input.Command("score"), input.Command("/lua rune.history.add('score')\nscore\nnorth\nscore")}
	if got := s.history; !slices.Equal(got, want) {
		t.Fatalf("history = %+v", got)
	}
}

func TestSubmissionRejectsMultilineRewriteBeforeLaterHooks(t *testing.T) {
	for _, mode := range []input.SubmissionMode{input.ModeCommand, input.ModeVerbatim} {
		t.Run(mode.String(), func(t *testing.T) {
			s, net, _ := newTestSession(t)
			net.connected = true
			if err := s.engine.DoString("invalid rewrite", `
				rune.hooks.on("input", function(line) if line == "rewrite" then return "bad\ntext" end end, {priority = 10})
				late_seen = {}
                rune.hooks.on("input", function(line) late_seen[#late_seen + 1] = line end, {priority = 20})
			`); err != nil {
				t.Fatal(err)
			}
			submitTestSubmission(s, input.Submission{Text: "first\nrewrite\nlast", Mode: mode})
			assertSessionLua(t, s.engine, `assert(table.concat(late_seen, "|") == "first|last")`)
			if got := net.drainSent(); !slices.Equal(got, []string{"first", "last"}) {
				t.Fatalf("sent %q", got)
			}
		})
	}
}

func TestLargeInputRewritesReachDispatchAndHistory(t *testing.T) {
	s, net, _ := newTestSession(t)
	// This checks large rewrites, not execution speed. Leave room for race
	// and coverage overhead; the watchdog has its own test below.
	s.engine.CallTimeout = 30 * time.Second
	net.connected = true
	assertSessionLua(t, s.engine, `rune.hooks.on("input", function() return string.rep("x", 300 * 1024) end)`)
	submitTestSubmission(s, input.Command("first\nsecond\nthird"))
	line := strings.Repeat("x", 300*1024)
	want := []string{line, line, line}
	if got := net.drainSent(); !slices.Equal(got, want) {
		t.Fatalf("large rewrites sent %d lines", len(got))
	}
	if got := s.history; len(got) != 1 || got[0].Text != strings.Join(want, "\n") {
		t.Fatal("history did not preserve large rewrites")
	}
}

func TestQuitStopsFollowingSubmissionLines(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	submitTestSubmission(s, input.Command("north\n/quit\nsouth"))
	if got := net.drainSent(); !slices.Equal(got, []string{"north"}) {
		t.Fatalf("sent %q", got)
	}
}

func TestReloadWaitsUntilSubmissionFinishes(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("old alias", `rune.alias.exact("probe", "old")`); err != nil {
		t.Fatal(err)
	}
	submitTestSubmission(s, input.Command("/reload\nprobe"))
	if got := net.drainSent(); !slices.Equal(got, []string{"old"}) {
		t.Fatalf("sent before reload %q", got)
	}
	if !s.reloadPending {
		t.Fatal("reload was not requested")
	}
	s.applyPendingReload()
	submitTestSubmission(s, input.Command("probe"))
	if got := net.drainSent(); !slices.Equal(got, []string{"probe"}) {
		t.Fatalf("sent after reload %q", got)
	}
}

func TestFailingInputDispatcherIsNotRetried(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("broken dispatcher", `
		function rune.input._execute_input_line(text)
			rune.send_raw(text .. ":once")
			error("dispatch failed after send")
		end
	`); err != nil {
		t.Fatal(err)
	}

	submitTestSubmission(s, input.Command("north\nsouth"))
	if got, want := net.drainSent(), []string{"north:once"}; !slices.Equal(got, want) {
		t.Fatalf("dispatcher sends = %q, want no fallback duplicate %q", got, want)
	}
}

func TestCommandBatchContinuesAfterCommandErrors(t *testing.T) {
	for _, tc := range []struct{ name, setup, draft string }{
		{"unknown command", "", "north\n/missing\nsouth"},
		{"throwing command", `rune.command.add("broken", function() error("broken") end)`, "north\n/broken\nsouth"},
		{"throwing alias", `rune.alias.exact("broken", function() error("broken") end)`, "north\nbroken\nsouth"},
		{"invalid Lua", "", "north\n/lua invalid lua syntax\nsouth"},
		{"Lua runtime error", "", "north\n/lua error('broken')\nsouth"},
		{"alias recursion", `rune.alias.exact("loop", "loop")`, "north\nloop\nsouth"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, net, uiMock := newTestSession(t)
			net.connected = true
			if err := s.engine.DoString(tc.name, tc.setup); err != nil {
				t.Fatal(err)
			}
			submitTestSubmission(s, input.Command(tc.draft))
			if got := net.drainSent(); !slices.Equal(got, []string{"north", "south"}) {
				t.Fatalf("sent %q", got)
			}
			if printed := uiMock.drainPrinted(); len(printed) <= 3 {
				t.Fatalf("missing error: %q", printed)
			}
		})
	}
}

func TestCommandBatchHooksAndHistoryExpansion(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	s.addHistorySubmission(input.Command("look\nscore\n/echo ignored"))
	if err := s.engine.DoString("batch hooks", `
		seen = {}
		rune.hooks.on("input", function(line, context)
			assert(context.mode == "command")
			assert(#rune.history.get() == 1)
			seen[#seen + 1] = line
			if line == "rewrite" then return "say one;;two;!" end
		end, {priority = 50})
	`); err != nil {
		t.Fatal(err)
	}
	submitTestSubmission(s, input.Command("!\n/echo local\nrewrite\n\t\n!look"))
	if got := net.drainSent(); !slices.Equal(got, []string{"score", "say one;two", "!", "look"}) {
		t.Fatalf("sent %q", got)
	}
	assertSessionLua(t, s.engine, `assert(table.concat(seen, "|") == "score|/echo local|rewrite|look")`)
}

func TestHistoryReplaySelectsPhysicalLine(t *testing.T) {
	for _, tt := range []struct {
		name, previous, command string
		want                    []string
	}{
		{"multiline", "north\nkill rat\nlook", "!!", []string{"look"}},
		{"separator chain", "north;kill rat;look", "!!", []string{"north", "kill rat", "look"}},
		{"embedded replay", "north\nkill rat\nlook", "bla;!!;bla2", []string{"bla", "look", "bla2"}},
		{"prefix within batch", "north\nkill rat\nlook", "!ki", []string{"kill rat"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, net, _ := newTestSession(t)
			net.connected = true
			submitTestSubmission(s, input.Command(tt.previous))
			net.drainSent()
			if got := s.history; !slices.Equal(got, []input.Submission{input.Command(tt.previous)}) {
				t.Fatalf("history = %+v, want whole submission", got)
			}
			submitTestSubmission(s, input.Command(tt.command))
			if got := net.drainSent(); !slices.Equal(got, tt.want) {
				t.Fatalf("replayed %q, want %q", got, tt.want)
			}
		})
	}
}

func TestVerbatimSubmissionWithMissingHooks(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	assertSessionLua(t, s.engine, "rune.hooks = nil")
	submitTestSubmission(s, input.Verbatim("first\r\n\r/quit\r"))
	if got := net.drainSent(); !slices.Equal(got, []string{"first", "", "/quit", ""}) {
		t.Fatalf("verbatim fallback sends = %q", got)
	}
	if s.ctx.Err() != nil {
		t.Fatal("verbatim /quit was executed")
	}
}

func TestSubmissionFinishesPromptBeforeDraftObservers(t *testing.T) {
	s, _, display := newTestSession(t)
	s.draft.text = "north"
	serverData(s, "HP>")
	assertSessionLua(t, s.engine, `
  rune.hooks.on("input_changed", function(text)
   assert(text == "" and rune.input.get() == "")
   rune.echo("draft cleared")
  end)
 `)
	display.drainDisplayEvents()
	s.handleUIEvent(ui.InputSubmittedMsg{Submission: input.Command("north")})
	events := display.drainDisplayEvents()
	if len(events) < 2 || events[0] != "commit:HP>" || events[1] != "print:draft cleared" {
		t.Fatalf("submission display order = %q", events)
	}
}

func TestSubmissionStopsAfterInputHookDeadline(t *testing.T) {
	s, net, display := newTestSession(t)
	net.connected = true
	assertSessionLua(t, s.engine, `
  rune.hooks.on("input", function(text)
   if text == "stall" then
    while true do rune._strip_ansi("x") end
   end
  end, {priority = 1})
 `)
	// The whole submission shares this budget, and "first" must finish inside
	// it even on a loaded runner; the stall then runs until it expires.
	s.engine.CallTimeout = 500 * time.Millisecond
	submitTestSubmission(s, input.Command("first\nstall\n"+strings.Repeat("later\n", 100)))
	if got := net.drainSent(); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("sends after deadline = %q", got)
	}
	if got := s.history; !slices.Equal(got, []input.Submission{input.Command("first")}) {
		t.Fatalf("history after deadline = %+v", got)
	}
	printed := display.drainPrinted()
	// LuaJIT may let pcall report the interrupted handler before the Go
	// guard observes the deadline. Session must still report only once,
	// rather than retrying and reporting every remaining physical line, and
	// the interrupted hook is disabled once.
	reports, disabled := 0, 0
	for _, line := range printed {
		if strings.Contains(line, "[Error]") && strings.Contains(line, "interrupted") {
			reports++
		}
		if strings.Contains(line, "disabled after exceeding the script watchdog") {
			disabled++
		}
	}
	if reports != 1 || disabled != 1 || len(printed) > 4 {
		t.Fatalf("expected one interruption report and one disable notice, got %q", printed)
	}
	s.engine.CallTimeout = time.Second
	submitTestSubmission(s, input.Command("recovered"))
	if got := net.drainSent(); !slices.Equal(got, []string{"recovered"}) {
		t.Fatalf("next submission = %q", got)
	}
}

// --- Hidden input ---

// Regression: a line typed while the server hides input (a password
// prompt) reached tab completion's word cache and Up-arrow history.
// Input hooks now see context.hidden, and hidden lines aren't recorded.
func TestHiddenInputStaysOutOfCompletionAndHistory(t *testing.T) {
	for _, hidden := range []bool{true, false} {
		t.Run(fmt.Sprintf("hidden=%v", hidden), func(t *testing.T) {
			s, net, _ := newTestSession(t)
			net.connected = true
			if hidden {
				serverWire(s, []byte{bIAC, bWILL, optEcho})
			}
			assertSessionLua(t, s.engine, `
				seen_hidden = nil
				rune.hooks.on("input", function(_, ctx) seen_hidden = ctx.hidden end)
			`)
			userInput(s, "hunter2")

			recorded := false
			for _, entry := range s.history {
				if strings.Contains(entry.Text, "hunter2") {
					recorded = true
				}
			}
			if recorded == hidden {
				t.Fatalf("history recorded=%v for hidden=%v", recorded, hidden)
			}

			assertSessionLua(t, s.engine, fmt.Sprintf(`
				assert(seen_hidden == %v, "context.hidden = " .. tostring(seen_hidden))
				rune.input.set("hun")
			`, hidden))
			s.engine.HandleKeyBind("tab")
			want := "hunter2 "
			if hidden {
				want = "hun"
			}
			assertSessionLua(t, s.engine, fmt.Sprintf(`
				assert(rune.input.get() == %q, "input after Tab: " .. rune.input.get())
			`, want))
		})
	}
}

func TestSentHookSkipsHiddenInput(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	assertSessionLua(t, s.engine, `
		seen = {}
		rune.hooks.on("sent", function(line) table.insert(seen, line) end)
	`)
	serverWire(s, []byte{bIAC, bWILL, optEcho})
	userInput(s, "secret")
	assertSessionLua(t, s.engine, `rune.send_raw("scripted secret")`)
	serverWire(s, []byte{bIAC, bWONT, optEcho})
	userInput(s, "look")

	if got := net.drainSent(); !slices.Equal(got, []string{"secret", "scripted secret", "look"}) {
		t.Fatalf("sent = %q", got)
	}
	assertSessionLua(t, s.engine, `assert(#seen == 1 and seen[1] == "look")`)
}

// Passwords containing command syntax (!, ;, #N, aliases, or an unknown
// leading /) must be sent literally without leaking to scrollback, while
// known slash commands like /disconnect still work at a password prompt.
func TestHiddenInputSkipsCommandSyntaxAndDoesNotLeak(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	s.addHistorySubmission(input.Command("look"))
	assertSessionLua(t, s.engine, `rune.alias.exact("secret", "expanded")`)
	serverWire(s, []byte{bIAC, bWILL, optEcho})
	uiMock.drainPrinted()

	passwords := []string{"!mysecret", "!!", "a;b", "#2pass", "secret", "/notacommand"}
	for _, pw := range passwords {
		userInput(s, pw)
	}
	if got := net.drainSent(); !slices.Equal(got, passwords) {
		t.Fatalf("sent = %q, want literal passwords %q", got, passwords)
	}
	if printed := uiMock.drainPrinted(); len(printed) != 0 {
		t.Fatalf("hidden passwords leaked to output: %q", printed)
	}

	// Known slash commands still work while input is hidden.
	userInput(s, "/disconnect")
	if net.connected {
		t.Fatal("/disconnect did not run while input was hidden")
	}
}

// --- History retention and snapshots ---

func TestHistoryDedupAndTrim(t *testing.T) {
	s, _, _ := newTestSession(t)
	host := luaHost{s}

	for _, cmd := range []string{"a", "a", "b", "", "c", "d"} {
		host.HistoryAdd(cmd)
	}
	want := []input.Submission{input.Command("a"), input.Command("b"), input.Command("c"), input.Command("d")}
	if got := host.HistoryEntries(); !slices.Equal(got, want) {
		t.Fatalf("history = %v, want %v", got, want)
	}

	s.history = nil
	for i := range historyLimit + 5 {
		host.HistoryAdd(fmt.Sprintf("cmd-%d", i))
	}
	got := host.HistoryEntries()
	if len(got) != historyLimit {
		t.Fatalf("trimmed history len = %d, want %d", len(got), historyLimit)
	}
	if got[0] != input.Command("cmd-5") || got[len(got)-1] != input.Command(fmt.Sprintf("cmd-%d", historyLimit+4)) {
		t.Fatalf("trimmed history bounds = [%v .. %v]", got[0], got[len(got)-1])
	}
}

func TestHistorySnapshotSurvivesTrim(t *testing.T) {
	s, _, _ := newTestSession(t)
	host := luaHost{s}
	// Leave room for the first append to trim without reallocating.
	s.history = make([]input.Submission, 0, historyLimit+1)
	s.addHistorySubmission(input.Verbatim("original"))
	for i := 1; i < historyLimit; i++ {
		host.HistoryAdd(fmt.Sprintf("cmd-%d", i))
	}
	snapshot := host.HistoryEntries()
	want := slices.Clone(snapshot)
	host.HistoryAdd("first trim")
	afterTrim := host.HistoryEntries()
	host.HistoryAdd("second trim")
	if !slices.Equal(snapshot, want) {
		t.Fatal("trimming changed a retained history snapshot")
	}
	if afterTrim[0] != want[1] || afterTrim[historyLimit-1] != input.Command("first trim") {
		t.Fatal("later append changed the first trimmed snapshot")
	}
	if got := host.HistoryEntries(); got[0] != want[2] || got[historyLimit-1] != input.Command("second trim") {
		t.Fatal("live history failed to advance")
	}
}

func TestHistoryPreservesModeAndDedupesWholeSubmission(t *testing.T) {
	s, _, _ := newTestSession(t)
	host := luaHost{s}

	for _, entry := range []input.Submission{
		input.Command("same"),
		input.Command("same"), // exact adjacent duplicate
		input.Verbatim("same"),
		input.Verbatim("same"), // exact adjacent duplicate
		input.Command("next"),
	} {
		s.addHistorySubmission(entry)
	}

	want := []input.Submission{
		input.Command("same"),
		input.Verbatim("same"),
		input.Command("next"),
	}
	got := host.HistoryEntries()
	if len(got) != len(want) {
		t.Fatalf("structured history = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("structured history[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
