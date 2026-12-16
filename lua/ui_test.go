package lua

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// Pane visibility is placement state on the active layout tree: show, hide,
// and toggle flip the pane placement's gate, report whether the layout places
// the pane at all, and never reach the host's buffer operations.
func TestPaneVisibilityIsPlacementStateOnTheLayoutTree(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("pane layout", `
		rune.ui.layout({
			type = "column",
			children = {
				{ type = "pane", name = "output", border = "none" },
				{ type = "pane", name = "chat", hidden = true },
				{ type = "input" },
			},
		})
	`); err != nil {
		t.Fatal(err)
	}
	host.DrainLayoutChanges()
	before := engine.Layout()

	assertLua(t, engine, `
		assert(rune.pane.is_hidden("chat") == true)
		assert(rune.pane.is_hidden("output") == false)
		assert(rune.pane.is_hidden("missing") == nil)
	`)
	if got := host.DrainLayoutChanges(); got != 0 {
		t.Fatalf("visibility queries published %d presentation changes", got)
	}

	assertLua(t, engine, `assert(rune.pane.show("chat") == true)`)
	if got := host.DrainLayoutChanges(); got != 1 {
		t.Fatalf("show published %d presentation changes, want 1", got)
	}
	if !before.Root.Children[1].Hidden {
		t.Fatal("pane show mutated the previously returned layout snapshot")
	}
	if engine.Layout().Root.Children[1].Hidden {
		t.Fatal("pane remained hidden after show")
	}

	assertLua(t, engine, `assert(rune.pane.show("chat") == true)`)
	if got := host.DrainLayoutChanges(); got != 0 {
		t.Fatalf("idempotent show published %d presentation changes", got)
	}
	assertLua(t, engine, `
		assert(rune.pane.show("missing") == false)
		assert(rune.pane.hide("missing") == false)
		assert(rune.pane.toggle("missing") == false)
	`)
	if got := host.DrainLayoutChanges(); got != 0 {
		t.Fatalf("unplaced pane operations published %d presentation changes", got)
	}

	assertLua(t, engine, `assert(rune.pane.toggle("chat") == true)`)
	if got := host.DrainLayoutChanges(); got != 1 {
		t.Fatalf("toggle published %d presentation changes, want 1", got)
	}
	if !engine.Layout().Root.Children[1].Hidden {
		t.Fatal("toggle did not hide the pane")
	}

	assertLua(t, engine, `assert(rune.pane.hide("chat") == true)`)
	if got := host.DrainLayoutChanges(); got != 0 {
		t.Fatalf("idempotent hide published %d presentation changes", got)
	}

	if len(host.PaneCalls) != 0 {
		t.Fatalf("visibility operations reached host buffer API: %v", host.PaneCalls)
	}
}

func TestReservedOutputUsesTheOrdinaryPaneAPI(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	// The default layout places output, so its placement gate answers the
	// same visibility API as any declared pane.
	if err := engine.DoString("output pane API", `
		rune.pane.create("output")
		rune.pane.write("output", "line")
		assert(rune.pane.hide("output") == true)
		assert(rune.pane.is_hidden("output") == true)
		assert(rune.pane.show("output") == true)
		assert(rune.pane.toggle("output") == true)
		assert(rune.pane.is_hidden("output") == true)
		rune.pane.replace("output", "fresh")
		rune.pane.clear("output")
	`); err != nil {
		t.Fatal(err)
	}

	want := []struct{ Op, Name, Data string }{
		{"write", "output", "line"},
		{"replace", "output", "fresh"},
		{"clear", "output", ""},
	}
	if len(host.PaneCalls) != len(want) {
		t.Fatalf("got %d output pane calls, want %d: %v", len(host.PaneCalls), len(want), host.PaneCalls)
	}
	for i := range want {
		if host.PaneCalls[i] != want[i] {
			t.Errorf("call %d: got %v, want %v", i, host.PaneCalls[i], want[i])
		}
	}
}

func TestPaneAPIRejectsMissingAndNonStringNames(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	for _, call := range []string{
		`rune.pane.create()`,
		`rune.pane.write(1, "line")`,
		`rune.pane.toggle("")`,
		`rune.pane.show(false)`,
		`rune.pane.hide({})`,
		`rune.pane.is_hidden(nil)`,
		`rune.pane.clear(nil)`,
		`rune.pane.scroll_up("", 1)`,
	} {
		err := engine.DoString("invalid pane name", call)
		if err == nil || !strings.Contains(err.Error(), "name must be a non-empty string") {
			t.Fatalf("%s error = %v, want non-empty string error", call, err)
		}
	}
	if len(host.PaneCalls) != 0 {
		t.Fatalf("invalid names reached host: %v", host.PaneCalls)
	}
}

