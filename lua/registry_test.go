package lua

// Tests for the shared registry factory (registry.lua), exercised
// through the public trigger/alias/hook APIs the way user scripts use
// it: upsert-by-name, priority ordering, once, and mutation during
// dispatch (the snapshot guarantee).

import (
	"strings"
	"testing"

	"github.com/mmcdole/rune/text"
)

// TestRegistrationsRecordSource verifies that hooks, triggers, aliases,
// and timers record the registering script's file:line for listings and
// error attribution.
func TestRegistrationsRecordSource(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	script := `
		rune.hooks.on("output", function() end, {name = "h"})
		rune.trigger.contains("x", "look", {name = "t"})
		rune.alias.exact("n", "north")
		rune.timer.after(60, function() end, {name = "tm"})

		local function source_of(list, name)
			for _, item in ipairs(list) do
				if item.name == name then
					return item.source
				end
			end
		end

		for _, entry in ipairs({
			{"hook", rune.hooks.list(), "h"},
			{"trigger", rune.trigger.list(), "t"},
			{"alias", rune.alias.list(), "n"},
			{"timer", rune.timer.list(), "tm"},
		}) do
			local src = source_of(entry[2], entry[3])
			assert(src and src:find("attr_test"),
				entry[1] .. " source not recorded, got " .. tostring(src))
		end
	`
	if err := engine.DoString("attr_test.lua", script); err != nil {
		t.Fatalf("source attribution failed: %v", err)
	}
}

func TestRegistryUpsertByNameReplaces(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		rune.trigger.contains("food", "eat old", { name = "eater" })
		-- Same name, even disabled first: the new registration replaces
		-- the old wholesale and starts enabled.
		rune.trigger.disable("eater")
		rune.trigger.contains("food", "eat new", { name = "eater" })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("you see food here"))

	sent := host.DrainNetworkCalls()
	if len(sent) != 1 || sent[0] != "eat new" {
		t.Fatalf("expected exactly the replacement action, got %v", sent)
	}
	assertLua(t, engine, `assert(#rune.trigger.list() == 1, "upsert must not grow the registry")`)
}

func TestRegistryPriorityOrderAndInsertionTiebreak(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = {}
		local function mark(label)
			return function() fired[#fired + 1] = label end
		end
		-- Registered out of order on purpose; equal priorities keep
		-- insertion order.
		rune.hooks.on("output", mark("p30"),   { priority = 30 })
		rune.hooks.on("output", mark("p10-a"), { priority = 10 })
		rune.hooks.on("output", mark("p20"),   { priority = 20 })
		rune.hooks.on("output", mark("p10-b"), { priority = 10 })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("anything"))

	assertLua(t, engine, `
		local got = table.concat(fired, ",")
		assert(got == "p10-a,p10-b,p20,p30", "dispatch order was: " .. got)
	`)
}

func TestRegistryOnceRemovesAfterFirstFire(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		rune.trigger.contains("gong", "answer gong", { once = true })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("the gong sounds"))
	engine.OnOutput(text.NewLine("the gong sounds again"))

	sent := host.DrainNetworkCalls()
	if len(sent) != 1 {
		t.Fatalf("once trigger fired %d times: %v", len(sent), sent)
	}
	assertLua(t, engine, `assert(#rune.trigger.list() == 0, "once trigger should be removed")`)
}

func TestRegistryOnceTriggerCannotReenterItself(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		local calls = 0
		rune.trigger.contains("gong", function()
			calls = calls + 1
			if calls == 1 then rune.hooks._call("output", rune.line.new("gong")) end
		end, {once = true})
		rune.hooks._call("output", rune.line.new("gong"))
		assert(calls == 1, tostring(calls))
	`)
}

func TestRegistryOnceAlias(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		rune.alias.exact("gg", "cast gate", { once = true })
	`); err != nil {
		t.Fatal(err)
	}

	dispatchTestCommand(engine, "gg")
	dispatchTestCommand(engine, "gg")

	sent := host.DrainNetworkCalls()
	// First use expands; the alias is gone for the second, which goes
	// through as-is.
	if len(sent) != 2 || sent[0] != "cast gate" || sent[1] != "gg" {
		t.Fatalf("expected [cast gate, gg], got %v", sent)
	}
}

