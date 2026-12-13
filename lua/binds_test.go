package lua

import (
	"testing"
	"time"

	"github.com/mmcdole/rune/input"
)

// TestKeyBindRoundTrip verifies the bind path: Lua registers through
// rune.bind, Go sees the key via Bindings, and HandleKeyBind
// dispatches back into the Lua callback. Unbinding removes the key.
func TestKeyBindRoundTrip(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `rune.bind("ctrl+g", function() rune.send_raw("bound") end)`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	found := false
	for k := range engine.Bindings() {
		if k == "ctrl+g" {
			found = true
		}
	}
	if !found {
		t.Fatal("ctrl+g missing from Bindings")
	}

	engine.HandleKeyBind("ctrl+g")
	if sent := host.DrainNetworkCalls(); len(sent) != 1 || sent[0] != "bound" {
		t.Errorf("expected bind callback to fire, got %v", sent)
	}

	// An unbound key is a no-op, not an error
	engine.HandleKeyBind("ctrl+q")
	if sent := host.DrainNetworkCalls(); len(sent) != 0 {
		t.Errorf("unbound key fired something: %v", sent)
	}

	if err := engine.DoString("unbind", `assert(rune.unbind("ctrl+g"))`); err != nil {
		t.Fatalf("unbind failed: %v", err)
	}
	for k := range engine.Bindings() {
		if k == "ctrl+g" {
			t.Error("ctrl+g still bound after unbind")
		}
	}
}

func TestEditorBindingsShareRegistry(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
        assert(rune.input.keys == nil)
        assert(rune.binds.get("enter"):action() == "input.submit")
        local handles = rune.bind({"f1", "f2"}, "input.newline", {group="editing"})
        assert(#handles == 2)
        handles[1]:remove()
        assert(rune.binds.get("f1") == nil)
        assert(rune.binds.get("f2"):action() == "input.newline")
        rune.bind("enter", function() rune.send_raw("callback") end)
    `)
	if b := engine.Bindings()["enter"]; b.Action != "" || !b.Enabled {
		t.Fatalf("replacement = %+v", b)
	}
	engine.HandleKeyBind("enter")
	if sent := host.DrainNetworkCalls(); len(sent) != 1 || sent[0] != "callback" {
		t.Fatalf("replacement callback: %v", sent)
	}
	assertLua(t, engine, `rune.group.disable("editing")`)
	if engine.Bindings()["f2"].Enabled {
		t.Fatal("disabled group remained active")
	}
	assertLua(t, engine, `rune.group.enable("editing"); rune.binds.get("f2"):disable()`)
	if engine.Bindings()["f2"].Enabled {
		t.Fatal("disabled handle remained active")
	}
	// clear() removes user binds and restores Rune's own: the replaced
	// Enter comes back as input.submit, and f2 (a user bind) is gone.
	assertLua(t, engine, `rune.binds.clear()`)
	bindings := engine.Bindings()
	if _, ok := bindings["f2"]; ok {
		t.Fatal("clear kept a user bind")
	}
	if !submitsOnEnter(bindings) {
		t.Fatalf("clear did not restore the default Enter: %+v", bindings["enter"])
	}
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	loadTestCoreScripts(t, engine)
	if !submitsOnEnter(engine.Bindings()) {
		t.Fatal("reload did not restore defaults")
	}
}

func TestBindingArraysValidateBeforeMutation(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	for _, code := range []string{
		`rune.bind({"enter", false}, "input.newline")`,
		`rune.bind({[1]="enter", [3]="f1"}, "input.newline")`,
		`rune.bind({"enter", label="bad"}, "input.newline")`,
		`rune.bind({}, "input.newline")`,
		`rune.bind("enter", "input.unknown")`,
		`rune.bind({"enter", "f1"}, "input.newline", false)`,
	} {
		if err := engine.DoString("invalid bind", code); err == nil {
			t.Fatalf("accepted %s", code)
		}
		if !submitsOnEnter(engine.Bindings()) {
			t.Fatalf("partial mutation: %s", code)
		}
	}
}

// Ctrl+C on an empty line arms quit for two seconds; a second press in
// that window quits. Nothing outside the binding (such as clearing
// timers) can leave quit armed.
func TestCtrlCDoublePressQuits(t *testing.T) {
	cases := []struct {
		name     string
		between  func(*Engine, *MockHost)
		wantQuit bool
	}{
		{"second press within the window quits", func(*Engine, *MockHost) {}, true},
		{"second press after the window re-arms", func(_ *Engine, h *MockHost) { h.Advance(2 * time.Second) }, false},
		{"clearing timers between presses changes nothing", func(e *Engine, _ *MockHost) {
			_ = e.DoString("clear", `rune.timer.clear()`)
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, host, cleanup := setupTest(t)
			defer cleanup()
			engine.HandleKeyBind("ctrl+c")
			if host.QuitCalled {
				t.Fatal("first press quit")
			}
			host.Advance(500 * time.Millisecond)
			tc.between(engine, host)
			engine.HandleKeyBind("ctrl+c")
			if host.QuitCalled != tc.wantQuit {
				t.Fatalf("quit = %v, want %v", host.QuitCalled, tc.wantQuit)
			}
		})
	}
}

// submitsOnEnter reports whether Enter is bound, enabled, to input.submit.
func submitsOnEnter(b input.Bindings) bool {
	return b["enter"].Enabled && b["enter"].Action == "input.submit"
}

func TestSlashCompletionNeverReplacesTypedText(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	if b := engine.Bindings()["/"]; !b.Enabled || b.Action != "input.command_picker" {
		t.Fatalf("default slash = %+v", b)
	}
	host.InputSet("/q")
	engine.HandleKeyBind("/")
	if got := host.InputGet(); got != "/q" {
		t.Fatalf("completion replaced /q with %q", got)
	}
	if len(host.PickerCalls) != 1 || !host.PickerCalls[0].Inline || host.PickerCalls[0].Prefix != "/" {
		t.Fatal("expected an inline command picker")
	}
}

func TestSlashBindingOverrides(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `rune.binds.disable("/")`)
	if engine.Bindings()["/"].Enabled {
		t.Fatal("disabled slash still active")
	}
	assertLua(t, engine, `rune.bind("/", function() rune.input.set("custom") end)`)
	if b := engine.Bindings()["/"]; !b.Enabled || b.Action != "" {
		t.Fatalf("custom slash = %+v", b)
	}
	engine.HandleKeyBind("/")
	if host.InputGet() != "custom" || len(host.PickerCalls) != 0 {
		t.Fatal("default completion interfered with a script edit")
	}
	assertLua(t, engine, `rune.unbind("/")`)
	if engine.Bindings().Has("/") {
		t.Fatal("unbound slash still intercepted")
	}
	assertLua(t, engine, `rune.binds.clear()`)
	if b := engine.Bindings()["/"]; !b.Enabled || b.Action != "input.command_picker" {
		t.Fatalf("restored slash = %+v", b)
	}
}
