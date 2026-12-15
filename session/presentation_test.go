package session

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestWindowSizeChangeDispatchesHookWithStateInSync(t *testing.T) {
	s, _, _ := newTestSession(t)

	assertSessionLua(t, s.engine, `
		captured = nil
		rune.hooks.on("window_size_changed", function(w, h)
			captured = {
				w = w, h = h,
				w_type = type(w), h_type = type(h),
				state_w = rune.state.width, state_h = rune.state.height,
			}
		end)
	`)

	// The first reported size and later resizes share this path.
	s.handleUIEvent(ui.WindowSizeChangedMsg{Width: 120, Height: 40})

	assertSessionLua(t, s.engine, `
		assert(captured, "window_size_changed did not fire")
		assert(captured.w_type == "number" and captured.h_type == "number",
			"args must be numbers")
		assert(captured.w == 120 and captured.h == 40,
			"args " .. tostring(captured.w) .. "x" .. tostring(captured.h))
		assert(captured.state_w == 120 and captured.state_h == 40,
			"rune.state must already hold the new size during the callback")
	`)
}

func TestResizeHookLayoutChangeAppliesInSameCycle(t *testing.T) {
	s, _, uiMock := newTestSession(t)

	assertSessionLua(t, s.engine, `
		rune.hooks.on("window_size_changed", function(w)
			if w < 80 then
				rune.ui.layout({ type = "column", children = {
					{ type = "pane", name = "output", border = "none" },
					{ type = "input" },
				} })
			end
		end)
	`)
	uiMock.drainLayoutPushes()

	s.handleUIEvent(ui.WindowSizeChangedMsg{Width: 60, Height: 40})

	if uiMock.drainLayoutPushes() == 0 {
		t.Error("layout change from a resize handler was not pushed during the resize cycle")
	}
	want := ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{
				Type: ui.LayoutTypePane, Name: ui.OutputPaneName,
				Border: ui.PaneBorderNone,
				Size:   ui.Fraction(1),
			},
			{
				Type: ui.LayoutTypeInput,
				Size: ui.AutoSize(),
			},
		},
	}}
	if got := uiMock.pushedLayout(); !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed layout = %#v, want %#v", got, want)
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

func TestBarRefreshPublishesOnlySuccessfulSnapshots(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	uiMock.drainBarPushes()

	assertSessionLua(t, s.engine, `
		for _, b in ipairs(rune.bars.list()) do rune.bars.remove(b.bar) end
	`)
	s.pushBars()

	count, bars := uiMock.drainBarPushes()
	if count != 1 {
		t.Fatalf("UpdateBars calls = %d, want one empty snapshot", count)
	}
	if len(bars) != 0 {
		t.Fatalf("UpdateBars payload = %#v, want no active bars", bars)
	}

	assertSessionLua(t, s.engine, `
		rune.bars._render_all = function()
			error("transient render failure")
		end
	`)
	uiMock.drainBarPushes()
	s.pushBars()
	if count, _ := uiMock.drainBarPushes(); count != 0 {
		t.Fatalf("failed bar render published %d snapshots, want none", count)
	}
}