func TestRegistryOnceAliasCannotReenterItself(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		local calls = 0
		rune.alias.exact("look", function()
			calls = calls + 1
			if calls == 1 then rune.send("look") end
		end, {once = true})
		rune.send("look")
		assert(calls == 1)
	`)
	assertCommands(t, host, []string{"look"})
}

func TestRegistryRemovalDuringDispatchIsHonored(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = {}
		rune.hooks.on("output", function()
			fired[#fired + 1] = "first"
			rune.hooks.remove("victim")
		end, { priority = 10 })
		rune.hooks.on("output", function()
			fired[#fired + 1] = "victim"
		end, { name = "victim", priority = 20 })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("anything"))

	// The snapshot keeps iteration stable, but active() must skip an
	// entry removed earlier in the same dispatch.
	assertLua(t, engine, `
		assert(#fired == 1 and fired[1] == "first",
			"removed handler must not fire; fired: " .. table.concat(fired, ","))
	`)
}

func TestRegistryAdditionDuringDispatchWaitsForNext(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = {}
		registered = false
		rune.hooks.on("output", function()
			fired[#fired + 1] = "adder"
			if not registered then
				registered = true
				-- Priority 5 would sort BEFORE this handler; it must
				-- still not run during the current dispatch.
				rune.hooks.on("output", function()
					fired[#fired + 1] = "added"
				end, { priority = 5 })
			end
		end, { priority = 10 })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("first"))
	assertLua(t, engine, `
		assert(table.concat(fired, ",") == "adder",
			"added handler ran in the same dispatch: " .. table.concat(fired, ","))
	`)

	engine.OnOutput(text.NewLine("second"))
	assertLua(t, engine, `
		assert(table.concat(fired, ",") == "adder,added,adder",
			"next dispatch order wrong: " .. table.concat(fired, ","))
	`)
}

// TestRegistryChangesMarkOnlyTheirSnapshotStale verifies on_change routing:
// bind and bar registries mark their own UI snapshot stale on every change to
// their active set, dispatch-only registries mark nothing, and no-op changes
// notify nobody.
func TestRegistryChangesMarkOnlyTheirSnapshotStale(t *testing.T) {
	tests := []struct {
		name                string
		setup, action       string
		binds, layout, bars int
	}{
		{name: "trigger disable", setup: `h = rune.trigger.contains("x", "look")`, action: `h:disable()`},
		{name: "alias disable", setup: `rune.alias.exact("n", "north")`, action: `rune.alias.disable("n")`},
		{name: "bind add", action: `rune.bind("f5", function() end)`, binds: 1},
		{name: "bind disable", setup: `h = rune.bind("f5", function() end)`, action: `h:disable()`, binds: 1},
		{name: "bind disable no-op", setup: `h = rune.bind("f5", function() end); h:disable()`, action: `h:disable()`},
		{name: "unbind", setup: `rune.bind("f5", function() end)`, action: `rune.unbind("f5")`, binds: 1},
		{name: "bar add", action: `rune.ui.bar("x", function() return "x" end)`, bars: 1},
		{name: "bar toggle", setup: `rune.ui.bar("x", function() return "x" end)`, action: `rune.bars.toggle("x")`, bars: 1},
		{name: "refresh bars", action: `rune.ui.refresh_bars()`, bars: 1},
		{name: "group with a bind", setup: `rune.bind("f6", function() end, {group = "g"})`, action: `rune.group.disable("g")`, binds: 1},
		{name: "group with a bar", setup: `rune.ui.bar("x", function() return "x" end, {group = "g"})`, action: `rune.group.disable("g")`, bars: 1},
		{name: "group with only a trigger", setup: `rune.trigger.contains("x", "look", {group = "g"})`, action: `rune.group.disable("g")`},
		{name: "group enable no-op", setup: `rune.bind("f6", function() end, {group = "g"})`, action: `rune.group.enable("g")`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine, host, cleanup := setupTest(t)
			defer cleanup()
			if err := engine.DoString("setup", tt.setup); err != nil {
				t.Fatal(err)
			}
			host.DrainSnapshotChanges()
			if err := engine.DoString("action", tt.action); err != nil {
				t.Fatal(err)
			}
			binds, layout, bars := host.DrainSnapshotChanges()
			if binds != tt.binds || layout != tt.layout || bars != tt.bars {
				t.Fatalf("stale binds/layout/bars = %d/%d/%d, want %d/%d/%d",
					binds, layout, bars, tt.binds, tt.layout, tt.bars)
			}
		})
	}
}

// A trigger added during dispatch at a priority that sorts after the running
// one must not join the current pass: registries replace their item lists on
// change, so the dispatch loop keeps iterating the list it started with.
func TestRegistryAdditionSortedLaterWaitsForNext(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = {}
		registered = false
		rune.trigger.contains("line", function()
			fired[#fired + 1] = "adder"
			if not registered then
				registered = true
				rune.trigger.contains("line", function()
					fired[#fired + 1] = "added"
				end, { priority = 90 })
			end
		end, { priority = 10 })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("line one"))
	assertLua(t, engine, `
		assert(table.concat(fired, ",") == "adder",
			"added trigger ran in the same dispatch: " .. table.concat(fired, ","))
	`)

	engine.OnOutput(text.NewLine("line two"))
	assertLua(t, engine, `
		assert(table.concat(fired, ",") == "adder,adder,added",
			"next dispatch order wrong: " .. table.concat(fired, ","))
	`)
}

// Regression: an invalid option on re-registration deleted the existing
// entry (the name upsert ran first), then failed with a sort error.
func TestRegistryInvalidOptionsLeaveExistingEntry(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		rune.hooks.on("output", function() end, { name = "tick" })
		local ok, err = pcall(rune.hooks.on, "output", function() end, { name = "tick", priority = "high" })
		assert(not ok, "invalid priority must raise")
		assert(tostring(err):find("rune.hooks.on: opts.priority must be a number", 1, true), tostring(err))
		assert(rune.hooks.get("tick"), "existing hook must survive a rejected re-registration")
	`)
}

