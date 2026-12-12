package lua

// Tests for input.lua, history.lua, and completion.lua: history navigation,
// input pipeline fallback, and tab completion. The MockHost input state stands
// in for the real input widget. Only simulated user edits notify draft changes
// manually.

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
)

// typeInput simulates the user typing: the widget updates its state,
// then the UI notifies the session, which fires input_changed.
func typeInput(engine *Engine, host *MockHost, text string) {
	host.InputSet(text)
	engine.NotifyDraftChanged(text)
}

func assertInput(t *testing.T, host *MockHost, want string) {
	t.Helper()
	if got := host.InputGet(); got != want {
		t.Errorf("input = %q, want %q", got, want)
	}
}

func assertCursor(t *testing.T, host *MockHost, want int) {
	t.Helper()
	if got := host.InputGetCursor(); got != want {
		t.Errorf("cursor = %d, want %d", got, want)
	}
}

func assertInputMode(t *testing.T, host *MockHost, want input.SubmissionMode) {
	t.Helper()
	if got := host.InputMode; got != want {
		t.Errorf("input mode = %s, want %s", got, want)
	}
}

func TestHistoryNavigationCyclesWithEmptyDraft(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.History = []input.Submission{
		input.Command("alpha"), input.Command("bravo"), input.Command("charlie"),
	}

	// Up walks newest -> oldest and sticks at the oldest entry.
	for _, want := range []string{"charlie", "bravo", "alpha", "alpha"} {
		engine.HandleKeyBind("up")
		assertInput(t, host, want)
	}

	// Down walks back and lands on the (empty) draft.
	for _, want := range []string{"bravo", "charlie", ""} {
		engine.HandleKeyBind("down")
		assertInput(t, host, want)
	}
}

func TestHistoryNavigationPrefixMatching(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.History = []input.Submission{
		input.Command("north"), input.Command("say hi"), input.Command("nod"),
	}

	// A typed prefix restricts navigation to matching entries.
	typeInput(engine, host, "n")

	engine.HandleKeyBind("up")
	assertInput(t, host, "nod")
	engine.HandleKeyBind("up")
	assertInput(t, host, "north") // skips "say hi"
	engine.HandleKeyBind("up")
	assertInput(t, host, "north") // no older match

	engine.HandleKeyBind("down")
	assertInput(t, host, "nod")
	engine.HandleKeyBind("down")
	assertInput(t, host, "n") // back to the draft
}

func TestHistoryNavigationResetOnExternalEdit(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.History = []input.Submission{input.Command("look"), input.Command("smile")}

	engine.HandleKeyBind("up")
	assertInput(t, host, "smile")

	// The user edits the recalled entry; the next Up must not treat
	// the edit as a history position.
	host.InputSet("smile!")
	engine.HandleKeyBind("up")
	// New draft is "smile!", which matches nothing - input unchanged.
	assertInput(t, host, "smile!")
}

func TestHistoryNavigationResetOnSubmit(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.History = []input.Submission{input.Command("first"), input.Command("second")}

	engine.HandleKeyBind("up")
	engine.HandleKeyBind("up")
	assertInput(t, host, "first")

	// Submitting input resets navigation (input hook at priority 1).
	dispatchTestCommand(engine, "go")
	host.InputSet("")

	engine.HandleKeyBind("up")
	assertInput(t, host, "second") // back at the newest entry
}

func TestHistoryNavigationRestoresSubmissionMode(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.History = []input.Submission{
		input.Command("same"),
		input.Verbatim("same"),
	}

	engine.HandleKeyBind("up")
	assertInput(t, host, "same")
	assertInputMode(t, host, input.ModeVerbatim)

	// Equal text with a different mode is a distinct older entry.
	engine.HandleKeyBind("up")
	assertInput(t, host, "same")
	assertInputMode(t, host, input.ModeCommand)

	engine.HandleKeyBind("down")
	assertInputMode(t, host, input.ModeVerbatim)
	engine.HandleKeyBind("down")
	assertInput(t, host, "")
	assertInputMode(t, host, input.ModeCommand)
}

