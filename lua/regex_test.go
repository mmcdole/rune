package lua

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestInvalidRegexFailsAtRegistration verifies that a bad pattern is a
// loud error at trigger/alias creation, not a trigger that never fires.
func TestInvalidRegexFailsAtRegistration(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	err := engine.DoString("setup", `rune.trigger.regex("(unclosed", "look")`)
	if err == nil || !strings.Contains(err.Error(), "rune.trigger.regex: invalid pattern") {
		t.Errorf("expected registration error for bad trigger pattern, got: %v", err)
	}

	err = engine.DoString("setup2", `rune.alias.regex("(unclosed", "look")`)
	if err == nil || !strings.Contains(err.Error(), "rune.alias.regex: invalid pattern") {
		t.Errorf("expected registration error for bad alias pattern, got: %v", err)
	}
}

// TestCompiledRegexObject pins the documented compiled-object contract:
// re:match returns the full match at index 1 plus captures, or nil on
// no match. The identity assertion proves method lookup resolves to a
// shared function rather than manufacturing a fresh closure per call.
func TestCompiledRegexObject(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("regex_object", `
		local re = assert(rune.regex.compile("(\\w+) says (\\w+)"))

		local m = re:match("Bob says hi")
		assert(m[1] == "Bob says hi" and m[2] == "Bob" and m[3] == "hi",
			"match: " .. table.concat(m, ","))
		assert(re:match("nothing here") == nil, "non-match must be nil")
		assert(re:pattern() == "(\\w+) says (\\w+)", "pattern: " .. re:pattern())

		assert(re.match == re.match, "method lookup must return a shared function")

		local ok, err = rune.regex.compile("(unclosed")
		assert(ok == nil and err ~= nil, "bad pattern must return nil, err")
	`); err != nil {
		t.Fatal(err)
	}
}

func TestRegexMatchReturnsCapturesAndReportsInvalidPatternsOnce(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("match", `
		local caps = rune.regex.match("^You hit (\\w+) for (\\d+)", "You hit troll for 12")
		assert(#caps == 2 and caps[1] == "troll" and caps[2] == "12", "captures")
		local none = rune.regex.match("^You hit", "You hit troll")
		assert(type(none) == "table" and #none == 0, "a match without groups returns {}")
		assert(rune.regex.match("^You miss", "You hit troll") == nil, "no match returns nil")
		assert(rune.regex.validate("(") == nil, "validate rejects a bad pattern")
		for _ = 1, 3 do
			assert(rune.regex.match("(", "text") == nil)
		end
	`); err != nil {
		t.Fatal(err)
	}
	reports := 0
	for _, p := range host.DrainPrintCalls() {
		if strings.Contains(p, "invalid pattern '('") {
			reports++
		}
	}
	if reports != 1 {
		t.Fatalf("invalid pattern reported %d times, want once", reports)
	}
}

func TestMatcherMatch(t *testing.T) {
	m := matcher{
		{mode: matchExact, literal: "You are hungry."},
		{mode: matchStarts, literal: "You hit"},
		{mode: matchContains, literal: "troll"},
		{mode: matchRegex, re: regexp.MustCompile(`^You (\w+) the (\w+)(?: hard)?(!)?`)},
		{mode: matchContains, literal: "\x1b[31m", raw: true},
		{mode: matchContains, literal: "\x1b[31m"},
	}
	const clean = "You hit the troll."
	const raw = "\x1b[31mYou hit the troll.\x1b[0m"

	tests := []struct {
		name     string
		from     int
		wantPos  []int
		wantCaps [][]string
	}{
		{
			name:    "every mode, clean or raw per pattern",
			from:    1,
			wantPos: []int{2, 3, 4, 5},
			// An optional group that does not participate captures "".
			wantCaps: [][]string{nil, nil, {"hit", "troll", ""}, nil},
		},
		{
			name:     "from skips earlier positions",
			from:     4,
			wantPos:  []int{4, 5},
			wantCaps: [][]string{{"hit", "troll", ""}, nil},
		},
		{
			name:     "from below 1 starts at the first pattern",
			from:     0,
			wantPos:  []int{2, 3, 4, 5},
			wantCaps: [][]string{nil, nil, {"hit", "troll", ""}, nil},
		},
		{name: "from past the end matches nothing", from: 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pos, caps := m.match(clean, raw, tt.from)
			if !slices.Equal(pos, tt.wantPos) {
				t.Fatalf("positions = %v, want %v", pos, tt.wantPos)
			}
			if !slices.EqualFunc(caps, tt.wantCaps, slices.Equal[[]string]) {
				t.Fatalf("captures = %q, want %q", caps, tt.wantCaps)
			}
		})
	}
}

func TestMatcherNoMatchReturnsNil(t *testing.T) {
	m := matcher{
		{mode: matchExact, literal: "You are hungry."},
		{mode: matchRegex, re: regexp.MustCompile(`^(\w+) tells you: (.+)$`)},
	}
	if pos, caps := m.match("The sun rises in the east.", "", 1); pos != nil || caps != nil {
		t.Fatalf("got %v %q, want nil results", pos, caps)
	}
}

func TestMatcherSkipsInactivePatterns(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	assertLua(t, engine, `
		local m = rune._regex.matcher({
			{ mode = "contains", pattern = "troll" },
			{ mode = "regex", pattern = "^You (\\w+)" },
			{ mode = "starts", pattern = "You" },
		})
		local line = "You hit the troll."
		local pos, caps = m:match(line, line, 1)
		assert(#pos == 3, "all active: " .. #pos)

		m:set_active({ true, false, true })
		pos, caps = m:match(line, line, 1)
		assert(#pos == 2 and pos[1] == 1 and pos[2] == 3, "inactive skipped")
		assert(#caps[1] == 0 and #caps[2] == 0, "captures stay parallel")

		m:set_active({ false, false, false })
		assert(m:match(line, line, 1) == nil, "none active: no results")

		m:set_active({ true, true, true })
		pos = m:match(line, line, 1)
		assert(#pos == 3, "reactivated: " .. #pos)

		assert(not pcall(m.set_active, m, { true }), "wrong length raises")
	`)
}

func TestMatcherSpecErrorsRaise(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	for _, specs := range []string{
		`{ { mode = "glob", pattern = "x" } }`,
		`{ { mode = "regex", pattern = "(" } }`,
		`{ "not a table" }`,
	} {
		if err := engine.DoString("spec.lua", "rune._regex.matcher("+specs+")"); err == nil {
			t.Errorf("rune._regex.matcher(%s) did not raise", specs)
		}
	}
}

func TestMatcherSharesCompiledRegexps(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("share.lua", `
		rune._regex.compile("^You (\\w+)")
		rune._regex.matcher({ { mode = "regex", pattern = "^You (\\w+)" } })
	`); err != nil {
		t.Fatal(err)
	}
	if n := len(engine.regexps); n != 1 {
		t.Fatalf("cache holds %d regexps, want 1 shared entry", n)
	}
}