// Constructors reject arguments that could never work, naming the call.
func TestRegistryConstructorsRejectBadArguments(t *testing.T) {
	cases := []struct{ call, want string }{
		{`rune.alias.exact("kill", nil)`, "rune.alias.exact: action must be a function or string"},
		{`rune.alias.regex(nil, "kill")`, "rune.alias.regex: pattern must be a string"},
		{`rune.alias.regex("^k$", 42)`, "rune.alias.regex: action must be a function or string"},
		{`rune.trigger.contains(nil, "look")`, "rune.trigger.contains: pattern must be a string"},
		{`rune.trigger.regex(42, "look")`, "rune.trigger.regex: pattern must be a string"},
		{`rune.trigger.contains("x", 42)`, "rune.trigger.contains: action must be a function, string, or nil"},
		{`rune.trigger.contains("x", "y", { gag = "no" })`, "rune.trigger.contains: opts.gag must be a boolean"},
		{`rune.timer.after(-1, function() end)`, "rune.timer.after: seconds must be a non-negative number"},
		{`rune.timer.after(0/0, function() end)`, "rune.timer.after: seconds must be a non-negative number"},
		{`rune.timer.after(math.huge, function() end)`, "rune.timer.after: seconds must be a non-negative number"},
		{`rune.timer.every(0, function() end)`, "rune.timer.every: seconds must be a positive number"},
		{`rune.timer.every("5", function() end)`, "rune.timer.every: seconds must be a positive number"},
		{`rune.timer.after(5, nil)`, "rune.timer.after: action must be a function or string"},
		{`rune.hooks.on(42, function() end)`, "rune.hooks.on: event must be a string"},
		{`rune.hooks.on("output", "look")`, "rune.hooks.on: handler must be a function"},
		{`rune.gmcp.on(nil, function() end)`, "rune.gmcp.on: package must be a string"},
		{`rune.gmcp.on("Char", nil)`, "rune.gmcp.on: handler must be a function"},
		{`rune.trigger.contains("x", "y", { group = 7 })`, "rune.trigger.contains: opts.group must be a string"},
		{`rune.alias.regex("^k$", "kill", { once = "yes" })`, "rune.alias.regex: opts.once must be a boolean"},
	}
	for _, tc := range cases {
		t.Run(tc.call, func(t *testing.T) {
			engine, _, cleanup := setupTest(t)
			defer cleanup()
			err := engine.DoString("user_script", tc.call)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "user_script") {
				t.Fatalf("error %q does not point at the caller", err)
			}
		})
	}
}

