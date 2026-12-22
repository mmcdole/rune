package lua

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/text"
)

func TestExecutionScopeSharesOneWatchdogBudget(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	engine.CallTimeout = 100 * time.Millisecond
	engine.vm.RegisterModule("batchprobe", map[string]script.GoFunc{
		"pause": func(c *script.Call) error {
			time.Sleep(60 * time.Millisecond) // Each call fits; the complete batch does not.
			return nil
		},
	}, nil)
	err := func() (err error) {
		finish := engine.BeginExecution()
		defer func() { err = finish(err) }()
		for range 3 {
			if err := engine.DoString("batch line", `batchprobe.pause(); rune.send_raw("line")`); err != nil {
				return err
			}
		}
		return nil
	}()
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("batch deadline: %v", err)
	}
	if got := host.DrainNetworkCalls(); len(got) >= 3 {
		t.Fatalf("all lines executed: %q", got)
	}
	if err := engine.DoString("after batch", `rune.send_raw("still usable")`); err != nil {
		t.Fatal(err)
	}
}

func TestNestedExecutionScopeKeepsOuterBudget(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	outer := engine.BeginExecution()
	before, _ := engine.watchdog.remaining()
	inner := engine.BeginExecution()
	if err := inner(nil); err != nil {
		t.Fatal(err)
	}
	if left, armed := engine.watchdog.remaining(); !armed || left > before {
		t.Fatal("nested scope replaced or removed the outer budget")
	}
	exhaustBudget(t, engine)
	if err := engine.DoString("expired outer", "error('must not execute')"); err == nil {
		t.Fatal("nested scope lost the outer budget")
	}
	if err := outer(nil); err == nil {
		t.Fatal("scope exit hid budget exhaustion")
	}
	if err := engine.DoString("fresh execution", "assert(true)"); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionScopeDoesNotEnterLuaAfterBudget(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	called := false
	err := func() (err error) {
		finish := engine.BeginExecution()
		defer func() { err = finish(err) }()
		exhaustBudget(t, engine)
		return engine.guard(func() error { called = true; return nil })
	}()
	if err == nil || called {
		t.Fatalf("expired batch entered Lua: called=%v err=%v", called, err)
	}
}

// TestWatchdogInterruptsRunawayScript verifies that a script stuck in an
// infinite loop is interrupted after CallTimeout instead of hanging the
// calling goroutine forever.
func TestWatchdogInterruptsRunawayScript(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	engine.CallTimeout = 100 * time.Millisecond

	start := time.Now()
	err := engine.DoString("runaway", runawayLoop())
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected runaway script to be interrupted, got nil error")
	}
	if !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("expected watchdog error, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Errorf("interruption took %v, expected roughly CallTimeout", elapsed)
	}
}

// TestWatchdogStateUsableAfterInterrupt verifies the VM survives an
// interrupted script and continues to execute normally.
func TestWatchdogStateUsableAfterInterrupt(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.CallTimeout = 100 * time.Millisecond

	if err := engine.DoString("runaway", runawayLoop()); err == nil {
		t.Fatal("expected runaway script to be interrupted")
	}

	if err := engine.DoString("after", `rune.send_raw("still alive")`); err != nil {
		t.Fatalf("VM unusable after interrupt: %v", err)
	}
	sent := host.DrainNetworkCalls()
	if len(sent) != 1 || sent[0] != "still alive" {
		t.Errorf("expected send after interrupt, got %v", sent)
	}
}

func TestWatchdogKeepsRemainingBudgetAfterEditor(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.OpenEditorFn = func(string) (string, bool) { return "", false }
	engine.CallTimeout = time.Minute
	finish := engine.BeginExecution()
	defer finish(nil)

	// Simulate a script that spent all but one second before opening the editor.
	engine.armWatchdog(time.Second)
	assertLua(t, engine, `rune.input.open_editor("")`)
	if left, _ := engine.watchdog.remaining(); left <= 0 || left > time.Second {
		t.Fatalf("editor returned with %v left, expected at most one second", left)
	}
}

