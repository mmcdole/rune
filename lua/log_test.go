package lua

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/text"
)

func logContains(host *MockHost, substr string) bool {
	for _, w := range host.LogWrites {
		if strings.Contains(w, substr) {
			return true
		}
	}
	return false
}

func TestLogPlainModeStripsANSI(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("t", `rune.log.start("test.log")`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("\x1b[1;32mgreen hello\x1b[m"))

	if !logContains(host, "green hello") {
		t.Fatalf("line not logged: %v", host.LogWrites)
	}
	if logContains(host, "\x1b[1;32m") {
		t.Error("plain mode must strip ANSI codes")
	}
}

func TestLogRawModeKeepsANSI(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("t", `rune.log.start("test.log", { raw = true })`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("\x1b[1;32mgreen hello\x1b[m"))

	if !logContains(host, "\x1b[1;32mgreen hello\x1b[m") {
		t.Errorf("raw mode must keep ANSI codes: %v", host.LogWrites)
	}
}

func TestLogCommandStartRaw(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	dispatchTestCommand(engine, "/log start raw quest.log")
	if path, raw := host.ActiveLog(); !raw || path != "quest.log" {
		t.Fatalf("expected raw log at quest.log, got %q raw=%v", path, raw)
	}
	engine.OnOutput(text.NewLine("\x1b[35mmagenta\x1b[m"))
	if !logContains(host, "\x1b[35m") {
		t.Error("/log start raw should keep ANSI codes")
	}

	dispatchTestCommand(engine, "/log stop")
	dispatchTestCommand(engine, "/log start plain.log")
	host.LogWrites = nil
	engine.OnOutput(text.NewLine("\x1b[35mmagenta\x1b[m"))
	if logContains(host, "\x1b[35m") {
		t.Error("a later plain log must strip again")
	}
}

func TestLogRawModeSurvivesReload(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("t", `rune.log.start("test.log", { raw = true })`); err != nil {
		t.Fatal(err)
	}

	// Rebuild the VM and recover the mode from the open log.
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadCore(); err != nil {
		t.Fatal(err)
	}

	host.LogWrites = nil
	engine.OnOutput(text.NewLine("\x1b[1;34mblue after reload\x1b[m"))
	if !logContains(host, "\x1b[1;34m") {
		t.Errorf("raw mode must survive reload: %v", host.LogWrites)
	}
}

func TestLogStartBadOptsRaises(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("t", `rune.log.start("x.log", "raw")`); err == nil {
		t.Error("non-table opts should raise")
	}
}

func startTestLog(t *testing.T, engine *Engine, host *MockHost, opts string) {
	t.Helper()
	assertLua(t, engine, `assert(rune.log.start("test.log", `+opts+`))`)
	host.LogWrites = nil
}

func wantLogWrites(t *testing.T, host *MockHost, want ...string) {
	t.Helper()
	if !slices.Equal(host.LogWrites, want) {
		t.Fatalf("logged %q, want %q", host.LogWrites, want)
	}
}

// What a script prints is part of the transcript, including the usual
// "gag the line and echo a tidier one" trigger.
func TestLogIncludesScriptEcho(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	startTestLog(t, engine, host, "nil")
	assertLua(t, engine, `
		rune.echo(rune.style.red("plain"))
		rune.echo(1e15)
		rune.trigger.exact("ugly", function()
			rune.echo("tidy")
			return false
		end)
	`)
	engine.OnOutput(text.NewLine("ugly"))
	dispatchTestCommand(engine, "/echo typed")
	wantLogWrites(t, host, "plain", "1000000000000000", "tidy", "typed")

	assertLua(t, engine, `rune.log.stop()`)
	startTestLog(t, engine, host, "{ raw = true }")
	assertLua(t, engine, `rune.echo("\27[31mred\27[0m")`)
	wantLogWrites(t, host, "\x1b[31mred\x1b[0m")
}

func TestLogOmitsRuneMessages(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	startTestLog(t, engine, host, "nil")
	printed := len(host.PrintCalls)
	for _, cmd := range []string{"/help", "/hooks", "/world list", "/log status", "/lua 1 + 1", "/nope"} {
		dispatchTestCommand(engine, cmd)
	}
	assertLua(t, engine, `
		rune.hooks._call("connected", "example.com:23")
		rune.trigger.exact("boom", function() error("broken") end)
	`)
	engine.OnOutput(text.NewLine("boom"))
	if len(host.PrintCalls)-printed < 8 {
		t.Fatalf("expected every message on screen, got %q", host.PrintCalls[printed:])
	}
	wantLogWrites(t, host, "boom")
}

func TestLogPrintHookCanBeReplacedOrDisabled(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	startTestLog(t, engine, host, "nil")
	assertLua(t, engine, `
		rune.hooks.on("print", function(text) rune.log.write("[stamp] " .. text) end,
			{ name = "log-print", priority = 200 })
		rune.echo("one")
		rune.hooks.disable("log-print")
		rune.echo("two")
	`)
	wantLogWrites(t, host, "[stamp] one")
}

// A "print" handler may echo without recursing, and a handler the watchdog
// interrupts must not leave the event off for good.
func TestPrintHookReentry(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		seen = {}
		rune.hooks.on("print", function(text)
			seen[#seen + 1] = text
			rune.echo("nested " .. text)
		end)
		rune.echo("a")
		assert(#seen == 1, "a handler's own echo must not fire the event")
		rune.hooks.on("print", function() `+runawayLoop()+` end, { name = "runaway" })
	`)
	if last := host.PrintCalls[len(host.PrintCalls)-1]; last != "nested a" {
		t.Fatalf("last print = %q, want the handler's echo", last)
	}

	engine.CallTimeout = 50 * time.Millisecond
	if err := engine.DoString("t", `rune.echo("b")`); err == nil {
		t.Fatal("expected the watchdog to interrupt the handler")
	}
	engine.CallTimeout = defaultCallTimeout
	assertLua(t, engine, `
		rune.echo("c")
		assert(seen[#seen] == "c", "the event must fire again after an interruption")
	`)
}

func TestEchoBadArgumentBlamesCaller(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	err := engine.DoString("mine.lua", "\nrune.echo(nil)")
	if err == nil || !strings.Contains(err.Error(), "mine.lua") || !strings.Contains(err.Error(), "rune.echo: text must be a string") {
		t.Fatalf("error = %v, want one naming mine.lua", err)
	}
}