// Removing an entry twice is a no-op the second time: no second
// on_remove or on_change for an entry that is already gone.
func TestRegistryRemoveIsIdempotent(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `_G.h = rune.bind("f5", function() end)`)
	host.DrainSnapshotChanges()
	assertLua(t, engine, `h:remove(); h:remove(); h:disable(); h:enable()`)
	if binds, _, _ := host.DrainSnapshotChanges(); binds != 1 {
		t.Fatalf("binds changed %d times, want 1", binds)
	}
}

// Regression: enable() is documented to reset the failure count, but a
// quarantined entry re-enabled was disabled again on its next failure.
func TestRegistryEnableResetsFailures(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		rune.trigger.contains("boom", function() error("broken") end, { name = "bad" })
	`)
	for range 3 {
		engine.OnOutput(text.NewLine("boom"))
	}
	assertLua(t, engine, `
		assert(not rune.trigger.get("bad")._data.enabled, "three failures must quarantine")
		rune.trigger.enable("bad")
	`)
	engine.OnOutput(text.NewLine("boom"))
	host.DrainPrintCalls()
	assertLua(t, engine, `
		assert(rune.trigger.get("bad")._data.enabled, "one failure after enable() must not quarantine again")
	`)
}

// Everything the embedded core registers is a core default; anything
// registered afterwards is not.
func TestRegistryCoreEntriesAreSealedAtBoot(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		local namespaces = { rune.hooks, rune.binds, rune.bars, rune.timer,
			rune.alias, rune.trigger, rune.command, rune.gmcp }
		for _, ns in ipairs(namespaces) do
			for _, row in ipairs(ns.list()) do
				assert(row.core, "boot entry not core: " .. tostring(row.name or row.event or row.key))
			end
		end
		rune.trigger.contains("x", "y", { name = "mine" })
		for _, row in ipairs(rune.trigger.list()) do
			if row.name == "mine" then assert(not row.core, "user entry marked core") end
		end
		assert(rune.timer.count() == 0, "the core registers no timers")
	`)
}

