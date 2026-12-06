package lua

import (
	"strings"
	"testing"

	"github.com/mmcdole/rune/text"
)

// TestBrokenHooksDegradesGracefully verifies that destroying rune.hooks does
// not crash the client: output passes through raw while the independent input
// dispatcher continues routing commands.
func TestBrokenHooksDegradesGracefully(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("sabotage", "rune.hooks = nil"); err != nil {
		t.Fatalf("sabotage failed: %v", err)
	}

	// Output passes through unmodified
	line := text.NewLine("You are standing in a field.")
	got, show := engine.OnOutput(line)
	if !show || got != line.Raw {
		t.Errorf("expected raw pass-through, got %q show=%v", got, show)
	}

	// Input goes straight to the server
	dispatchTestCommand(engine, "north")
	if sent := host.DrainNetworkCalls(); len(sent) != 1 || sent[0] != "north" {
		t.Errorf("expected raw send of input, got %v", sent)
	}

	// Escape hatches still work
	dispatchTestCommand(engine, "/quit")
	if !host.QuitCalled {
		t.Error("expected /quit to reach host in degraded mode")
	}
	dispatchTestCommand(engine, "/reload")
	if host.ReloadCalls != 1 {
		t.Errorf("expected /reload to reach host in degraded mode, got %d calls", host.ReloadCalls)
	}

	// The warning is printed exactly once
	warnings := 0
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "core Lua pipeline is incomplete") {
			warnings++
		}
	}
	if warnings != 1 {
		t.Errorf("expected exactly one degraded-mode warning, got %d", warnings)
	}
}

