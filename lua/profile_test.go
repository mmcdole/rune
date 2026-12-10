package lua

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/version"
)

func registerTestClockAdvance(engine *Engine, host *MockHost) {
	engine.vm.RegisterModule("testclock", map[string]script.GoFunc{
		"advance_ms": func(c *script.Call) error {
			host.Advance(time.Duration(c.Num(1) * float64(time.Millisecond)))
			return nil
		},
	}, nil)
}

func TestProfileLifecycleAndZeroOverheadSwap(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		assert(not rune.profile.is_running())
		local orig_guard = rune._guarded_call
		local orig_hooks = rune.hooks._call
		local orig_bars = rune.bars._render_all

		local empty = rune.profile.stats()
		assert(empty.running == false and empty.elapsed == 0 and empty.lua_time == 0 and empty.overhead == 0)
		assert(empty.lines == 0 and empty.prompts == 0 and empty.gmcp == 0 and empty.bar_passes == 0)
		assert(#empty.entries == 0)

		assert(rune.profile.start() == true)
		assert(rune.profile.start() == false, "second start must be a no-op")
		assert(rune.profile.is_running() == true)
		assert(rune._guarded_call ~= orig_guard)
		assert(rune.hooks._call ~= orig_hooks)
		assert(rune.bars._render_all ~= orig_bars)

		assert(rune.profile.stop() == true)
		assert(rune.profile.stop() == false, "second stop must be a no-op")
		assert(rune.profile.is_running() == false)
		assert(rune._guarded_call == orig_guard, "guarded_call must be restored on stop")
		assert(rune.hooks._call == orig_hooks, "hooks._call must be restored on stop")
		assert(rune.bars._render_all == orig_bars, "bars._render_all must be restored on stop")
	`)
}

func TestProfileSelfInclusiveMaxAndTotals(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	setup := `
		call_n = 0
		rune.alias.exact("hit", function()
			testclock.advance_ms(call_n == 1 and 10 or 2)
		end)
		rune.trigger.contains("goblin", function()
			call_n = call_n + 1
			testclock.advance_ms(call_n == 1 and 3 or 7)
			rune.send("hit")
		end, { name = "goblin-trig" })
		rune.gmcp.on("Char.Vitals", function()
			testclock.advance_ms(4)
		end, { name = "vitals-gmcp" })
		rune.ui.bar("hp", function()
			testclock.advance_ms(1)
			return "HP"
		end)
		rune.profile.start()
	`
	if err := engine.DoString("combat.lua", setup); err != nil {
		t.Fatal(err)
	}

	// Call 1: trig self=3ms + alias self=10ms -> trig incl=13ms
	// Call 2: trig self=7ms + alias self=2ms  -> trig incl=9ms
	// So trig max_time (self) = 7ms (not 13ms!), self_time = 10ms, total_time = 22ms.
	engine.OnOutput(text.NewLine("A goblin attacks!"))
	engine.OnOutput(text.NewLine("Another goblin!"))
	engine.OnPrompt(text.NewLine("HP> "), true)
	engine.OnGMCP("Char.Vitals", `{"hp":100}`)
	engine.RenderBars(80)
	host.Advance(100 * time.Millisecond)

	assertLua(t, engine, `
		local s = rune.profile.stats()
		assert(s.running == true)
		assert(s.lines == 2, "lines = " .. s.lines)
		assert(s.prompts == 1, "prompts = " .. s.prompts)
		assert(s.gmcp == 1, "gmcp = " .. s.gmcp)
		assert(s.bar_passes == 1, "bar_passes = " .. s.bar_passes)

		local by_name = {}
		local sum_self = 0
		for _, e in ipairs(s.entries) do
			if e.name then by_name[e.name] = e end
			sum_self = sum_self + e.self_time
		end
		assert(math.abs(sum_self - s.lua_time) < 1e-9, "lua_time must equal sum of self_time")

		local trig = by_name["goblin-trig"]
		assert(trig and trig.kind == "trigger" and trig.calls == 2)
		assert(math.abs(trig.self_time - 0.010) < 1e-6, "trig self = " .. trig.self_time)
		assert(math.abs(trig.total_time - 0.022) < 1e-6, "trig total = " .. trig.total_time)
		assert(math.abs(trig.mean_time - 0.005) < 1e-6, "trig mean = " .. trig.mean_time)
		assert(math.abs(trig.max_time - 0.007) < 1e-6, "trig max self = " .. trig.max_time)

		local alias = by_name["hit"]
		assert(alias and alias.kind == "alias" and alias.calls == 2)
		assert(math.abs(alias.self_time - 0.012) < 1e-6, "alias self = " .. alias.self_time)
		assert(math.abs(alias.total_time - 0.012) < 1e-6, "alias total = " .. alias.total_time)
		assert(math.abs(alias.max_time - 0.010) < 1e-6, "alias max = " .. alias.max_time)

		local match_hook = by_name["_trigger-output"]
		assert(match_hook and match_hook.kind == "hook" and match_hook.calls == 2)
		assert(match_hook.self_time < 0.001, "matching pass self must exclude trigger actions: " .. match_hook.self_time)
		assert(math.abs(match_hook.total_time - 0.022) < 1e-6, "matching pass total = " .. match_hook.total_time)

		local g = by_name["vitals-gmcp"]
		assert(g and g.kind == "gmcp" and g.calls == 1 and math.abs(g.self_time - 0.004) < 1e-6)

		-- Snapshot mutation must not corrupt internal stats.
		trig.calls = 999
		local s2 = rune.profile.stats()
		for _, e in ipairs(s2.entries) do
			if e.name == "goblin-trig" then
				assert(e.calls == 2, "stats() returned mutable internal bucket")
			end
		end
	`)
}

func TestProfileRecursionDoesNotDoubleCountInclusiveTime(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	setup := `
		depth_left = 3
		rune.alias.exact("rec", function()
			testclock.advance_ms(5)
			depth_left = depth_left - 1
			if depth_left > 0 then
				rune.send("rec")
			end
		end)
		rune.profile.start()
	`
	if err := engine.DoString("rec.lua", setup); err != nil {
		t.Fatal(err)
	}

	dispatchTestCommand(engine, "rec")

	assertLua(t, engine, `
		local s = rune.profile.stats()
		local rec
		for _, e in ipairs(s.entries) do
			if e.name == "rec" then rec = e end
		end
		assert(rec and rec.calls == 3, "calls = " .. tostring(rec and rec.calls))
		assert(math.abs(rec.self_time - 0.015) < 1e-6, "self = " .. rec.self_time)
		assert(math.abs(rec.total_time - 0.015) < 1e-6, "recursive total must not double-count: " .. rec.total_time)
		assert(math.abs(rec.max_time - 0.005) < 1e-6, "max = " .. rec.max_time)
	`)
}

func TestProfileMergesRemovedReaddedAndUnnamedOneShots(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	setup := `
		local function add_named()
			rune.trigger.contains("ping", function() testclock.advance_ms(2) end, { name = "pinger" })
		end
		local function add_once()
			rune.trigger.contains("once-line", function() testclock.advance_ms(3) end, { once = true })
		end
		local function add_timer(d)
			rune.timer.after(d, function() testclock.advance_ms(4) end)
		end

		rune.profile.start()
		add_named()
		add_once()
		add_timer(1)
		_G.readd_named = add_named
		_G.readd_once = add_once
		_G.readd_timer = add_timer
	`
	if err := engine.DoString("oneshot.lua", setup); err != nil {
		t.Fatal(err)
	}

	// Fire named trigger, remove it, re-add under same name, fire again, then remove it.
	engine.OnOutput(text.NewLine("ping"))
	assertLua(t, engine, `rune.trigger.remove("pinger"); readd_named()`)
	engine.OnOutput(text.NewLine("ping"))
	assertLua(t, engine, `rune.trigger.remove("pinger")`)

	// Fire two distinct unnamed once-triggers from the same site.
	engine.OnOutput(text.NewLine("once-line"))
	assertLua(t, engine, `readd_once()`)
	engine.OnOutput(text.NewLine("once-line"))

	// Fire two distinct unnamed one-shot timers with different delays from the same site.
	timers := host.DrainScheduledTimers()
	engine.OnTimer(timers[0].ID)
	assertLua(t, engine, `readd_timer(5)`)
	timers = host.DrainScheduledTimers()
	engine.OnTimer(timers[0].ID)

	assertLua(t, engine, `
		local s = rune.profile.stats()
		local named_rows, once_rows, timer_rows = 0, 0, 0
		for _, e in ipairs(s.entries) do
			if e.name == "pinger" then
				named_rows = named_rows + 1
				assert(e.calls == 2, "re-added named trigger calls = " .. e.calls)
			elseif e.kind == "trigger" and e.name == nil and e.label:find("once-line", 1, true) then
				once_rows = once_rows + 1
				assert(e.calls == 2, "merged unnamed once trigger calls = " .. e.calls)
				assert(not e.label:find("#", 1, true), "unnamed bucket label should not freeze #id: " .. e.label)
			elseif e.kind == "timer" and e.name == nil then
				timer_rows = timer_rows + 1
				assert(e.calls == 2, "merged unnamed one-shot timer calls = " .. e.calls)
				assert(not e.label:find("#", 1, true), "unnamed timer label should not freeze #id: " .. e.label)
			end
		end
		assert(named_rows == 1, "named_rows = " .. named_rows)
		assert(once_rows == 1, "once_rows = " .. once_rows)
		assert(timer_rows == 1, "timer_rows = " .. timer_rows)
	`)
}

func TestProfileCommandAndReloadPersistence(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	assertLua(t, engine, `
		rune.trigger.contains("tick", function() testclock.advance_ms(5) end, { name = "ticker" })
	`)

	host.DrainPrintCalls()
	dispatchTestCommand(engine, "/profile on")
	assertLua(t, engine, `assert(rune.profile.is_running())`)

	engine.OnOutput(text.NewLine("tick"))
	host.Advance(time.Second)

	// /profile reset from inside the /profile command must not pollute the fresh counters.
	dispatchTestCommand(engine, "/profile reset")
	assertLua(t, engine, `
		local s = rune.profile.stats()
		assert(s.running == true and s.lines == 0 and #s.entries == 0,
			"reset from /profile command left stale entries: " .. #s.entries)
	`)

	engine.OnOutput(text.NewLine("tick"))
	host.Advance(2 * time.Second)

	// /profile off from inside /profile must freeze elapsed and not record itself after stop.
	dispatchTestCommand(engine, "/profile off")
	host.Advance(10 * time.Second)
	assertLua(t, engine, `
		local s = rune.profile.stats()
		assert(s.running == false)
		assert(math.abs(s.elapsed - 2.005) < 0.01, "elapsed changed after stop: " .. s.elapsed)
		for _, e in ipairs(s.entries) do
			assert(e.name ~= "profile", "/profile off should not record itself after stopping")
		end
	`)

	// /profile report prints the header, totals line, and formatted columns.
	host.DrainPrintCalls()
	dispatchTestCommand(engine, "/profile report 5 max")
	printed := text.StripANSI(strings.Join(host.DrainPrintCalls(), "\n"))
	for _, want := range []string{"[Profile] stopped", "1 lines", "Lua ", "ms/s", "ticker"} {
		if !strings.Contains(printed, want) {
			t.Errorf("report missing %q:\n%s", want, printed)
		}
	}

	// Active profile persists across /reload with fresh counters; stop clears persistence.
	dispatchTestCommand(engine, "/profile start")
	engine.OnOutput(text.NewLine("tick"))
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadCore(); err != nil {
		t.Fatal(err)
	}
	assertLua(t, engine, `
		assert(rune.profile.is_running(), "profile should stay active across /reload")
		local s = rune.profile.stats()
		assert(s.lines == 0 and #s.entries == 0, "counters should start fresh after /reload")
	`)

	dispatchTestCommand(engine, "/profile stop")
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadCore(); err != nil {
		t.Fatal(err)
	}
	assertLua(t, engine, `assert(not rune.profile.is_running(), "stopped profile must not restart on /reload")`)
}

func TestProfileSurvivesWatchdogAbort(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	// Start (and calibrate) under the default timeout; only the runaway
	// trigger needs the short one.
	if err := engine.DoString("spin.lua", `
		rune.trigger.contains("spin", function() `+runawayLoop()+` end, { name = "spinner" })
		rune.trigger.contains("ok", function() testclock.advance_ms(3) end, { name = "healthy" })
		rune.profile.start()
	`); err != nil {
		t.Fatal(err)
	}

	engine.CallTimeout = 50 * time.Millisecond
	engine.OnOutput(text.NewLine("spin"))
	engine.CallTimeout = defaultCallTimeout
	engine.OnOutput(text.NewLine("ok"))

	if err := engine.DoString("check.lua", `
		local s = rune.profile.stats()
		local healthy, match_hook
		for _, e in ipairs(s.entries) do
			if e.name == "healthy" then healthy = e end
			if e.name == "_trigger-output" then match_hook = e end
		end
		assert(healthy and healthy.calls == 1, "healthy trigger should record after watchdog abort")
		assert(math.abs(healthy.self_time - 0.003) < 0.002, "healthy self_time = " .. healthy.self_time)
		assert(match_hook and match_hook.total_time >= 0.002,
			"outer _trigger-output active_depth must reset after watchdog abort: total_time = " ..
			tostring(match_hook and match_hook.total_time))
	`); err != nil {
		t.Fatal(err)
	}
}

func TestProfileUnwindsLeakedInnerFramesCaughtByPcall(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	// Install a custom orig_guarded_call before start() that raises once for
	// inner_boom, simulating an inner unwind caught by an outer callback's pcall.
	if err := engine.DoString("pcall_unwind.lua", `
		rune.alias.exact("inner_boom", function() testclock.advance_ms(4) end)
		rune.trigger.contains("wrap", function()
			testclock.advance_ms(2)
			pcall(rune.send, "inner_boom")
		end, { name = "outer-wrap" })

		local real_guard = rune._guarded_call
		local should_raise = true
		rune._guarded_call = function(label, data, fn, ...)
			if should_raise and data.name == "inner_boom" then
				should_raise = false
				error("simulated unwind", 0)
			end
			return real_guard(label, data, fn, ...)
		end
		rune.profile.start()
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("wrap"))
	// Now invoke inner_boom normally; if its active_depth had stayed stuck at 1,
	// total_time would remain 0.
	dispatchTestCommand(engine, "inner_boom")

	assertLua(t, engine, `
		local s = rune.profile.stats()
		local inner
		for _, e in ipairs(s.entries) do
			if e.name == "inner_boom" then inner = e end
		end
		assert(inner and inner.calls == 1, "inner_boom calls = " .. tostring(inner and inner.calls))
		assert(math.abs(inner.total_time - 0.004) < 0.002,
			"inner_boom active_depth leaked across pcall unwind: total_time = " .. inner.total_time)
	`)
}

type stepClockHost struct {
	*MockHost
	step time.Duration
}

func (s *stepClockHost) Now() time.Time {
	s.MockHost.Advance(s.step)
	return s.MockHost.Now()
}

func TestProfileCalibratesOverheadAndSubtractsFromParents(t *testing.T) {
	base := NewMockHost()
	host := &stepClockHost{MockHost: base, step: 10 * time.Microsecond}
	engine := NewEngine(host)
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadCore(); err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	registerTestClockAdvance(engine, base)

	// Three-level nesting: _trigger-output -> outer-trig -> inner-alias (leaf).
	// Each clock() call advances 10us, so calibration measures ~10.2us per nested
	// child call absorbed by parents.
	if err := engine.DoString("cal.lua", `
		rune.alias.exact("leaf_hit", function()
			testclock.advance_ms(5)
		end)
		rune.trigger.contains("combo", function()
			testclock.advance_ms(2)
			rune.send("leaf_hit")
		end, { name = "combo-trig" })
		rune.trigger.contains("noop", function() end, { name = "noop-trig" })
		rune.profile.start()
	`); err != nil {
		t.Fatal(err)
	}

	// Right after start(): calibration dummies must not leak into stats or totals.
	assertLua(t, engine, `
		local s = rune.profile.stats()
		assert(s.overhead > 9e-6 and s.overhead < 12e-6, "unexpected calibrated overhead: " .. s.overhead)
		assert(#s.entries == 0, "calibration entries leaked: " .. #s.entries)
		assert(s.lua_time == 0 and s.lines == 0, "calibration polluted totals")
	`)

	// Empty line with a cheap child: parent self time must clamp at 0, never negative.
	engine.OnOutput(text.NewLine("noop"))
	// 3-level nested call: overhead subtracted per direct child at each parent level,
	// leaf untouched, and total_time stays consistent with corrected self_time.
	engine.OnOutput(text.NewLine("combo"))

	assertLua(t, engine, `
		local s = rune.profile.stats()
		local by_name = {}
		local sum_self = 0
		for _, e in ipairs(s.entries) do
			assert(e.self_time >= 0, "negative self_time for " .. e.label)
			assert(e.total_time + 1e-12 >= e.self_time, "total_time < self_time for " .. e.label)
			sum_self = sum_self + e.self_time
			if e.name then by_name[e.name] = e end
		end
		assert(math.abs(sum_self - s.lua_time) < 1e-9, "lua_time must equal sum of self_time")

		local hook = by_name["_trigger-output"]
		local trig = by_name["combo-trig"]
		local leaf = by_name["leaf_hit"]
		local noop = by_name["noop-trig"]
		assert(hook and trig and leaf and noop)

		-- Leaf keeps its raw duration (5ms + 10us clock step), no subtraction.
		assert(math.abs(leaf.self_time - 0.005010) < 1e-6, "leaf self = " .. leaf.self_time)
		-- Parent subtracts 1 * overhead; total_time == parent.self + leaf.self.
		assert(math.abs(trig.total_time - (trig.self_time + leaf.self_time)) < 1e-9,
			"trig total_time inconsistent: " .. trig.total_time .. " vs " .. (trig.self_time + leaf.self_time))
		-- Grandparent total_time == sum of all corrected self times in its tree.
		local tree_sum = hook.self_time + trig.self_time + leaf.self_time + noop.self_time
		assert(math.abs(hook.total_time - tree_sum) < 1e-9,
			"hook total_time inconsistent: " .. hook.total_time .. " vs " .. tree_sum)
		-- _trigger-output ran twice (20us raw self each) and subtracted 1 * overhead per call (~9.8us each).
		local expected_hook_self = 2 * (20e-6 - s.overhead)
		assert(math.abs(hook.self_time - expected_hook_self) < 1e-7,
			"hook self = " .. hook.self_time .. " expected " .. expected_hook_self)
	`)

	// Per-call clamping at 0: with step=0, a call whose raw self (0) is below
	// overhead must clamp to 0 and must not reduce previously accumulated self_time.
	host.step = 0
	engine.OnOutput(text.NewLine("noop"))
	assertLua(t, engine, `
		local s = rune.profile.stats()
		local hook
		for _, e in ipairs(s.entries) do
			if e.name == "_trigger-output" then hook = e end
		end
		local expected_hook_self = 2 * (20e-6 - s.overhead)
		assert(hook.calls == 3, "hook calls = " .. hook.calls)
		assert(math.abs(hook.self_time - expected_hook_self) < 1e-7,
			"clamped call should not reduce prior self_time: " .. hook.self_time)
	`)

	// Overhead persists in stats() after stop() and appears in /profile report header,
	// then resets to 0 on reset() while stopped.
	dispatchTestCommand(engine, "/profile off")
	base.DrainPrintCalls()
	dispatchTestCommand(engine, "/profile report")
	printed := text.StripANSI(strings.Join(base.DrainPrintCalls(), "\n"))
	if !strings.Contains(printed, "wrapper overhead:") || !strings.Contains(printed, "subtracted from parents") {
		t.Errorf("report header missing overhead note:\n%s", printed)
	}

	assertLua(t, engine, `
		assert(rune.profile.stats().overhead > 0, "overhead should persist after stop")
		rune.profile.reset()
		assert(rune.profile.stats().overhead == 0, "overhead should clear on reset while stopped")
	`)
}

type realClockHost struct {
	*MockHost
}

func (r *realClockHost) Now() time.Time {
	return time.Now()
}

func TestProfileRealClockCalibration(t *testing.T) {
	base := NewMockHost()
	host := &realClockHost{MockHost: base}
	engine := NewEngine(host)
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadCore(); err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	if err := engine.DoString("real.lua", `
		for i = 1, 20 do
			rune.trigger.contains("tick", function() end, { name = "t" .. i })
		end
		rune.profile.start()
	`); err != nil {
		t.Fatal(err)
	}

	assertLua(t, engine, `
		local s = rune.profile.stats()
		assert(s.overhead >= 0, "overhead must be non-negative")
		assert(#s.entries == 0, "calibration dummies must not appear in stats")
	`)
	// Go's monotonic clock on Windows uses ~0.5ms InterruptTime ticks, so a
	// 50-call LuaJIT calibration batch can finish inside a single tick (0).
	if runtime.GOOS != "windows" {
		assertLua(t, engine, `
			local s = rune.profile.stats()
			assert(s.overhead > 0, "real-clock calibration must measure positive overhead")
		`)
	}

	for range 50 {
		engine.OnOutput(text.NewLine("tick"))
	}
	assertLua(t, engine, `
		local s = rune.profile.stats()
		for _, e in ipairs(s.entries) do
			assert(e.self_time >= 0, "negative self_time")
			assert(e.total_time + 1e-12 >= e.self_time, "total_time < self_time")
		end
	`)

	dispatchTestCommand(engine, "/profile off")
	base.DrainPrintCalls()
	dispatchTestCommand(engine, "/profile report 5")
	printed := text.StripANSI(strings.Join(base.DrainPrintCalls(), "\n"))
	if runtime.GOOS != "windows" && (!strings.Contains(printed, "wrapper overhead:") || !strings.Contains(printed, "subtracted from parents")) {
		t.Errorf("real-clock report header missing overhead note:\n%s", printed)
	}
	t.Log("\n" + printed)
}

func reloadCore(t *testing.T, engine *Engine) {
	t.Helper()
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadCore(); err != nil {
		t.Fatal(err)
	}
}

func TestProfileSaveCompareDeleteAcrossReload(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	assertLua(t, engine, `
		local ok, err = rune.profile.save("early")
		assert(ok == nil and err:find("no profile run"), "save before any run must fail: " .. tostring(err))

		rune.trigger.contains("tick", function() testclock.advance_ms(2) end, { name = "ticker" })
		rune.trigger.contains("old", function() testclock.advance_ms(1.5) end, { name = "oldie" })
		rune.profile.start()

		for _, bad in ipairs({ "all", "All", "ALL", "Base", "12", "a b", "", ".hidden", "-x",
				"con", "nul.txt", "lpt9", string.rep("a", 65) }) do
			local ok, err = rune.profile.save(bad)
			assert(ok == nil and type(err) == "string", "name must be rejected: " .. bad)
		end
		for _, nonstr in ipairs({ 123, true, {} }) do
			local ok, err = rune.profile.save(nonstr)
			assert(ok == nil and err == "snapshot name must be a string", "non-string must return nil, err: " .. tostring(err))
		end
		local ok_nil, err_nil = rune.profile.save(nil)
		assert(ok_nil == nil and err_nil == "snapshot name must be a string", "nil must return nil, err: " .. tostring(err_nil))
		assert(rune.profile.save(string.rep("a", 64)), "64 characters is the limit")
		assert(rune.profile.delete(string.rep("a", 64)) == true)
	`)
	engine.OnOutput(text.NewLine("tick"))
	engine.OnOutput(text.NewLine("tick"))
	engine.OnOutput(text.NewLine("old"))
	host.Advance(time.Second)
	assertLua(t, engine, `
		-- keys are printable: named entries key by kind, scope and name
		for _, e in ipairs(rune.profile.stats().entries) do
			assert(not e.key:find("\0", 1, true), "key must not hold NUL: " .. e.label)
		end
		local keys = {}
		for _, e in ipairs(rune.profile.stats().entries) do keys[e.key] = true end
		assert(keys["n|trigger|output|ticker"], "named key")
		assert(rune.profile.save("before"))
		rune.profile.stop()
	`)

	// The file carries format, engine and rune_version; the name is the
	// file's, not a field.
	var saved map[string]any
	if err := json.Unmarshal([]byte(host.Profiles["before"]), &saved); err != nil {
		t.Fatalf("snapshot file is not JSON: %v", err)
	}
	if saved["format"] != float64(1) || saved["engine"] == nil || saved["rune_version"] != version.Number {
		t.Errorf("snapshot file fields: format=%v engine=%v rune_version=%v",
			saved["format"], saved["engine"], saved["rune_version"])
	}
	if _, has := saved["name"]; has {
		t.Error("snapshot file must not store its name")
	}

	// Snapshots are files: they survive /reload, and nothing is kept in
	// rune.session for them.
	reloadCore(t, engine)
	registerTestClockAdvance(engine, host)
	assertLua(t, engine, `
		local snap = assert(rune.profile.load("before"), "snapshot must survive /reload")
		assert(snap.name == "before" and snap.format == 1)
		assert(rune.session.get("_profile_saved") == nil and rune.session.get("_profile_saved:before") == nil,
			"no session copy of snapshots")
		rune.trigger.contains("tick", function() testclock.advance_ms(3) end, { name = "ticker" })
		rune.trigger.contains("new", function() testclock.advance_ms(4) end, { name = "newbie" })
		rune.profile.start()
	`)
	engine.OnOutput(text.NewLine("tick"))
	engine.OnOutput(text.NewLine("new"))
	host.Advance(time.Second)

	assertLua(t, engine, `
		-- against the current run
		local live = assert(rune.profile.compare("before"))
		assert(live.before.name == "before" and live.after.name == "current")

		assert(rune.profile.save("after"))
		local c = assert(rune.profile.compare("before", "after"))
		assert(c.before.lines == 3 and c.after.lines == 2, "lines " .. c.before.lines .. " " .. c.after.lines)

		local by = {}
		for _, r in ipairs(c.rows) do by[r.label:match('"(%w+)"') or r.label] = r end
		local t, o, n = by.ticker, by.oldie, by.newbie
		assert(t and t.before_calls == 2 and t.after_calls == 1, "ticker calls")
		assert(t.name == "ticker" and n.name == "newbie", "rows carry the entry name")
		assert(math.abs(t.before_mean - 0.002) < 1e-9 and math.abs(t.after_mean - 0.003) < 1e-9, "ticker means")
		assert(math.abs(t.delta - 0.001) < 1e-9 and math.abs(t.delta_pct - 50) < 1e-6, "ticker delta")
		assert(o and o.after_mean == nil and math.abs(o.delta + 0.0015) < 1e-9 and o.delta_pct == nil, "oldie gone")
		assert(n and n.before_mean == nil and n.delta_pct == nil and math.abs(n.delta - 0.004) < 1e-9, "newbie new")
		assert(c.rows[1] == n and c.rows[2] == o and c.rows[3] == t, "rows sorted by size of change")

		local list = assert(rune.profile.list())
		assert(#list == 2, "two snapshots listed")
		for _, r in ipairs(list) do
			if r.name == "before" then assert(r.lines == 3 and r.entries >= 2 and r.rune_version == rune.version) end
		end

		-- delete: one name at a time
		assert(rune.profile.delete("nope") == false)
		assert(rune.profile.delete("after") == true)
		local gone, err = rune.profile.load("after")
		assert(gone == nil and err:find("no saved snapshot"), tostring(err))
		assert(#rune.profile.list() == 1)
		local ok, derr = rune.profile.delete("All")
		assert(ok == nil and type(derr) == "string", "delete checks the name")
		local cok, cerr = rune.profile.compare("after")
		assert(cok == nil and cerr:find("no saved snapshot"), tostring(cerr))
	`)
}

func TestProfileLoadRefusesBadFilesAndListSkipsThem(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	good := func(savedAt int) string {
		return fmt.Sprintf(`{"format":1,"saved_at":%d,"engine":"lunar","rune_version":"x",`+
			`"elapsed":10,"lua_time":0.01,"lines":5,"entries":[{"key":"k","kind":"trigger",`+
			`"label":"Trigger \"t\"","calls":2,"self_time":0.004,"total_time":0.004,"max_time":0.003}]}`, savedAt)
	}
	host.Profiles = map[string]string{
		"zeta":     good(100),
		"alpha":    good(200),
		"beta":     good(100),
		"corrupt":  `{"format":1,`,
		"future":   `{"format":2,"saved_at":1,"elapsed":1,"lua_time":0,"lines":0,"entries":[]}`,
		"noformat": `{"saved_at":1,"elapsed":1,"lua_time":0,"lines":0,"entries":[]}`,
		"badentry": `{"format":1,"saved_at":1,"elapsed":1,"lua_time":0,"lines":0,"entries":[{"key":"k"}]}`,
		"notable":  `[1,2]`,
	}

	assertLua(t, engine, `
		local function refused(name, want)
			local snap, err = rune.profile.load(name)
			assert(snap == nil and err and err:find(want, 1, true),
				name .. ": " .. tostring(err))
		end
		refused("corrupt", 'snapshot "corrupt" is not valid JSON')
		refused("future", 'snapshot "future" has unsupported format 2')
		refused("noformat", "unsupported format nil")
		refused("badentry", 'snapshot "badentry" is malformed')
		refused("notable", "unsupported format nil")
		refused("missing", 'no saved snapshot "missing"')

		-- list keeps only the files that load, by saved_at, then name
		local list = assert(rune.profile.list())
		local names = {}
		for i, r in ipairs(list) do names[i] = r.name end
		assert(table.concat(names, ",") == "beta,zeta,alpha", table.concat(names, ","))

		-- compare reports why a snapshot can't be used
		local c, err = rune.profile.compare("future", "beta")
		assert(c == nil and err:find("unsupported format"), tostring(err))
	`)

	host.ProfileErr = errors.New("disk on fire")
	assertLua(t, engine, `
		local list, err = rune.profile.list()
		assert(list == nil and err == "disk on fire", tostring(err))
		local snap, lerr = rune.profile.load("beta")
		assert(snap == nil and lerr == "disk on fire", tostring(lerr))
	`)
}

func TestProfileSaveListCompareDeleteCommands(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	registerTestClockAdvance(engine, host)

	assertLua(t, engine, `
		rune.trigger.contains("tick", function() testclock.advance_ms(2) end, { name = "ticker" })
		rune.trigger.contains("old", function() testclock.advance_ms(1) end, { name = "oldie" })
	`)
	dispatchTestCommand(engine, "/profile on")
	engine.OnOutput(text.NewLine("tick"))
	engine.OnOutput(text.NewLine("old"))
	host.Advance(time.Second)

	host.DrainPrintCalls()
	dispatchTestCommand(engine, "/profile save Base")
	dispatchTestCommand(engine, "/profile save base")
	dispatchTestCommand(engine, "/profile save base")
	dispatchTestCommand(engine, "/profile save all")
	dispatchTestCommand(engine, "/profile save 1.0")
	dispatchTestCommand(engine, "/profile list")
	saveOut := text.StripANSI(strings.Join(host.DrainPrintCalls(), "\n"))
	if !regexp.MustCompile(`base\s+\d{4}-\d{2}-\d{2} \d{2}:\d{2}`).MatchString(saveOut) {
		t.Errorf("/profile list must show the save date:\n%s", saveOut)
	}

	// oldie is gone from the current run after the reset
	dispatchTestCommand(engine, "/profile reset")
	engine.OnOutput(text.NewLine("tick"))
	dispatchTestCommand(engine, "/profile compare base 5")
	compareOut := text.StripANSI(strings.Join(host.DrainPrintCalls(), "\n"))
	if strings.Contains(compareOut, "new") || strings.Contains(compareOut, "-100%") {
		t.Errorf("ticker is in both runs and oldie must show as gone:\n%s", compareOut)
	}
	for _, line := range strings.Split(compareOut, "\n") {
		if strings.Contains(line, "oldie") && !strings.Contains(line, "gone") {
			t.Errorf("oldie row must show gone: %q", line)
		}
		if strings.HasPrefix(line, "─") {
			if w := len([]rune(line)); w != 101 {
				t.Errorf("divider is %d wide, want 101 (the header)", w)
			}
		}
	}

	dispatchTestCommand(engine, "/profile compare 1.0")
	dispatchTestCommand(engine, "/profile compare base 0")
	dispatchTestCommand(engine, "/profile compare missing")
	dispatchTestCommand(engine, "/profile delete missing")
	dispatchTestCommand(engine, "/profile delete Base")
	dispatchTestCommand(engine, "/profile delete")
	dispatchTestCommand(engine, "/profile delete base")
	dispatchTestCommand(engine, "/profile delete 1.0")
	dispatchTestCommand(engine, "/profile list")
	printed := saveOut + "\n" + compareOut + "\n" + text.StripANSI(strings.Join(host.DrainPrintCalls(), "\n"))
	for _, want := range []string{
		"must be lowercase letters", "saved base", "saved base (replaced)", "must not be a number or \"all\"",
		"saved 1.0", "saved snapshots", "compare base -> current", "chg %", "ticker", "gone",
		"compare 1.0 -> current", "usage: /profile compare",
		"no saved snapshot \"missing\"", "usage: /profile delete <name>",
		"deleted base", "deleted 1.0", "no saved snapshots",
	} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
	if len(host.Profiles) != 0 {
		t.Errorf("every snapshot was deleted, files left: %v", host.Profiles)
	}
	t.Log("\n" + printed)
}

func TestCheckProfileName(t *testing.T) {
	ok := []string{"base", "a", "0start", "run-2", "v1.2_x", "con2", "nul_", "comx", strings.Repeat("a", ProfileNameMax)}
	for _, name := range ok {
		if err := CheckProfileName(name); err != nil {
			t.Errorf("%q: unexpected error %v", name, err)
		}
	}
	bad := map[string]string{
		"":                                    "empty",
		strings.Repeat("a", ProfileNameMax+1): "longer than",
		"Base":                                "lowercase",
		".hidden":                             "start with",
		"-x":                                  "start with",
		"_x":                                  "start with",
		"..":                                  "start with",
		"a b":                                 "lowercase",
		"a/b":                                 "lowercase",
		`a\b`:                                 "lowercase",
		"all":                                 `"all"`,
		"12":                                  "number",
		"con":                                 "reserved on Windows",
		"nul.txt":                             "reserved on Windows",
		"com1":                                "reserved on Windows",
		"lpt9.x.y":                            "reserved on Windows",
	}
	for name, want := range bad {
		err := CheckProfileName(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want an error containing %q", name, err, want)
		}
	}
}