// Regression: hooks.clear() removed the core trigger dispatcher, so every
// trigger silently stopped. clear() now removes only user entries and
// restores Rune's own.
func TestRegistryClearRestoresCoreDefaults(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		rune.trigger.contains("food", "eat food")
		rune.hooks.on("output", function() end, { name = "mine" })
		rune.hooks.clear()
		assert(rune.hooks.get("mine") == nil, "user hook survived clear()")
		assert(rune.hooks.count() > 0, "core hooks must be restored")
	`)
	engine.OnOutput(text.NewLine("some food"))
	if sent := host.DrainNetworkCalls(); len(sent) != 1 || sent[0] != "eat food" {
		t.Fatalf("triggers stopped after hooks.clear(): %v", sent)
	}

	// clear(event) touches only that event; a removed or disabled core
	// entry comes back enabled with its failures forgiven.
	assertLua(t, engine, `
		rune.hooks.on("echo", function() end, { name = "echo-mine" })
		rune.hooks.on("output", function() end, { name = "out-mine" })
		local core
		for _, h in ipairs(rune.hooks.list()) do
			if h.event == "output" and h.core then core = h end
		end
		assert(core, "no core output hook")
		rune.hooks.clear("output")
		assert(rune.hooks.get("out-mine") == nil, "clear(event) kept a user hook on that event")
		assert(rune.hooks.get("echo-mine"), "clear(event) removed a hook on another event")
	`)
}

// Every registry namespace has the same management set, and handles and
// groups can toggle.
func TestRegistryUniformManagement(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		local namespaces = {
			hooks = rune.hooks, binds = rune.binds, bars = rune.bars, timer = rune.timer,
			alias = rune.alias, trigger = rune.trigger, command = rune.command, gmcp = rune.gmcp,
		}
		for label, ns in pairs(namespaces) do
			for _, verb in ipairs({ "get", "enable", "disable", "toggle", "remove",
					"list", "count", "clear", "remove_group" }) do
				assert(type(ns[verb]) == "function", label .. "." .. verb .. " missing")
			end
		end

		local h = rune.trigger.contains("x", "y", { name = "t", group = "g" })
		h:toggle()
		assert(not h._data.enabled, "handle toggle did not disable")
		assert(rune.trigger.toggle("t") and h._data.enabled, "namespace toggle did not enable")
		rune.group.toggle("g")
		assert(not rune.group.is_enabled("g"), "group toggle did not disable")
		rune.group.toggle("g")
		assert(rune.group.is_enabled("g"), "group toggle did not enable")
	`)
}

// An option a registry does not understand is ignored with a notice, which
// catches typos and unsupported options; the registration still succeeds.
func TestRegistryUnknownOptionNotice(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	cases := []struct {
		code, want string
	}{
		{`assert(rune.trigger.contains("x", "y", { gagg = true }))`, "unknown option 'gagg'"},
		{`assert(rune.hooks.on("connected", function() end, { once = true }))`, "unknown option 'once'"},
		{`assert(rune.timer.after(10, function() end, { priority = 1 }))`, "unknown option 'priority'"},
	}
	for _, tc := range cases {
		host.DrainPrintCalls()
		if err := engine.DoString("user_opts.lua", tc.code); err != nil {
			t.Fatal(err)
		}
		printed := strings.Join(host.DrainPrintCalls(), "\n")
		if !strings.Contains(printed, tc.want) {
			t.Fatalf("%s: expected %q, got %q", tc.code, tc.want, printed)
		}
		if !strings.Contains(printed, "@user_opts.lua:") {
			t.Fatalf("%s: expected caller attribution, got %q", tc.code, printed)
		}
	}
	host.DrainPrintCalls()
	assertLua(t, engine, `rune.trigger.contains("x", "y", { gag = true, priority = 10, once = true, group = "g" })`)
	if printed := host.DrainPrintCalls(); len(printed) != 0 {
		t.Fatalf("known options produced output: %q", printed)
	}
}

// Single-identity rule (registry.lua): a registry entry with a natural key
// (a bind's key, a bar's layout name, a command's name, an exact alias's
// phrase) is registered under that key as its name, so the whole management
// suite addresses it by the string the user typed. Anything that registers
// under two identities is the bug these cover.

// Registrations made without opts still answer to the management suite,
// which is what the two-identity split used to prevent.
func TestNaturalKeyIsTheName(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	cases := []struct {
		name  string
		setup string
		check string
	}{
		{
			name:  "bind",
			setup: `rune.bind("ctrl+g", function() end)`,
			check: `
				assert(rune.binds.get("ctrl+g"), "bind not addressable by key")
				assert(rune.binds.get("ctrl+g"):name() == "ctrl+g", "key must be the name")
				assert(rune.binds.disable("ctrl+g"), "disable by key must report success")
			`,
		},
		{
			name:  "bar",
			setup: `rune.ui.bar("vitals", function() return "" end)`,
			check: `
				assert(rune.bars.get("vitals"), "bar not addressable by layout name")
				assert(rune.bars.disable("vitals"), "disable by bar name must report success")
			`,
		},
		{
			name:  "exact alias",
			setup: `rune.alias.exact("gc", "get all from corpse")`,
			check: `
				assert(rune.alias.get("gc"), "exact alias not addressable by phrase")
				assert(rune.alias.disable("gc"), "disable by phrase must report success")
			`,
		},
		{
			name:  "multi-word exact alias uses its normalized phrase",
			setup: `rune.alias.exact("chat   off", "chatlog off")`,
			check: `assert(rune.alias.get("chat off"), "phrase must be normalized before naming")`,
		},
		{
			name:  "command",
			setup: `rune.command.add("greet", function() end, "Greet")`,
			check: `
				assert(rune.command.get("greet"), "command not addressable by name")
				assert(rune.command.disable("greet"), "disable by command name must report success")
			`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := engine.DoString("setup", c.setup); err != nil {
				t.Fatal(err)
			}
			assertLua(t, engine, c.check)
		})
	}
}