// TestWatchdogPausedDuringBlockingHostCall verifies that time spent in
// a blocking host call (the user sitting in $EDITOR) does not count
// against the watchdog deadline: the handler must survive an editor
// session longer than CallTimeout and keep its result.
func TestWatchdogPausedDuringBlockingHostCall(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.CallTimeout = 100 * time.Millisecond
	host.OpenEditorFn = func(initial string) (string, bool) {
		time.Sleep(300 * time.Millisecond) // longer than CallTimeout
		return "edited text", true
	}

	script := `
		local result, ok = rune.input.open_editor("draft")
		assert(ok, "editor result lost")
		rune.send_raw(result)
	`
	if err := engine.DoString("editor_test", script); err != nil {
		t.Fatalf("handler killed after blocking host call: %v", err)
	}
	if sent := host.DrainNetworkCalls(); len(sent) != 1 || sent[0] != "edited text" {
		t.Errorf("expected edited text to survive, got %v", sent)
	}

	// The watchdog covers Lua code that runs after the editor returns.
	err := engine.DoString("runaway", "rune.input.open_editor(''); "+runawayLoop())
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("watchdog not re-armed after pause: %v", err)
	}
}

// TestWatchdogRunawayHookDoesNotHang verifies the watchdog also covers
// the pre-commit input-hook path, not just direct script execution.
func TestWatchdogRunawayHookDoesNotHang(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	engine.CallTimeout = 100 * time.Millisecond

	setup := "rune.hooks.on('input', function() " + runawayLoop() + " end, {priority = 1})"
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	done := make(chan bool, 1)
	go func() {
		done <- dispatchTestCommand(engine, "north")
	}()

	select {
	case proceed := <-done:
		if proceed {
			t.Fatal("runaway input hook failed open")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("input hook dispatch hung despite watchdog")
	}
	if sent := host.DrainNetworkCalls(); len(sent) != 0 {
		t.Fatalf("runaway input hook dispatched authored input: %q", sent)
	}
	reported := false
	for _, line := range host.DrainPrintCalls() {
		reported = reported || strings.Contains(line, "interrupted")
	}
	if !reported {
		t.Fatal("runaway input hook cancellation was not reported")
	}
}

// An interrupt stays in force until it is cleared, then leaves nothing behind
// for the next entry: no pending hook (LuaJIT), no cancelled context (Lunar).
func TestClearInterruptLetsScriptsRunAgain(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	const code = `for i = 1, 10 do rune.time() end`
	for range 3 {
		engine.vm.Interrupt()
		if err := engine.vm.DoString("interrupted", code); err == nil {
			t.Fatal("script ran despite a pending interrupt")
		}
		engine.vm.ClearInterrupt()
		if err := engine.vm.DoString("next", code); err != nil {
			t.Fatalf("next entry interrupted: %v", err)
		}
	}
}

func TestWatchdogInterruptsOnceAtBudget(t *testing.T) {
	for _, budget := range []time.Duration{-1, 0, time.Millisecond, 300 * time.Millisecond, 5 * time.Second} {
		t.Run(budget.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var fired []time.Duration
				start := time.Now()
				w := watchdog{interrupt: func() { fired = append(fired, time.Since(start)) }}
				w.arm(budget)
				time.Sleep(time.Minute)
				synctest.Wait()
				w.disarm()
				if want := []time.Duration{max(budget, 0)}; !slices.Equal(fired, want) {
					t.Fatalf("interrupted at %v, want %v", fired, want)
				}
			})
		})
	}
}

func TestWatchdogChargesLittleForAFrozenProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fired := false
		w := watchdog{interrupt: func() { fired = true }}
		w.arm(5 * time.Second)
		// Beats keep up with the virtual clock, so backdate the last charge
		// to look as if nothing ran for an hour.
		w.mu.Lock()
		w.last = w.last.Add(-time.Hour)
		w.mu.Unlock()
		if left, _ := w.remaining(); left != 5*time.Second-watchdogMaxCharge {
			t.Fatalf("an hour frozen left %v of the budget", left)
		}
		w.disarm()
		time.Sleep(time.Minute)
		synctest.Wait()
		if fired {
			t.Fatal("interrupted after disarm")
		}
	})
}

