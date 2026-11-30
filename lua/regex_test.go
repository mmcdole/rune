package lua

import (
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