// The core's own registrations are made without opts, so they are the
// real regression target: before the single-identity rule they were
// unreachable by name.
func TestCoreRegistrationsAreAddressable(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		assert(rune.bars.get("status"), "the core status bar must be addressable")
		assert(rune.bars.disable("status"), "the core status bar must be manageable")
		assert(rune.bars.toggle("status"), "the core status bar must be toggleable")
		assert(rune.bars.toggle("status"), "the core status bar must toggle back")
		assert(rune.bars.toggle("missing") == false, "an unknown bar must not be created")
		assert(rune.binds.get("pgup"), "a default keymap bind must be addressable")
		assert(rune.command.get("quit"), "a built-in command must be addressable")
	`)
}

// One entry, one identity: a legacy name is dropped with a notice. It
// must not raise, because raising would abort the rest of the script
// that carried it, costing every registration below the stale line.
func TestKeyedRegistriesDeprecateAnExplicitName(t *testing.T) {
	cases := []struct {
		name    string
		code    string
		key     string
		present string // a management call proving the entry registered
	}{
		{
			name:    "bind",
			code:    `rune.bind("f1", function() end, { name = "other" })`,
			key:     "f1",
			present: `assert(rune.binds.get("f1"), "the bind must still register")`,
		},
		{
			name:    "bar",
			code:    `rune.ui.bar("clock", function() return "" end, { name = "other" })`,
			key:     "clock",
			present: `assert(rune.bars.get("clock"), "the bar must still register")`,
		},
		{
			name:    "exact alias",
			code:    `rune.alias.exact("gc", "get corpse", { name = "other" })`,
			key:     "gc",
			present: `assert(rune.alias.get("gc"), "the alias must still register")`,
		},
		{
			name:    "command",
			code:    `rune.command.add("greet", function() end, "d", { name = "other" })`,
			key:     "greet",
			present: `assert(rune.command.get("greet"), "the command must still register")`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			engine, host, cleanup := setupTest(t)
			defer cleanup()
			host.DrainPrintCalls()

			if err := engine.DoString("legacy", c.code); err != nil {
				t.Fatalf("a legacy name must not raise: %v", err)
			}

			printed := strings.Join(host.DrainPrintCalls(), "\n")
			if !strings.Contains(printed, "[Deprecated]") {
				t.Fatalf("expected a deprecation notice, got: %q", printed)
			}
			if !strings.Contains(printed, c.key) {
				t.Fatalf("the notice must name the key to use, got: %q", printed)
			}

			assertLua(t, engine, c.present)
		})
	}
}

// A script that never used the option must stay quiet, and a name that
// simply repeats the key is not a migration problem either.
func TestNoNoticeWithoutALegacyName(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.DrainPrintCalls()

	if err := engine.DoString("quiet", `
		rune.bind("f3", function() end)
		rune.bind("f4", function() end, { group = "combat" })
		rune.bind("f6", function() end, { name = "f6" })
	`); err != nil {
		t.Fatal(err)
	}

	if printed := strings.Join(host.DrainPrintCalls(), "\n"); printed != "" {
		t.Fatalf("expected no notice, got: %q", printed)
	}
}

// The whole point of not raising: everything after the stale line loads.
func TestALegacyNameDoesNotAbortTheScript(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("init.lua", `
		rune.alias.exact("before", "loaded first")
		rune.bind("f5", function() end, { name = "legacy-name" })
		rune.alias.exact("after", "loaded after the stale option")
	`); err != nil {
		t.Fatalf("the script must survive a legacy name: %v", err)
	}

	assertLua(t, engine, `
		assert(rune.alias.get("before"), "registrations before the stale line must survive")
		assert(rune.alias.get("after"), "registrations after the stale line must survive")
		assert(rune.binds.get("f5"), "the bind itself must register under its key")
	`)
}

// Re-registering a natural key replaces rather than accumulates, and the
// replacement is what you get back. The old handle going away must not
// take the live entry's index slot with it.
func TestReRegisteringAKeyReplaces(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		local count_before = rune.binds.count()
		local first = rune.bind("ctrl+g", function() end)
		local second = rune.bind("ctrl+g", function() end)

		assert(rune.binds.get("ctrl+g") == second, "get must return the replacement")
		assert(rune.binds.get("ctrl+g") ~= first, "the old handle must not linger")
		assert(rune.binds.count() == count_before + 1, "replacing must not grow the registry")

		-- Removing the displaced handle is a no-op that must not evict the
		-- live binding from the dispatch index.
		first:remove()
		assert(rune.binds.get("ctrl+g") == second, "removing the old handle must not evict the new one")
	`)
}