// TestRunawayTriggerIsQuarantined: once the watchdog deadline passes, no Lua
// runs for the rest of the entry, so rune._guarded_call cannot count the
// failure itself. The engine disables the interrupted trigger afterwards, on
// its first timeout, without disabling the core trigger hook that called it.
//
// The scenario vocabulary cannot shorten the production watchdog, so this
// regression lives at the Lua layer.
func TestRunawayTriggerIsQuarantined(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	engine.CallTimeout = 50 * time.Millisecond

	if err := engine.DoString("runaway.lua", `
		fired, runaway = 0, 0
		rune.trigger.contains("You hit", function() runaway = runaway + 1; `+runawayLoop()+` end)
		rune.trigger.contains("troll", function() fired = fired + 1 end)
	`); err != nil {
		t.Fatal(err)
	}

	line := text.NewLine("You hit the troll.")
	engine.OnOutput(line)

	// The short deadline only had to catch the runaway.
	engine.CallTimeout = defaultCallTimeout
	engine.OnOutput(line)
	if err := engine.DoString("check.lua", `
		assert(runaway == 1, "the runaway trigger ran " .. runaway .. " times: it was not quarantined")
		assert(fired >= 1, "other triggers stopped firing")
	`); err != nil {
		t.Fatal(err)
	}
}

// TestRunawayQuarantineNotifiesRegistryListeners: the watchdog path disables
// through the registry too, so listeners hear about it.
func TestRunawayQuarantineNotifiesRegistryListeners(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	engine.CallTimeout = 50 * time.Millisecond

	if err := engine.DoString("runaway.lua", `rune.bind("f5", function() `+runawayLoop()+` end)`); err != nil {
		t.Fatal(err)
	}
	host.DrainSnapshotChanges()
	engine.HandleKeyBind("f5")
	if binds, _, _ := host.DrainSnapshotChanges(); binds != 1 {
		t.Fatalf("runaway quarantine sent %d bind change notifications, want 1", binds)
	}
}