func TestPageBindingsDelegateDistanceToPane(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		assert(rune.binds._dispatch("pgup"))
		assert(rune.binds._dispatch("pgdown"))
		rune.pane.scroll_up("output", 20)
	`)
	if !slices.Equal(host.ScrollCalls, []ui.PaneScrollOp{ui.PanePageUp, ui.PanePageDown, ui.PaneScrollUp}) {
		t.Fatalf("scroll operations = %v", host.ScrollCalls)
	}
}

func TestPaneScrollLinesMustBePositiveFiniteIntegers(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("valid pane scrolling", `
		rune.pane.scroll_up("output")
		rune.pane.scroll_down("output", 2)
	`); err != nil {
		t.Fatalf("valid pane scrolling failed: %v", err)
	}

	for _, lines := range []string{"0", "-1", "1.5", "math.huge", "0/0", `"2"`, "false"} {
		call := `rune.pane.scroll_up("output", ` + lines + `)`
		err := engine.DoString("invalid pane scroll distance", call)
		if err == nil || !strings.Contains(err.Error(), "lines must be a positive integer") {
			t.Fatalf("%s error = %v, want positive-integer error", call, err)
		}
	}
}

// TestPickerShowPassesOptions verifies rune.ui.picker.show marshals its
// opts (inline mode, dismiss_on_space) through to the host, and that
// dismiss_on_space defaults to off.
func TestPickerShowPassesOptions(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	script := `
		rune.ui.picker.show({
			items = {"/connect"},
			mode = "inline",
			dismiss_on_space = true,
			on_select = function() end,
		})
		rune.ui.picker.show({
			items = {"/connect"},
			mode = "inline",
			on_select = function() end,
		})
	`
	if err := engine.DoString("picker_opts", script); err != nil {
		t.Fatalf("picker.show failed: %v", err)
	}

	if len(host.PickerCalls) != 2 {
		t.Fatalf("expected 2 picker calls, got %d", len(host.PickerCalls))
	}
	if !host.PickerCalls[0].Inline || !host.PickerCalls[0].DismissOnSpace {
		t.Errorf("expected inline + dismiss_on_space on first call, got %+v", host.PickerCalls[0])
	}
	if host.PickerCalls[1].DismissOnSpace {
		t.Errorf("expected dismiss_on_space to default to false, got %+v", host.PickerCalls[1])
	}
}

// TestPickerResultSettlesItsCallbackOnce verifies the Lua-side callback
// table: an accepted result runs on_select with the value, a cancelled one
// drops it, and any later result for the same or an unknown id is ignored.
func TestPickerResultSettlesItsCallbackOnce(t *testing.T) {
	tests := []struct {
		name    string
		results func(e *Engine, id int)
		want    string
	}{
		{name: "accepted", want: "picked", results: func(e *Engine, id int) {
			e.OnPickerResult(id, "picked", true)
		}},
		{name: "cancelled", want: "", results: func(e *Engine, id int) {
			e.OnPickerResult(id, "ignored", false)
		}},
		{name: "settled twice", want: "first", results: func(e *Engine, id int) {
			e.OnPickerResult(id, "first", true)
			e.OnPickerResult(id, "second", true)
		}},
		{name: "cancelled then accepted", want: "", results: func(e *Engine, id int) {
			e.OnPickerResult(id, "", false)
			e.OnPickerResult(id, "late", true)
		}},
		{name: "unknown id", want: "", results: func(e *Engine, id int) {
			e.OnPickerResult(id+1, "stray", true)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine, host, cleanup := setupTest(t)
			defer cleanup()
			if err := engine.DoString("show", `
				selected = {}
				rune.ui.picker.show({
					items = {"a"},
					on_select = function(value) selected[#selected + 1] = value end,
				})
			`); err != nil {
				t.Fatal(err)
			}
			tt.results(engine, host.PickerCalls[0].CallbackID)
			if err := engine.DoString("check", fmt.Sprintf(`
				local got = table.concat(selected, ",")
				assert(got == %q, "selected = " .. got)
			`, tt.want)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPickerShowRequiresOnSelect(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	err := engine.DoString("show", `rune.ui.picker.show({ items = {"a"} })`)
	if err == nil || !strings.Contains(err.Error(), "on_select must be a function") {
		t.Fatalf("show without on_select: %v", err)
	}
	if len(host.PickerCalls) != 0 {
		t.Fatalf("picker shown without a callback: %+v", host.PickerCalls)
	}
}

// TestPickerResultFromBeforeReloadCannotSettleNewPicker covers a picker left
// open across /reload: when a new picker replaces it, the UI cancels the old
// id, which must not settle the new picker's callback.
func TestPickerResultFromBeforeReloadCannotSettleNewPicker(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	show := `
		selected = selected or {}
		rune.ui.picker.show({
			items = {"a"},
			on_select = function(value) selected[#selected + 1] = value end,
		})
	`
	if err := engine.DoString("before reload", show); err != nil {
		t.Fatal(err)
	}
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	loadTestCoreScripts(t, engine)
	if err := engine.DoString("after reload", show); err != nil {
		t.Fatal(err)
	}

	stale, current := host.PickerCalls[0].CallbackID, host.PickerCalls[1].CallbackID
	if stale == current {
		t.Fatalf("picker id %d reused across reload", current)
	}
	engine.OnPickerResult(stale, "", false)
	engine.OnPickerResult(current, "picked", true)
	if err := engine.DoString("check", `
		assert(#selected == 1 and selected[1] == "picked", "selected = " .. table.concat(selected, ","))
	`); err != nil {
		t.Fatal(err)
	}
}

// TestSearchEntryPoints verifies the Lua policy layer around scrollback
// search: the public wrapper, the Ctrl+F bind, and /find all reach the
// host's ShowSearch with the right query. The search itself (scanning,
// stepping, highlight) is UI-side and tested in ui/tui.
func TestSearchEntryPoints(t *testing.T) {
	cases := []struct {
		name  string
		run   func(e *Engine) error
		query string // expected SearchOptions.Query
	}{
		{
			name:  "rune.ui.search with query",
			run:   func(e *Engine) error { return e.DoString("t", `rune.ui.search({ query = "thief" })`) },
			query: "thief",
		},
		{
			name:  "rune.ui.search without opts keeps last query",
			run:   func(e *Engine) error { return e.DoString("t", `rune.ui.search()`) },
			query: "",
		},
		{
			name:  "ctrl+f bind opens search",
			run:   func(e *Engine) error { return e.DoString("t", `rune.binds._dispatch("ctrl+f")`) },
			query: "",
		},
		{
			name:  "/find with pattern",
			run:   func(e *Engine) error { dispatchTestCommand(e, "/find the guard"); return nil },
			query: "the guard",
		},
		{
			name:  "/find bare reopens with last query",
			run:   func(e *Engine) error { dispatchTestCommand(e, "/find"); return nil },
			query: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, host, cleanup := setupTest(t)
			defer cleanup()

			if err := tc.run(engine); err != nil {
				t.Fatalf("entry point failed: %v", err)
			}
			if len(host.SearchCalls) != 1 {
				t.Fatalf("expected 1 ShowSearch call, got %d", len(host.SearchCalls))
			}
			if got := host.SearchCalls[0].Query; got != tc.query {
				t.Errorf("Query = %q, want %q", got, tc.query)
			}
		})
	}
}

// TestFindCommandListed verifies /find appears in the command registry,
// which feeds both /help and the inline slash picker.
func TestFindCommandListed(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	err := engine.DoString("find_listed", `
		for _, c in ipairs(rune.command.list()) do
			if c.name == "find" then return end
		end
		error("/find missing from the command registry")
	`)
	if err != nil {
		t.Error(err)
	}
}

// The docs example on the rune.clipboard reference page: a span
// trigger collects a note, an alias copies it. Keep this in sync
// with website/src/content/docs/reference/api/clipboard.md.
func TestClipboardDocExampleCollectAndCopy(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	script := `
		local note = ""

		rune.trigger.starts("-- BEGIN NOTE", function(m, ctx)
		    local collected = {}
		    for _, line in ipairs(ctx.lines) do
		        collected[#collected + 1] = line:clean()
		    end
		    note = table.concat(collected, "\n")
		end, { span = { to = "^-- END NOTE", max = 40 } })

		rune.alias.exact("copynote", function()
		    rune.clipboard.set(note)
		end)
	`
	if err := engine.DoString("test", script); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for _, line := range []string{
		"-- BEGIN NOTE",
		"meet at the crossroads",
		"bring the key",
		"-- END NOTE",
	} {
		engine.OnOutput(text.NewLine(line))
	}
	dispatchTestCommand(engine, "copynote")

	want := "-- BEGIN NOTE\nmeet at the crossroads\nbring the key\n-- END NOTE"
	if len(host.ClipboardCalls) != 1 || host.ClipboardCalls[0] != want {
		t.Errorf("got clipboard calls %q, want [%q]", host.ClipboardCalls, want)
	}
}

func TestClipboardSetReachesHost(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("test", `rune.clipboard.set("note contents")`); err != nil {
		t.Fatalf("script failed: %v", err)
	}

	if len(host.ClipboardCalls) != 1 || host.ClipboardCalls[0] != "note contents" {
		t.Errorf("got clipboard calls %q, want [\"note contents\"]", host.ClipboardCalls)
	}
}