func TestHistoryPublicAndInternalAPIs(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	if err := engine.DoString("empty_history", `assert(#rune.history.get() == 0)`); err != nil {
		t.Fatal(err)
	}
	host.History = []input.Submission{
		input.Command("north"),
		input.Verbatim("say hi;look"),
		input.Command("north\nlook"),
		input.Verbatim("north"),
	}

	script := `
		assert(select("#", rune.history.get()) == 1)
		local public = rune.history.get()
		assert(#public == 4 and public[1] == "north" and public[2] == "say hi;look")
		assert(public[3] == "north\nlook" and public[4] == "north")
		public[1] = "changed"
		assert(rune.history.get()[1] == "north")
		local snapshot = rune._history.snapshot()
		local text, mode = snapshot:at(1)
		assert(text == "north" and mode == "verbatim")
		text, mode = snapshot:at(4)
		assert(text == "north" and mode == "command")
		assert(snapshot:at(0) == nil and snapshot:at(5) == nil)
	`
	if err := engine.DoString("history_apis", script); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryAddRejectsTerminalControls(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("structured_history", `
		rune.history.add("north")
		local ok, err = pcall(rune.history.add, "one\027two")
		assert(not ok, "rune.history.add accepted terminal controls")
		assert(tostring(err):find("rune.history.add only accepts valid command text", 1, true), tostring(err))
	`); err != nil {
		t.Fatal(err)
	}
	if got, want := host.History, []input.Submission{input.Command("north")}; !slices.Equal(got, want) {
		t.Fatalf("history after rejected command = %+v, want %+v", got, want)
	}
}

func TestHistoryPickerKeepsSnapshotAndPosition(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.InputSet("sa")
	host.History = []input.Submission{input.Command("same"), input.Verbatim("same")}

	engine.HandleKeyBind("ctrl+r")
	picker := host.PickerCalls[0]
	if picker.Items[0].Description != "verbatim" || picker.Items[1].Description != "" {
		t.Fatalf("picker lost modes: %+v", picker.Items)
	}
	engine.OnPickerResult(picker.CallbackID, picker.Items[1].Value, true)
	assertInputMode(t, host, input.ModeCommand)
	assertInput(t, host, "same")
	engine.HandleKeyBind("down")
	assertInputMode(t, host, input.ModeVerbatim)
	engine.HandleKeyBind("down")
	assertInput(t, host, "sa")

	engine.HandleKeyBind("ctrl+r")
	picker = host.PickerCalls[1]
	host.History = []input.Submission{input.Command("changed")}
	engine.OnPickerResult(picker.CallbackID, picker.Items[0].Value, true)
	assertInput(t, host, "same")
	assertInputMode(t, host, input.ModeVerbatim)
}

func TestHistoryPickerCancellationAndReload(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.InputSet("draft")
	host.History = []input.Submission{input.Verbatim("old")}
	engine.HandleKeyBind("ctrl+r")
	cancelled := host.PickerCalls[0]
	engine.OnPickerResult(cancelled.CallbackID, "", false)
	engine.OnPickerResult(cancelled.CallbackID, cancelled.Items[0].Value, true)
	assertInput(t, host, "draft")

	engine.HandleKeyBind("ctrl+r")
	stale := host.PickerCalls[1]
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	loadTestCoreScripts(t, engine)
	host.History = []input.Submission{input.Command("new")}
	engine.HandleKeyBind("ctrl+r")
	current := host.PickerCalls[2]
	engine.OnPickerResult(stale.CallbackID, stale.Items[0].Value, true)
	assertInput(t, host, "draft")
	engine.OnPickerResult(current.CallbackID, current.Items[0].Value, true)
	assertInput(t, host, "new")
	assertInputMode(t, host, input.ModeCommand)
}

func TestHistoryPickerRestoresVerbatimMode(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	verbatim := "say hi;look\n\tsecond\x1b"
	host.InputSet("draft")
	host.History = []input.Submission{
		input.Command("north"),
		input.Verbatim(verbatim),
	}

	engine.HandleKeyBind("ctrl+r")
	if len(host.PickerCalls) != 1 {
		t.Fatalf("picker calls = %d, want 1", len(host.PickerCalls))
	}
	picker := host.PickerCalls[0]
	if len(picker.Items) != 2 {
		t.Fatalf("picker items = %+v, want 2", picker.Items)
	}
	newest := picker.Items[0]
	if newest.Text != verbatim || newest.Description != "verbatim" {
		t.Fatalf("newest picker item = %+v, want labelled verbatim entry", newest)
	}
	engine.OnPickerResult(picker.CallbackID, newest.Value, true)
	assertInput(t, host, verbatim)
	assertInputMode(t, host, input.ModeVerbatim)

	// Picker recall adopts the same state as arrow-key recall, so Down from
	// the newest entry returns to the original command draft and its mode.
	engine.HandleKeyBind("down")
	assertInput(t, host, "draft")
	assertInputMode(t, host, input.ModeCommand)
}

func TestInputSetPreservesSubmissionModeButRestoreForcesMode(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.InputSetSubmission(input.Verbatim("one line"))

	if err := engine.DoString("sticky_set", `rune.input.set("edited")`); err != nil {
		t.Fatal(err)
	}
	assertInput(t, host, "edited")
	assertInputMode(t, host, input.ModeVerbatim)

	if err := engine.DoString("force_command", `rune._input.restore("edited", "command")`); err != nil {
		t.Fatal(err)
	}
	assertInputMode(t, host, input.ModeCommand)
}

func TestClearInputBinds(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	host.InputSet("another one")
	engine.HandleKeyBind("ctrl+u")
	assertInput(t, host, "")
}

func TestTabCompletionFromServerOutput(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	// Server output seeds the word cache.
	engine.OnOutput(text.NewLine("The goblin guard grumbles"))

	typeInput(engine, host, "gob")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "goblin ")
	assertCursor(t, host, 7)
}