// TestBrokenHandlerIsIsolated verifies that a throwing output handler
// is reported and skipped, while later handlers (including core trigger
// processing) still run.
func TestBrokenHandlerIsIsolated(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		rune.hooks.on("output", function() error("boom") end, {priority = 10, name = "bad"})
		rune.trigger.contains("field", "look")
	`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	got, show := engine.OnOutput(text.NewLine("You are standing in a field."))
	if !show || got != "You are standing in a field." {
		t.Errorf("expected line to pass through, got %q show=%v", got, show)
	}

	// Trigger registered after the broken handler still fired
	if sent := host.DrainNetworkCalls(); len(sent) != 1 || sent[0] != "look" {
		t.Errorf("expected trigger to fire despite broken handler, got %v", sent)
	}

	// The handler's error was reported with its name
	reported := false
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, `"bad"`) && strings.Contains(p, "boom") {
			reported = true
		}
	}
	if !reported {
		t.Error("expected broken handler error to be echoed")
	}
}

// TestFailingHookIsQuarantined verifies that a handler failing on every
// line is disabled after the failure limit, stopping the error spam.
func TestFailingHookIsQuarantined(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `rune.hooks.on("output", function() error("boom") end, {name = "bad"})`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for i := 0; i < 3; i++ {
		engine.OnOutput(text.NewLine("a line"))
	}

	disabled := false
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "disabled after 3 consecutive errors") {
			disabled = true
		}
	}
	if !disabled {
		t.Fatal("expected quarantine notice after 3 failures")
	}

	// A quarantined handler no longer runs or reports
	engine.OnOutput(text.NewLine("another line"))
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "boom") {
			t.Errorf("quarantined handler still reporting: %q", p)
		}
	}
}

// TestFailingCommandIsQuarantinedIndividually verifies that a slash
// command throwing repeatedly is disabled by itself - its failures
// must not disable the shared input pipeline (including /reload).
func TestFailingCommandIsQuarantinedIndividually(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `rune.command.add("badcmd", function() error("boom") end, "broken")`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for i := 0; i < 3; i++ {
		dispatchTestCommand(engine, "/badcmd")
	}

	disabled := false
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "disabled after 3 consecutive errors") {
			disabled = true
		}
	}
	if !disabled {
		t.Fatal("expected quarantine notice after 3 command failures")
	}

	// The input pipeline must still be alive: plain input sends, and
	// other slash commands still dispatch.
	dispatchTestCommand(engine, "north")
	sent := host.DrainNetworkCalls()
	if len(sent) != 1 || sent[0] != "north" {
		t.Fatalf("input pipeline dead after command quarantine: sent %v", sent)
	}

	dispatchTestCommand(engine, "/badcmd")
	sawDisabled := false
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "is disabled") {
			sawDisabled = true
		}
		if strings.Contains(p, "boom") {
			t.Errorf("quarantined command still running: %q", p)
		}
	}
	if !sawDisabled {
		t.Error("expected disabled notice when invoking a quarantined command")
	}
}

// TestFailingBarIsQuarantined verifies that a bar renderer failing
// repeatedly is disabled instead of erroring 4x/second forever, and
// that re-registering it gives a fresh start.
func TestFailingBarIsQuarantined(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `rune.ui.bar("hp", function() error("boom") end)`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for i := 0; i < 3; i++ {
		engine.RenderBars(80)
	}

	disabled := false
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "disabled after 3 consecutive errors") {
			disabled = true
		}
	}
	if !disabled {
		t.Fatal("expected quarantine notice after 3 failures")
	}

	// The quarantined bar no longer renders or reports
	if content := engine.RenderBars(80); content != nil {
		if _, ok := content["hp"]; ok {
			t.Error("quarantined bar still rendering")
		}
	}
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "boom") {
			t.Errorf("quarantined bar still reporting: %q", p)
		}
	}

	// Re-registering the bar resets the quarantine
	if err := engine.DoString("rereg", `rune.ui.bar("hp", function() return "HP 100" end)`); err != nil {
		t.Fatalf("re-register failed: %v", err)
	}
	content := engine.RenderBars(80)
	if content == nil || content["hp"].Left != "HP 100" {
		t.Errorf("re-registered bar did not render, got %v", content)
	}
}

// TestQuarantineNotifiesRegistryListeners: disabling an entry by quarantine
// must notify the registry's listeners like any other disable, so the UI's
// bind snapshot (and trigger matcher flags) stop treating it as enabled.
func TestQuarantineNotifiesRegistryListeners(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `rune.bind("f5", function() error("broken") end)`); err != nil {
		t.Fatal(err)
	}
	host.DrainSnapshotChanges()
	for range 3 {
		engine.HandleKeyBind("f5")
	}
	if binds, _, _ := host.DrainSnapshotChanges(); binds != 1 {
		t.Fatalf("quarantine sent %d bind change notifications, want 1", binds)
	}
	if engine.Bindings()["f5"].Enabled {
		t.Fatal("quarantined bind still enabled in the bind snapshot")
	}
}

func TestCallbackErrorAndQuarantinedHooks(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		errors_seen = {}
		quarantines_seen = {}
		fail_flaky = true

		rune.hooks.on("callback_error", function(info)
			errors_seen[#errors_seen + 1] = info
		end, { name = "observe-err" })
		rune.hooks.on("quarantined", function(info)
			quarantines_seen[#quarantines_seen + 1] = info
		end, { name = "observe-quar" })

		rune.trigger.contains("boom", function()
			error("kaboom")
		end, { name = "bad-trig", group = "combat" })

		rune.trigger.contains("flaky", function()
			if fail_flaky then error("blip") end
		end, { name = "flaky-trig" })
	`
	if err := engine.DoString("combat.lua", setup); err != nil {
		t.Fatal(err)
	}
	host.DrainPrintCalls()

	// Consecutive failure count resets after a successful call.
	engine.OnOutput(text.NewLine("flaky"))
	assertLua(t, engine, `
		assert(#errors_seen == 1)
		assert(errors_seen[1].failures == 1)
		assert(errors_seen[1].reason == nil)
		fail_flaky = false
	`)
	engine.OnOutput(text.NewLine("flaky")) // succeeds, resetting count
	assertLua(t, engine, `fail_flaky = true`)
	engine.OnOutput(text.NewLine("flaky"))
	assertLua(t, engine, `
		assert(#errors_seen == 2)
		assert(errors_seen[2].failures == 1, "failures should reset after a success")
		assert(#quarantines_seen == 0)
	`)

	// Three consecutive errors emit callback_error each time and quarantined on the 3rd.
	for range 3 {
		engine.OnOutput(text.NewLine("boom"))
	}
	assertLua(t, engine, `
		assert(#errors_seen == 5, "want 5 total callback_error events, got " .. #errors_seen)
		for i = 1, 3 do
			local e = errors_seen[2 + i]
			assert(e.kind == "trigger", "kind = " .. tostring(e.kind))
			assert(e.name == "bad-trig")
			assert(e.group == "combat")
			assert(e.source and e.source:find("combat.lua"), "source = " .. tostring(e.source))
			assert(e.label:find("bad-trig", 1, true))
			assert(e.error:find("kaboom", 1, true))
			assert(e.failures == i, "failures = " .. tostring(e.failures))
			assert(e.reason == nil)
		end

		assert(#quarantines_seen == 1, "want 1 quarantined event, got " .. #quarantines_seen)
		local q = quarantines_seen[1]
		assert(q.kind == "trigger")
		assert(q.name == "bad-trig")
		assert(q.group == "combat")
		assert(q.source and q.source:find("combat.lua"))
		assert(q.label:find("bad-trig", 1, true))
		assert(q.reason == "errors")
		assert(q.failures == 3)
		assert(q.error:find("kaboom", 1, true))
	`)

	// Default red and yellow notices still printed.
	printed := strings.Join(host.DrainPrintCalls(), "\n")
	if !strings.Contains(printed, "kaboom") || !strings.Contains(printed, "disabled after 3 consecutive errors") {
		t.Fatalf("default notices missing:\n%s", printed)
	}
}