func TestWatchdogQuarantineEmitsQuarantinedHook(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	engine.CallTimeout = 50 * time.Millisecond

	setup := `
		seen = {}
		cb_errs = 0
		rune.hooks.on("callback_error", function()
			cb_errs = cb_errs + 1
		end, { name = "watch-err" })
		rune.hooks.on("quarantined", function(info)
			seen[#seen + 1] = info
		end, { name = "watch-quar" })
		rune.trigger.contains("spin", function() ` + runawayLoop() + ` end, { name = "spinner", group = "bot" })
		rune.trigger.contains("once-spin", function() ` + runawayLoop() + ` end, { name = "once-spinner", once = true })
	`
	if err := engine.DoString("runaway.lua", setup); err != nil {
		t.Fatal(err)
	}
	host.DrainPrintCalls()

	engine.OnOutput(text.NewLine("spin"))

	engine.CallTimeout = defaultCallTimeout
	assertLua(t, engine, `
		assert(cb_errs == 0, "watchdog interruption must not emit callback_error, got " .. cb_errs)
		assert(#seen == 1, "want 1 quarantined event, got " .. #seen)
		local q = seen[1]
		assert(q.kind == "trigger", "kind = " .. tostring(q.kind))
		assert(q.name == "spinner", "name = " .. tostring(q.name))
		assert(q.group == "bot", "group = " .. tostring(q.group))
		assert(q.source and q.source:find("runaway.lua"), "source = " .. tostring(q.source))
		assert(q.reason == "watchdog", "reason = " .. tostring(q.reason))
		assert(q.failures == 1, "failures = " .. tostring(q.failures))
		assert(q.error == "exceeded the script watchdog", "error = " .. tostring(q.error))
	`)
	if printed := strings.Join(host.DrainPrintCalls(), "\n"); !strings.Contains(printed, "disabled after exceeding the script watchdog") {
		t.Fatalf("expected watchdog quarantine notice, got:\n%s", printed)
	}

	// One-shot triggers emit the same quarantine event as repeating triggers.
	engine.CallTimeout = 50 * time.Millisecond
	engine.OnOutput(text.NewLine("once-spin"))
	engine.CallTimeout = defaultCallTimeout
	assertLua(t, engine, `
		assert(#seen == 2 and seen[2].name == "once-spinner" and seen[2].reason == "watchdog",
			"once trigger watchdog quarantine missing: count=" .. #seen)
	`)

	// A runaway inside a quarantined handler during a normal 3-error quarantine
	// must fall back to direct echo (not re-emit quarantined) and leave future guard events working.
	engine.CallTimeout = 50 * time.Millisecond
	if err := engine.DoString("runaway-observer.lua", `
		seen = {}
		rune.hooks.on("quarantined", function() `+runawayLoop()+` end, { name = "bad-quar", priority = 10 })
		rune.trigger.contains("trip2", function() error("boom2") end, { name = "tripper2" })
	`); err != nil {
		t.Fatal(err)
	}
	host.DrainPrintCalls()
	for range 3 {
		engine.OnOutput(text.NewLine("trip2"))
	}
	engine.CallTimeout = defaultCallTimeout
	assertLua(t, engine, `
		assert(#seen == 0, "bad-quar timed out before watch-quar and must not re-emit quarantined: " .. #seen)
		assert(not rune.hooks.get("bad-quar")._data.enabled, "runaway quarantined handler must be disabled")
	`)
	if printed := strings.Join(host.DrainPrintCalls(), "\n"); !strings.Contains(printed, `"bad-quar"`) {
		t.Fatalf("expected direct echo fallback for runaway quarantined observer, got:\n%s", printed)
	}

	// A runaway inside a quarantined handler during a WATCHDOG quarantine must
	// also clean up without wedging in_guard_event or pending_runaway.
	engine.CallTimeout = 50 * time.Millisecond
	if err := engine.DoString("runaway-in-watchdog.lua", `
		seen = {}
		rune.hooks.on("quarantined", function() `+runawayLoop()+` end, { name = "bad-quar2", priority = 10 })
		rune.trigger.contains("spin2", function() `+runawayLoop()+` end, { name = "spinner2" })
		rune.trigger.contains("spin3", function() `+runawayLoop()+` end, { name = "spinner3" })
	`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("spin2"))
	engine.CallTimeout = defaultCallTimeout
	assertLua(t, engine, `
		assert(not rune.trigger.get("spinner2")._data.enabled, "spinner2 must be disabled")
		assert(not rune.hooks.get("bad-quar2")._data.enabled, "bad-quar2 must be disabled by fallback cleanup")
	`)
	engine.CallTimeout = 50 * time.Millisecond
	engine.OnOutput(text.NewLine("spin3"))
	engine.CallTimeout = defaultCallTimeout
	assertLua(t, engine, `
		assert(not rune.trigger.get("spinner3")._data.enabled, "spinner3 must be disabled (no stale pending_runaway)")
		assert(#seen == 1 and seen[1].name == "spinner3", "guard events must still fire after watchdog-in-watchdog abort")
	`)
}

// exhaustBudget uses up the active watchdog budget.
func exhaustBudget(t *testing.T, engine *Engine) {
	t.Helper()
	engine.armWatchdog(-time.Second)
}

// runawayLoop returns an infinite loop the active backend's watchdog
// can actually interrupt. Lunar polls its installed context at bounded
// safe points, including loop back edges, so a bare loop works. LuaJIT compiles a bare loop into
// a trace that never polls debug hooks — that escape is a documented
// backend caveat (docs/luajit.md) — but any loop touching a host
// function stays interpreter-bound (traces abort on C calls), which is
// the realistic runaway class in a scripted client, and is what the
// LuaJIT watchdog is tested against.
func runawayLoop() string {
	if Backend() == "luajit" {
		return `while true do rune._strip_ansi("x") end`
	}
	return "while true do end"
}
