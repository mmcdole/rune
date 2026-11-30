package lua

import (
	"strings"
	"testing"

	"github.com/mmcdole/rune/text"
)

// Span triggers collect complete lines until span.to, span.max, or an explicit
// boundary closes them.

// assertLua runs a Lua assert() block and fails the test on error.
func assertLua(t *testing.T, engine *Engine, code string) {
	t.Helper()
	if err := engine.DoString("assert", code); err != nil {
		t.Fatal(err)
	}
}

func TestSpanCollectsAcrossLines(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.regex("^(\\w+) tells you: (.+)$", function(m, ctx)
			fired = fired + 1
			got_name = m[1]
			got_text = ctx.text
			got_lines = #ctx.lines
			got_first = ctx.lines[1]:clean()
		end, { span = { to = "\\x1b\\[0?m\\s*$", raw = true, max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("\x1b[1;32mDrake tells you: part one of a"))
	engine.OnOutput(text.NewLine("long wrapped message"))
	engine.OnOutput(text.NewLine("that finally ends\x1b[m"))

	assertLua(t, engine, `
		assert(fired == 1, "fired: " .. fired)
		assert(got_name == "Drake", "name: " .. tostring(got_name))
		assert(got_text == "part one of a long wrapped message that finally ends",
			"text: " .. tostring(got_text))
		assert(got_lines == 3, "lines: " .. tostring(got_lines))
		assert(got_first == "Drake tells you: part one of a", "first: " .. tostring(got_first))
	`)
}

func TestSpanSingleLineWhenHeaderMatchesTerminator(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.regex("^(\\w+) tells you: (.+)$", function(m, ctx)
			fired = fired + 1
			got_text = ctx.text
		end, { span = { to = "\\x1b\\[0?m\\s*$", raw = true } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("\x1b[1;32mDrake tells you: short one\x1b[m"))
	engine.OnOutput(text.NewLine("an unrelated following line"))

	assertLua(t, engine, `
		assert(fired == 1, "fired: " .. fired)
		assert(got_text == "short one", "text: " .. tostring(got_text))
	`)
}

func TestSpanMaxFlush(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.starts("Quest log:", function(m, ctx)
			fired = fired + 1
			got_lines = #ctx.lines
			got_text = ctx.text
		end, { span = { to = "NEVER MATCHES ANYTHING", max = 3 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Quest log: two entries"))
	engine.OnOutput(text.NewLine("- slay the dragon"))
	assertLua(t, engine, `assert(fired == 0, "fired early: " .. fired)`)
	engine.OnOutput(text.NewLine("- find the ring"))

	assertLua(t, engine, `
		assert(fired == 1, "fired: " .. fired)
		assert(got_lines == 3, "lines: " .. tostring(got_lines))
		assert(got_text == "Quest log: two entries - slay the dragon - find the ring",
			"text: " .. tostring(got_text))
	`)
}

func TestSpanMaxOnlyNoTerminator(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.exact("Your stats:", function(m, ctx)
			fired = fired + 1
			got_lines = #ctx.lines
		end, { span = { max = 2 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Your stats:"))
	engine.OnOutput(text.NewLine("STR 12  DEX 14"))

	assertLua(t, engine, `
		assert(fired == 1, "fired: " .. fired)
		assert(got_lines == 2, "lines: " .. tostring(got_lines))
	`)
}

func TestSpanGagHidesEveryLine(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		rune.trigger.starts("SPAM:", nil,
			{ gag = true, span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	for i, l := range []string{"SPAM: buy swords", "very cheap", "limited time END"} {
		if _, show := engine.OnOutput(text.NewLine(l)); show {
			t.Errorf("line %d (%q) should be gagged", i, l)
		}
	}
	if _, show := engine.OnOutput(text.NewLine("a normal line")); !show {
		t.Error("line after the span should display")
	}
}

func TestDiscardSpansDropsStateWithoutFiring(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		got_text = nil
		rune.trigger.starts("Story:", function(matches, ctx)
			fired = fired + 1
			got_text = ctx.text
		end, { span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Story: discarded"))
	engine.DiscardSpans()
	assertLua(t, engine, `assert(fired == 0, "discard fired span action")`)

	engine.OnOutput(text.NewLine("Story: retained"))
	engine.OnOutput(text.NewLine("ending END"))
	assertLua(t, engine, `
		assert(fired == 1, "trigger did not work after discard")
		assert(got_text == "Story: retained ending END",
			"discarded text leaked into next span: " .. tostring(got_text))
	`)
}

func TestSpanNewHeaderRestarts(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		texts = {}
		rune.trigger.regex("^(\\w+) tells you: (.+)$", function(m, ctx)
			texts[#texts + 1] = ctx.text
		end, { span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Drake tells you: first message"))
	engine.OnOutput(text.NewLine("with a wrap"))
	engine.OnOutput(text.NewLine("Soblak tells you: second message"))
	engine.OnOutput(text.NewLine("that terminates END"))

	assertLua(t, engine, `
		assert(#texts == 2, "fires: " .. #texts)
		assert(texts[1] == "first message with a wrap", "first: " .. tostring(texts[1]))
		assert(texts[2] == "second message that terminates END", "second: " .. tostring(texts[2]))
	`)
}

func TestSpanContinuationsStillHitOtherTriggers(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	// A higher-priority trigger rewrites a continuation line; the
	// display shows the rewrite and the span captures the rewritten
	// text (spans see what the trigger itself would have seen).
	if err := engine.DoString("setup", `
		rune.trigger.contains("dragon", function(m, ctx)
			return ctx.line:clean():gsub("dragon", "DRAGON")
		end, { priority = 10 })
		rune.trigger.regex("^(\\w+) tells you: (.+)$", function(m, ctx)
			got_text = ctx.text
		end, { priority = 50, span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Drake tells you: beware the"))
	modified, show := engine.OnOutput(text.NewLine("dragon ahead END"))
	if !show || !strings.Contains(modified, "DRAGON") {
		t.Errorf("continuation should display rewritten, got %q show=%v", modified, show)
	}

	assertLua(t, engine, `
		assert(got_text == "beware the DRAGON ahead END", "text: " .. tostring(got_text))
	`)
}

func TestSpanOnceRemovesAfterCompletion(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.regex("^(\\w+) tells you: (.+)$", function()
			fired = fired + 1
		end, { name = "one-shot", once = true, span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Drake tells you: still open"))
	assertLua(t, engine, `
		assert(#rune.trigger.list() == 1, "should survive the header match")
	`)
	engine.OnOutput(text.NewLine("now done END"))
	engine.OnOutput(text.NewLine("Drake tells you: again END"))

	assertLua(t, engine, `
		assert(fired == 1, "fired: " .. fired)
		assert(#rune.trigger.list() == 0, "should be removed after completion")
	`)
}

func TestOnceSpanNewHeaderFiresOnlyPreviousSpan(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		got_text = nil
		rune.trigger.starts("Story:", function(matches, ctx)
			fired = fired + 1
			got_text = ctx.text
		end, {
			name = "one-story",
			once = true,
			gag = true,
			span = { to = "END$", max = 8 },
		})
	`); err != nil {
		t.Fatal(err)
	}

	if _, show := engine.OnOutput(text.NewLine("Story: first")); show {
		t.Fatal("the open once-span header should be gagged")
	}
	modified, show := engine.OnOutput(text.NewLine("Story: second END"))
	if !show || modified != "Story: second END" {
		t.Fatalf("the new header should remain visible, got %q show=%v", modified, show)
	}

	assertLua(t, engine, `
		assert(fired == 1, "fires: " .. fired)
		assert(got_text == "Story: first", "text: " .. tostring(got_text))
		assert(#rune.trigger.list() == 0, "once trigger should be removed")
	`)
}

func TestSpanNewHeaderHonorsActionRemoval(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.starts("Story:", function()
			fired = fired + 1
			rune.trigger.remove("story")
		end, {
			name = "story",
			gag = true,
			span = { to = "END$", max = 8 },
		})
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Story: first"))
	modified, show := engine.OnOutput(text.NewLine("Story: second END"))
	if !show || modified != "Story: second END" {
		t.Fatalf("the new header should remain visible after removal, got %q show=%v", modified, show)
	}

	assertLua(t, engine, `
		assert(fired == 1, "fires: " .. fired)
		assert(#rune.trigger.list() == 0, "removed trigger remained registered")
	`)
}

func TestSpanNewHeaderHonorsActionDisable(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.starts("Story:", function()
			fired = fired + 1
			rune.trigger.disable("story")
		end, {
			name = "story",
			gag = true,
			span = { to = "END$", max = 8 },
		})
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Story: first"))
	modified, show := engine.OnOutput(text.NewLine("Story: second END"))
	if !show || modified != "Story: second END" {
		t.Fatalf("the new header should remain visible after disable, got %q show=%v", modified, show)
	}

	assertLua(t, engine, `
		assert(fired == 1, "fires: " .. fired)
		local triggers = rune.trigger.list()
		assert(#triggers == 1, "disabled trigger should remain registered")
		assert(triggers[1].enabled == false, "trigger should be disabled")
	`)
}

func TestSpanNewHeaderHonorsActionReplacement(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		old_fired = 0
		new_fired = 0
		rune.trigger.starts("Story:", function()
			old_fired = old_fired + 1
			rune.trigger.starts("Story:", function()
				new_fired = new_fired + 1
			end, { name = "story", span = { to = "END$", max = 8 } })
		end, {
			name = "story",
			gag = true,
			span = { to = "END$", max = 8 },
		})
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Story: first"))
	modified, show := engine.OnOutput(text.NewLine("Story: second END"))
	if !show || modified != "Story: second END" {
		t.Fatalf("the replacement should start on the next line, got %q show=%v", modified, show)
	}
	assertLua(t, engine, `
		assert(old_fired == 1, "old fires: " .. old_fired)
		assert(new_fired == 0, "replacement fired in the registration pass")
		assert(#rune.trigger.list() == 1, "upsert should leave one trigger")
	`)

	engine.OnOutput(text.NewLine("Story: third END"))
	assertLua(t, engine, `assert(new_fired == 1, "replacement did not fire next pass")`)
}

func TestSpanActionReturnsIgnored(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	for _, ret := range []string{`false`, `"rewritten"`} {
		if err := engine.DoString("setup", `
			rune.trigger.clear()
			rune.trigger.starts("Notice:", function()
				return `+ret+`
			end, { span = { to = "END$", max = 8 } })
		`); err != nil {
			t.Fatal(err)
		}

		engine.OnOutput(text.NewLine("Notice: something"))
		modified, show := engine.OnOutput(text.NewLine("happened END"))
		if !show || modified != "happened END" {
			t.Errorf("return %s: terminator line should pass through, got %q show=%v",
				ret, modified, show)
		}
	}
}

func TestSpanInvalidToRaisesAtRegistration(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	err := engine.DoString("setup", `
		rune.trigger.contains("x", nil, { span = { to = "([bad" } })
	`)
	if err == nil || !strings.Contains(err.Error(), "([bad") {
		t.Errorf("expected registration error naming the pattern, got %v", err)
	}
}

func TestSpanDroppedWhenTriggerRemovedMidSpan(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		rune.trigger.starts("Story:", function()
			fired = fired + 1
		end, { name = "story", span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Story: once upon a time"))
	if err := engine.DoString("remove", `rune.trigger.remove("story")`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("the end END"))

	assertLua(t, engine, `assert(fired == 0, "removed trigger's span must not fire")`)
}

func TestSpanStringActionSendsOnCompletion(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		rune.trigger.regex("^(\\w+) invites you", "party accept %1",
			{ span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Soblak invites you to a party"))
	if got := host.DrainNetworkCalls(); len(got) != 0 {
		t.Fatalf("string action must wait for completion, sent %v", got)
	}
	engine.OnOutput(text.NewLine("say yes to accept END"))

	if got := host.DrainNetworkCalls(); len(got) != 1 || got[0] != "party accept Soblak" {
		t.Errorf("expected one substituted send, got %v", got)
	}
}

func TestSpanRawTerminator(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		raw_fired = 0
		clean_fired = 0
		rune.trigger.starts("AAA", function() raw_fired = raw_fired + 1 end,
			{ span = { to = "\\x1b\\[m$", raw = true, max = 3 } })
		rune.trigger.starts("BBB", function() clean_fired = clean_fired + 1 end,
			{ span = { to = "\\x1b\\[m$", max = 3 } })
	`); err != nil {
		t.Fatal(err)
	}

	// The ANSI reset is only visible on the raw line; the clean-mode
	// span never sees it and runs to its max instead.
	engine.OnOutput(text.NewLine("AAA header"))
	engine.OnOutput(text.NewLine("done\x1b[m"))
	assertLua(t, engine, `assert(raw_fired == 1, "raw terminator should complete the span")`)

	engine.OnOutput(text.NewLine("BBB header"))
	engine.OnOutput(text.NewLine("done\x1b[m"))
	assertLua(t, engine, `assert(clean_fired == 0, "clean matching must not see the reset")`)
	engine.OnOutput(text.NewLine("third line hits max"))
	assertLua(t, engine, `assert(clean_fired == 1, "max should flush the clean-mode span")`)
}

func TestPartialLineDoesNotChangeSpan(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		got_text = nil
		rune.trigger.starts("Story:", function(matches, ctx)
			fired = fired + 1
			got_text = ctx.text
		end, { span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Story: begins"))
	engine.OnPrompt(text.NewLine("partial"), false)
	engine.OnPrompt(text.NewLine("partial END"), false)
	assertLua(t, engine, `assert(fired == 0, "partial terminator fired the span")`)
	engine.OnOutput(text.NewLine("complete continuation END"))
	assertLua(t, engine, `
		assert(fired == 1, "complete terminator did not fire the span")
		assert(got_text == "Story: begins complete continuation END",
			"partial line changed span text: " .. tostring(got_text))
	`)
}

func TestSpanPreservedWhenToggledOffAndOnBetweenLines(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		fired = 0
		got_text = nil
		rune.trigger.starts("Story:", function(matches, ctx)
			fired = fired + 1
			got_text = ctx.text
		end, { name = "story", group = "lore", span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	engine.OnOutput(text.NewLine("Story: part one"))
	if err := engine.DoString("toggle trigger", `
		rune.trigger.disable("story")
		rune.trigger.enable("story")
	`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("part two"))
	if err := engine.DoString("toggle group", `
		rune.group.disable("lore")
		rune.group.enable("lore")
	`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("part three END"))

	assertLua(t, engine, `
		assert(fired == 1, "expected 1 span fire, got " .. fired)
		assert(got_text == "Story: part one part two part three END",
			"unexpected span text: " .. tostring(got_text))
	`)

	// Staying disabled across an output line still drops the in-progress span.
	engine.OnOutput(text.NewLine("Story: dropped"))
	if err := engine.DoString("disable", `rune.trigger.disable("story")`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("middle while disabled"))
	if err := engine.DoString("reenable", `rune.trigger.enable("story")`); err != nil {
		t.Fatal(err)
	}
	engine.OnOutput(text.NewLine("late END"))

	assertLua(t, engine, `assert(fired == 1, "disabled span should have been dropped, fired=" .. fired)`)
}