func TestConfigSetPublishesRuntimeChangesAndOneFinalReloadSnapshot(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	uiMock.drainConfigPushes()

	if uiMock.pushedConfig().KeepInput {
		t.Fatal("keep_input must default off")
	}
	if uiMock.pushedConfig().Numpad {
		t.Fatal("numpad must default off")
	}
	if uiMock.pushedConfig().Mouse {
		t.Fatal("mouse must default off")
	}

	// Config publishes at the end of the event that changed it.
	set := func(code string) {
		t.Helper()
		assertSessionLua(t, s.engine, code)
		s.flushPresentation()
	}

	set(`rune.config.set("keep_input", true)`)
	if pushes := uiMock.drainConfigPushes(); len(pushes) != 1 || !pushes[0].KeepInput {
		t.Fatalf("runtime config pushes = %+v, want one keep_input=true", pushes)
	}
	set(`rune.config.set("numpad", true)`)
	if pushes := uiMock.drainConfigPushes(); len(pushes) != 1 || !pushes[0].Numpad {
		t.Fatalf("runtime config pushes = %+v, want one numpad=true", pushes)
	}
	set(`rune.config.set("mouse", true)`)
	if pushes := uiMock.drainConfigPushes(); len(pushes) != 1 || !pushes[0].Mouse {
		t.Fatalf("runtime config pushes = %+v, want one mouse=true", pushes)
	}

	// Several changes in one event publish once.
	set(`
		rune.config.set("numpad", false)
		rune.config.set("numpad", true)
		rune.config.set("keep_input", false)
	`)
	if pushes := uiMock.drainConfigPushes(); len(pushes) != 1 || pushes[0].KeepInput || !pushes[0].Numpad {
		t.Fatalf("batched config pushes = %+v, want one final snapshot", pushes)
	}
	set(`rune.config.set("keep_input", true)`)
	uiMock.drainConfigPushes()

	// Parser settings are Lua's alone; the UI's settings did not change.
	set(`
		rune.config.set("command_separator", "|")
		rune.config.set("history_character", "^")
	`)
	if pushes := uiMock.drainConfigPushes(); len(pushes) != 0 {
		t.Fatalf("parser config pushes = %+v, want none", pushes)
	}

	// Reload without an init.lua reverts to defaults.
	reloadNow(s)
	if pushes := uiMock.drainConfigPushes(); len(pushes) != 1 || pushes[0].KeepInput || pushes[0].Numpad || pushes[0].Mouse {
		t.Fatalf("default reload pushes = %+v, want exactly one final false snapshot", pushes)
	}
	assertSessionLua(t, s.engine, `
		assert(rune.config.get("command_separator") == ";")
		assert(rune.config.get("history_character") == "!")
	`)

	// Reload with an init.lua and a ready hook publishes one final snapshot
	// of everything they set.
	initPath := filepath.Join(s.config.ConfigDir, "init.lua")
	initLua := `
rune.config.set("command_separator", "||")
rune.config.set("history_character", "?")
rune.config.set("numpad", true)
rune.config.set("mouse", true)
rune.hooks.on("ready", function() rune.config.set("keep_input", true) end)
`
	if err := os.WriteFile(initPath, []byte(initLua), 0o644); err != nil {
		t.Fatal(err)
	}
	reloadNow(s)
	if pushes := uiMock.drainConfigPushes(); len(pushes) != 1 || !pushes[0].KeepInput || !pushes[0].Numpad || !pushes[0].Mouse {
		t.Fatalf("configured reload pushes = %+v, want exactly one final true snapshot", pushes)
	}
	assertSessionLua(t, s.engine, `
		assert(rune.config.get("command_separator") == "||")
		assert(rune.config.get("history_character") == "?")
	`)
}

// TestLayoutChangesCoalesceIntoOnePushPerEvent: a bind that installs a
// layout and then flips a pane several times must reach the UI as one layout
// snapshot carrying the final gate, never as a sequence of intermediate
// snapshots. Binds and bars did not change, so neither is republished.
func TestLayoutChangesCoalesceIntoOnePushPerEvent(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	assertSessionLua(t, s.engine, `
		rune.bind("f9", function()
			rune.ui.layout({ type = "column", children = {
				{ type = "pane", name = "group", size = 5 },
				{ type = "pane", name = "output", border = "none" },
				{ type = "input" },
			} })
			rune.pane.hide("group")
			rune.pane.show("group")
			rune.pane.hide("group")
		end)
	`)
	// Registering the bind outside a handler leaves the flag set. Start the
	// tested event clean so the count below is the callback's own doing.
	s.flushPresentation()
	uiMock.drainBindPushes()
	uiMock.drainLayoutPushes()
	uiMock.drainBarPushes()

	s.handleUIEvent(ui.ExecuteBindMsg("f9"))

	if n := uiMock.drainLayoutPushes(); n != 1 {
		t.Fatalf("layout pushes during one bind = %d, want exactly one", n)
	}
	if n := uiMock.drainBindPushes(); n != 0 {
		t.Fatalf("bind pushes for a layout-only change = %d, want none", n)
	}
	if n, _ := uiMock.drainBarPushes(); n != 0 {
		t.Fatalf("bar pushes for a layout-only change = %d, want none", n)
	}
	got := uiMock.pushedLayout()
	if len(got.Root.Children) != 3 || got.Root.Children[0].Name != "group" || !got.Root.Children[0].Hidden {
		t.Fatalf("pushed layout = %#v, want the group pane hidden", got)
	}
}