func TestTabCompletionCyclesByRecency(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.OnOutput(text.NewLine("gold goblet goblin"))

	typeInput(engine, host, "go")

	// Tab cycles newest-first and wraps; Shift+Tab goes backward.
	steps := []struct{ key, want string }{
		{"tab", "goblin "},
		{"tab", "goblet "},
		{"tab", "gold "},
		{"tab", "goblin "}, // wrap
		{"shift+tab", "gold "},
	}
	for _, step := range steps {
		engine.HandleKeyBind(step.key)
		assertInput(t, host, step.want)
	}
}

func TestTabCompletionResetsWhenTypingContinues(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.OnOutput(text.NewLine("gold goblin"))

	typeInput(engine, host, "go")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "goblin ") // most recent match wins

	// Typing something new abandons the cycle and re-matches.
	typeInput(engine, host, "gox")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "gox") // no matches for "gox" - Tab is a no-op
}

func TestTabCompletionIgnoresShortPrefixAndInput(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.OnOutput(text.NewLine("goblin"))

	// One-character prefixes never match.
	typeInput(engine, host, "g")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "g")

	// User input also seeds the cache.
	dispatchTestCommand(engine, "brandish sword")
	typeInput(engine, host, "bra")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "brandish ")
}

// The word cache caps at 5,000 entries (MAX_WORDS in completion.lua) and
// evicts in insertion order: past the cap the oldest words stop
// completing while newer ones still do. Pins the contract, not the
// data structure.
func TestTabCompletionCacheEvictsOldestBeyondCap(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	// Ten distinct "old" words, then verify they complete.
	var old strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&old, "oldword%02d ", i)
	}
	engine.OnOutput(text.NewLine(old.String()))

	typeInput(engine, host, "oldwor")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "oldword10 ") // most recent match first

	// 5,000 distinct filler words: exactly enough to evict the ten
	// oldest entries and nothing else.
	for line := 0; line < 50; line++ {
		var b strings.Builder
		for j := 1; j <= 100; j++ {
			fmt.Fprintf(&b, "fill%04d ", line*100+j)
		}
		engine.OnOutput(text.NewLine(b.String()))
	}

	// The old words are gone: Tab is a no-op.
	typeInput(engine, host, "oldwor")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "oldwor")

	// Surviving filler words still complete, newest match first.
	typeInput(engine, host, "fill49")
	engine.HandleKeyBind("tab")
	assertInput(t, host, "fill4999 ")
}

func TestCompletionMidLineInsertsWithoutTrailingSpace(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.OnOutput(text.NewLine("goblin"))

	// Complete in the middle of the line: "kill gob| now".
	host.InputSet("kill gob now")
	host.InputSetCursor(8)
	engine.NotifyDraftChanged(host.InputGet())

	engine.HandleKeyBind("tab")
	// Mid-line completions get no trailing space.
	assertInput(t, host, "kill goblin now")
	assertCursor(t, host, 11)
}

func TestCompletionMidLineWithMultibyteInput(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.OnOutput(text.NewLine("goblin"))

	host.InputSet("café gob now")
	host.InputSetCursor(len("café gob"))
	engine.NotifyDraftChanged(host.InputGet())

	engine.HandleKeyBind("tab")
	assertInput(t, host, "café goblin now")
	assertCursor(t, host, len("café goblin"))
}

func TestScriptDraftChangesNotifyBeforeReturning(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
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
	assertInput(t, host, "second")
}

func TestDraftObserverCanEditDraftSynchronously(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
  local seen = {}
  rune.hooks.on("input_changed", function(text)
   seen[#seen + 1] = text
   if text == "first" then rune.input.set("second") end
  end)
  rune.input.set("first")
  assert(table.concat(seen, "|") == "first|second")
  assert(rune.input.get() == "second")
 `)
	assertInput(t, host, "second")
}

func TestScriptDraftObserversSeeCanonicalText(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
  local seen
  rune.hooks.on("input_changed", function(text) seen = text end)
  rune.input.set("one\r\ntwo\rthree")
  assert(seen == "one\ntwo\nthree")
  assert(rune.input.get() == seen)
 `)
	assertInput(t, host, "one\ntwo\nthree")
}