func TestCallbackErrorAndQuarantinedNoticesCanBeSilenced(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		seen_err, seen_quar = 0, 0
		rune.hooks.disable("notice-callback-error")
		rune.hooks.disable("notice-quarantined")
		rune.hooks.on("callback_error", function() seen_err = seen_err + 1 end)
		rune.hooks.on("quarantined", function() seen_quar = seen_quar + 1 end)
		rune.trigger.contains("fail", function() error("silent-boom") end, { name = "quiet" })
	`
	if err := engine.DoString("quiet.lua", setup); err != nil {
		t.Fatal(err)
	}
	host.DrainPrintCalls()

	for range 3 {
		engine.OnOutput(text.NewLine("fail"))
	}
	assertLua(t, engine, `assert(seen_err == 3 and seen_quar == 1)`)
	if printed := host.DrainPrintCalls(); len(printed) != 0 {
		t.Fatalf("silenced notices still printed: %q", printed)
	}

	// Clearing hooks restores both core notices.
	assertLua(t, engine, `
		rune.hooks.clear()
		rune.trigger.enable("quiet")
	`)
	for range 3 {
		engine.OnOutput(text.NewLine("fail"))
	}
	printed := strings.Join(host.DrainPrintCalls(), "\n")
	if !strings.Contains(printed, "silent-boom") || !strings.Contains(printed, "disabled after 3 consecutive errors") {
		t.Fatalf("restored notices did not print:\n%s", printed)
	}
}

func TestGuardEventHandlerErrorsFallBackWithoutRecursion(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		observer_runs, quar_seen = 0, 0
		rune.hooks.on("callback_error", function(info)
			observer_runs = observer_runs + 1
			error("observer-bug")
		end, { name = "broken-observer", priority = 10 })
		rune.hooks.on("quarantined", function()
			quar_seen = quar_seen + 1
			error("quar-observer-bug")
		end, { name = "broken-quar", priority = 10 })

		rune.trigger.contains("trip", function() error("root-cause") end, { name = "tripper" })
		rune.trigger.contains("self-remove", function() error("bye") end, { name = "remover" })
		rune.hooks.on("callback_error", function(info)
			if info.name == "remover" and info.failures == 3 then
				rune.trigger.remove("remover")
			end
		end, { name = "remove-on-3" })
	`
	if err := engine.DoString("reentry.lua", setup); err != nil {
		t.Fatal(err)
	}
	host.DrainPrintCalls()

	for range 3 {
		engine.OnOutput(text.NewLine("trip"))
	}
	assertLua(t, engine, `
		assert(observer_runs == 3, "observer should run once per failure, not recurse: " .. observer_runs)
		assert(quar_seen == 1, "quarantined observer should run once, not recurse: " .. quar_seen)
		assert(not rune.hooks.get("broken-observer")._data.enabled, "broken observer must still be quarantined")
	`)
	printed := strings.Join(host.DrainPrintCalls(), "\n")
	for _, want := range []string{"root-cause", "observer-bug", "quar-observer-bug", "disabled after 3 consecutive errors"} {
		if !strings.Contains(printed, want) {
			t.Errorf("expected fallback/notice containing %q, got:\n%s", want, printed)
		}
	}

	// Removing an entry inside callback_error on its 3rd failure suppresses quarantined.
	for range 3 {
		engine.OnOutput(text.NewLine("self-remove"))
	}
	assertLua(t, engine, `assert(quar_seen == 1, "removed entry must not emit quarantined")`)

	// Calling enable() inside callback_error resets data.failures to nil and must not crash.
	if err := engine.DoString("forgive.lua", `
		forgive_runs = 0
		rune.trigger.contains("forgive", function() error("transient") end, { name = "forgiven" })
		rune.hooks.on("callback_error", function(info)
			if info.name == "forgiven" then
				forgive_runs = forgive_runs + 1
				rune.trigger.enable("forgiven")
			end
		end, { name = "forgive-hook" })
	`); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		engine.OnOutput(text.NewLine("forgive"))
	}
	assertLua(t, engine, `
		assert(forgive_runs == 4, "forgiven trigger should keep running without crashing: " .. forgive_runs)
		assert(quar_seen == 1, "forgiven trigger should not be quarantined")
	`)

	// Sabotaging rune.hooks._call to throw falls back to direct echo and does not leak in_guard_event.
	if err := engine.DoString("sabotage-call", `
		orig_call = rune.hooks._call
		rune.bind("f6", function() error("no-hooks") end)
		rune.hooks._call = function() error("dispatch-broken") end
	`); err != nil {
		t.Fatal(err)
	}
	host.DrainPrintCalls()
	engine.HandleKeyBind("f6")
	if printed := strings.Join(host.DrainPrintCalls(), "\n"); !strings.Contains(printed, "no-hooks") {
		t.Fatalf("expected direct echo fallback when hooks._call throws, got:\n%s", printed)
	}
	assertLua(t, engine, `
		rune.hooks._call = orig_call
		rune.hooks = 123
	`)
	host.DrainPrintCalls()
	engine.HandleKeyBind("f6")
	if printed := strings.Join(host.DrainPrintCalls(), "\n"); !strings.Contains(printed, "no-hooks") {
		t.Fatalf("expected direct echo fallback when rune.hooks is not a table, got:\n%s", printed)
	}
}