// TestBootPublishesEachSnapshotOnce locks in the boot cost: core scripts
// register many binds and bars, and none of them may push on its own.
func TestBootPublishesEachSnapshotOnce(t *testing.T) {
	_, _, uiMock := newTestSession(t)
	if n := uiMock.drainBindPushes(); n != 1 {
		t.Fatalf("bind pushes during boot = %d, want exactly one", n)
	}
	if n := uiMock.drainLayoutPushes(); n != 1 {
		t.Fatalf("layout pushes during boot = %d, want exactly one", n)
	}
	if n, _ := uiMock.drainBarPushes(); n != 1 {
		t.Fatalf("bar pushes during boot = %d, want exactly one", n)
	}
}

// TestTimerCallbacksFlushPresentationOnce covers the timer lane of the
// event loop: presentation changes made by a timer callback publish once when
// the timer handler returns.
func TestTimerCallbacksFlushPresentationOnce(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	assertSessionLua(t, s.engine, `
		rune.timer.after(0.01, function()
			rune.pane.hide("output")
			rune.pane.show("output")
		end)
	`)
	s.flushPresentation()
	uiMock.drainLayoutPushes()

	select {
	case evt := <-s.timerEvents:
		s.handleTimerEvent(evt)
	case <-time.After(2 * time.Second):
		t.Fatal("timer did not fire")
	}
	if n := uiMock.drainLayoutPushes(); n != 1 {
		t.Fatalf("layout pushes from one timer callback = %d, want exactly one", n)
	}
	if hidden, found := uiMock.pushedLayout().PaneHidden(ui.OutputPaneName); !found || hidden {
		t.Fatalf("pushed layout output hidden = %v, found = %v; want false, true", hidden, found)
	}
}

func TestRefreshBarsRendersOnceAfterTheEvent(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	assertSessionLua(t, s.engine, `
		renders = 0
		rune.ui.bar("count", function()
			renders = renders + 1
			return "n"
		end)
		rune.bind("f5", function()
			for _ = 1, 3 do rune.ui.refresh_bars() end
			assert(renders == 0, "refresh_bars rendered inside the callback")
		end)
	`)
	s.flushPresentation()
	assertSessionLua(t, s.engine, `renders = 0`)
	uiMock.drainBarPushes()

	s.handleUIEvent(ui.ExecuteBindMsg("f5"))

	if count, _ := uiMock.drainBarPushes(); count != 1 {
		t.Fatalf("UpdateBars calls = %d, want 1", count)
	}
	assertSessionLua(t, s.engine, `assert(renders == 1, "renders = " .. renders)`)
}

func TestEditorBindingsReachUI(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	assertSessionLua(t, s.engine, `rune.unbind("ctrl+j")`)
	s.flushPresentation()
	if uiMock.pushedBinds().Hint("newline") != "Shift+Enter" {
		t.Fatal("editor bindings did not reach UI")
	}
}

func TestBindingEnableChangesReachUI(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	assertSessionLua(t, s.engine, `rune.bind("f1", "input.submit", {group="editing"})`)
	s.flushPresentation()
	for _, code := range []string{`rune.binds.get("f1"):disable()`, `rune.binds.get("f1"):enable(); rune.group.disable("editing")`} {
		assertSessionLua(t, s.engine, code)
		s.flushPresentation()
		if uiMock.pushedBinds()["f1"].Enabled {
			t.Fatal("inactive binding published as active")
		}
	}
	assertSessionLua(t, s.engine, `rune.group.enable("editing")`)
	s.flushPresentation()
	if !uiMock.pushedBinds()["f1"].Enabled {
		t.Fatal("enabled group did not update UI")
	}
}

func TestEmptyBindingsDoNotUseDegradedCoreDefaults(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	// Removing every bind (defaults included) publishes an empty set.
	assertSessionLua(t, s.engine, `
		for _, b in ipairs(rune.binds.list()) do rune.unbind(b.key) end
	`)
	s.pushBinds()
	if len(uiMock.pushedBinds()) != 0 {
		t.Fatal("removing every binding restored defaults")
	}
	assertSessionLua(t, s.engine, `rune.binds = nil`)
	s.pushBinds()
	if !submitsOnEnter(uiMock.pushedBinds()) {
		t.Fatal("unavailable core did not restore fallback editing")
	}
}

// submitsOnEnter reports whether Enter is bound, enabled, to input.submit.
func submitsOnEnter(b input.Bindings) bool {
	return b["enter"].Enabled && b["enter"].Action == "input.submit"
}