// rune._history.find walks history one entry at a time in Go, so Up and Down
// never copy the whole list into Lua.
func TestHistoryFind(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.History = []input.Submission{
		input.Command("say hi"), input.Command("kill rat"), input.Command("say bye"),
	}

	assertLua(t, engine, `
		local function check(want_pos, want_text, prefix, from, step)
			local pos, text, mode = rune._history.find(prefix, from, step)
			assert(pos == want_pos, ("find(%q, %d, %d) pos = %s, want %s"):format(
				prefix, from, step, tostring(pos), tostring(want_pos)))
			assert(text == want_text, ("find(%q, %d, %d) text = %s"):format(
				prefix, from, step, tostring(text)))
			if pos then assert(mode == "command", "mode = " .. tostring(mode)) end
		end

		-- Positions count from the newest entry (1 = "say bye").
		check(1, "say bye", "", 1, 1)       -- empty prefix: the entry at from
		check(3, "say hi", "", 3, -1)
		check(1, "say bye", "say", 1, 1)    -- older, from the newest
		check(3, "say hi", "say", 2, 1)     -- skips "kill rat"
		check(1, "say bye", "say", 2, -1)   -- newer
		check(2, "kill rat", "kill", 3, -1)
		check(nil, nil, "cast", 1, 1)       -- no match
		check(nil, nil, "", 4, 1)           -- past the oldest
		check(nil, nil, "", 0, -1)          -- past the newest

		assert(not pcall(rune._history.find, "", 1, 2), "step other than 1/-1 raises")
	`)
}

func TestHistoryNavigationResetsWhenEntryTrimmed(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.History = []input.Submission{
		input.Command("alpha"), input.Command("bravo"),
	}

	engine.HandleKeyBind("up")
	engine.HandleKeyBind("up")
	assertInput(t, host, "alpha")

	// History trimmed at its limit: the shown entry's position is gone.
	host.History = host.History[1:]
	engine.HandleKeyBind("down")
	assertInput(t, host, "alpha") // reset to the draft, input left as is
	engine.HandleKeyBind("up")
	assertInput(t, host, "alpha") // a new search from the draft "alpha": none
}

func TestMissingInputDispatcherUsesGoFallback(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("remove dispatcher", `rune.input._execute_input_line = nil`); err != nil {
		t.Fatal(err)
	}

	dispatchTestCommand(engine, "north")
	dispatchTestLine(engine, input.Line{Text: "/quit", Mode: input.ModeVerbatim})
	dispatchTestCommand(engine, "/quit")
	dispatchTestCommand(engine, "/reload")

	if got, want := host.DrainNetworkCalls(), []string{"north", "/quit"}; !slices.Equal(got, want) {
		t.Fatalf("fallback sends = %q, want %q", got, want)
	}
	if !host.QuitCalled || host.ReloadCalls != 1 {
		t.Fatalf("fallback escape hatches: quit=%v reload=%d", host.QuitCalled, host.ReloadCalls)
	}
}

func TestMalformedInputHookResultCancelsLine(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("malformed hooks", `
		function rune.hooks._call()
			return true
		end
	`); err != nil {
		t.Fatal(err)
	}

	if dispatchTestCommand(engine, "north") {
		t.Fatal("malformed input-hook result was accepted")
	}
	if sent := host.DrainNetworkCalls(); len(sent) != 0 {
		t.Fatalf("malformed input-hook result sent %q", sent)
	}
	warned := false
	for _, line := range host.DrainPrintCalls() {
		warned = warned || strings.Contains(line, "core Lua pipeline is incomplete")
	}
	if !warned {
		t.Fatal("malformed input-hook result produced no visible warning")
	}
}

func TestInputLineRejectsInvalidRewrites(t *testing.T) {
	for _, tc := range []struct{ name, setup string }{
		{"terminal control", `rune.hooks.on("input", function() return string.char(27) end)`},
		{"multiline", `rune.hooks.on("input", function() return "north\nsouth" end)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, host, cleanup := setupTest(t)
			defer cleanup()
			if err := engine.DoString(tc.name, tc.setup); err != nil {
				t.Fatal(err)
			}
			if dispatchTestCommand(engine, "north") {
				t.Fatal("invalid rewrite accepted")
			}
			if got := host.DrainNetworkCalls(); len(got) != 0 {
				t.Fatalf("sent %q", got)
			}
		})
	}
}

func TestMissingInputPreparationUsesGoFallback(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `rune.input = nil`)
	dispatchTestCommand(engine, "north")
	dispatchTestCommand(engine, "/quit")
	dispatchTestCommand(engine, "/reload")
	assertCommands(t, host, []string{"north"})
	if !host.QuitCalled || host.ReloadCalls != 1 {
		t.Fatal("missing input module disabled recovery commands")
	}
}

func TestFailingInputPreparationIsNotRetried(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
        function rune.input._process_submitted_line(text)
            rune.send_raw("once")
            error("preparation failed after send")
        end
    `)
	if dispatchTestCommand(engine, "north") {
		t.Fatal("failed preparation was accepted")
	}
	assertCommands(t, host, []string{"once"})
}