// h:action() returns the registered action across registries, which is
// the supported way to wrap an existing callback.
func TestHandleActionReturnsTheRegisteredAction(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		local fn = function() end
		rune.bind("f2", fn)
		assert(rune.binds.get("f2"):action() == fn, "bind action must be the callback")

		local render = function() return "" end
		rune.ui.bar("clock", render)
		assert(rune.bars.get("clock"):action() == render, "bar action must be the renderer")

		local handler = function() end
		rune.command.add("greet", handler, "Greet")
		assert(rune.command.get("greet"):action() == handler, "command action must be the handler")

		-- A string action comes back as the string, not wrapped in a function.
		rune.trigger.contains("hungry", "eat bread", { name = "feeder" })
		assert(rune.trigger.get("feeder"):action() == "eat bread", "string actions must round-trip")

		local on_out = function() end
		rune.hooks.on("output", on_out, { name = "watcher" })
		assert(rune.hooks.get("watcher"):action() == on_out, "hook action must be the handler")
	`)
}

// The documented pattern for extending a built-in: capture the action,
// re-register the key, call through.
func TestWrappingABuiltInCommand(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		local original = assert(rune.command.get("echo")):action()
		rune.command.add("echo", function(args)
			original("wrapped: " .. args)
		end, "Echo, wrapped")
	`); err != nil {
		t.Fatal(err)
	}

	dispatchTestCommand(engine, "/echo hello")

	printed := strings.Join(host.DrainPrintCalls(), "\n")
	if !strings.Contains(printed, "wrapped: hello") {
		t.Fatalf("wrapper did not call through, got: %q", printed)
	}
}

// The same pattern for a default bind, verbatim as the guides print it.
func TestWrappingADefaultBind(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		wrapped = false
		local scroll = assert(rune.binds.get("pgup")):action()
		rune.bind("pgup", function()
			scroll()
			wrapped = true
		end)
	`)

	assertLua(t, engine, `
		assert(rune.binds._dispatch("pgup"), "pgup should still be bound")
		assert(wrapped, "the wrapper did not run")
	`)
}

// get() addresses only what is registered, and unbinding takes the key
// out of the index it was registered under.
func TestGetReturnsNilForUnknownAndRemoved(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		assert(rune.binds.get("f9") == nil, "unknown key must be nil")
		assert(rune.trigger.get("nope") == nil, "unknown trigger name must be nil")

		rune.bind("f9", function() end)
		assert(rune.binds.get("f9"), "bind should be present after binding")
		assert(rune.unbind("f9"), "unbind must report success")
		assert(rune.binds.get("f9") == nil, "unbound key must be gone")
		assert(rune.unbind("f9") == false, "unbinding twice must report failure")
	`)
}
