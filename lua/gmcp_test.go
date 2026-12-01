package lua

// GMCP policy tests (gmcp.lua): dispatch, decoding, handshake,
// quarantine, and the send bridge, driven against MockHost. The e2e
// wiring proof lives in test/e2e/scenarios/gmcp.json.

import (
	"strings"
	"testing"

	"github.com/mmcdole/rune/version"
)

func TestEscapeRawJSONControlsInStrings(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "valid JSON is unchanged",
			in:   `{"msg":"hello","n":1}`,
			want: `{"msg":"hello","n":1}`,
		},
		{
			name: "ANSI escapes inside a string are encoded",
			in:   `{"msg":"` + "\x1b" + `[1;32mhello` + "\x1b" + `[0m"}`,
			want: `{"msg":"\u001b[1;32mhello\u001b[0m"}`,
		},
		{
			name: "all raw string controls are encoded",
			in:   "{\"msg\":\"a\x00b\nc\td\"}",
			want: `{"msg":"a\u0000b\u000ac\u0009d"}`,
		},
		{
			name: "JSON whitespace outside strings is unchanged",
			in:   "{\n\t\"msg\": \"hello\"\r}",
			want: "{\n\t\"msg\": \"hello\"\r}",
		},
		{
			name: "escaped quotes do not end the string",
			in:   "{\"msg\":\"quoted \\\"word\\\" \x1b[0m\"}",
			want: `{"msg":"quoted \"word\" \u001b[0m"}`,
		},
		{
			name: "existing JSON escapes are unchanged",
			in:   `{"msg":"\u001b[0m"}`,
			want: `{"msg":"\u001b[0m"}`,
		},
		{
			name: "control outside a string remains invalid",
			in:   "{\"msg\":\"hello\"}\x1b",
			want: "{\"msg\":\"hello\"}\x1b",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := escapeRawJSONControlsInStrings(tt.in); got != tt.want {
				t.Errorf("escapeRawJSONControlsInStrings(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestGMCPDispatchDecodesAndMatchesCaseInsensitively verifies GMCP
// handlers receive the decoded JSON value and that package matching
// is case-insensitive per the spec.
func TestGMCPDispatchDecodesAndMatchesCaseInsensitively(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		gmcp_seen = {}
		rune.gmcp.on("Char.Vitals", function(data, package)
			table.insert(gmcp_seen, { data = data, package = package })
		end)
	`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatal(err)
	}

	engine.OnGMCP("Char.Vitals", `{"hp":100,"maxhp":200,"buffs":["haste","shield"]}`)
	engine.OnGMCP("char.vitals", `{"hp":50}`) // different case, same handler
	engine.OnGMCP("Room.Info", `{"num":1}`)   // no handler: must not error

	check := `
		assert(#gmcp_seen == 2, "expected 2 dispatches, got " .. #gmcp_seen)
		assert(gmcp_seen[1].data.hp == 100)
		assert(gmcp_seen[1].data.maxhp == 200)
		assert(gmcp_seen[1].data.buffs[2] == "shield")
		assert(gmcp_seen[1].package == "Char.Vitals")
		assert(gmcp_seen[2].data.hp == 50)
		assert(gmcp_seen[2].package == "char.vitals")
	`
	if err := engine.DoString("check", check); err != nil {
		t.Fatalf("GMCP dispatch check failed: %v", err)
	}
}

// TestGMCPCatchAllHook verifies the generic "gmcp" hook sees every
// message, including ones with no body (data == nil).
func TestGMCPCatchAllHook(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		gmcp_all = {}
		rune.hooks.on("gmcp", function(package, data, raw)
			table.insert(gmcp_all, { package = package, data = data, raw = raw })
		end)
	`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatal(err)
	}

	engine.OnGMCP("Core.Ping", "")
	engine.OnGMCP("Comm.Channel", `{"chan":"gossip"}`)

	check := `
		assert(#gmcp_all == 2)
		assert(gmcp_all[1].package == "Core.Ping" and gmcp_all[1].data == nil)
		-- raw must survive a nil data in the middle of the arg list
		assert(gmcp_all[1].raw == "", "raw truncated after nil data")
		assert(gmcp_all[2].data.chan == "gossip")
		assert(gmcp_all[2].raw == '{"chan":"gossip"}')
	`
	if err := engine.DoString("check", check); err != nil {
		t.Fatalf("catch-all hook check failed: %v", err)
	}
}

// TestGMCPMalformedJSONDroppedAndReported verifies a broken server
// message is reported through the error path and never reaches
// handlers - and that the VM keeps working.
func TestGMCPMalformedJSONDroppedAndReported(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		gmcp_count = 0
		rune.gmcp.on("Char.Vitals", function() gmcp_count = gmcp_count + 1 end)
	`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatal(err)
	}

	engine.OnGMCP("Char.Vitals", `{not json`)

	printed := strings.Join(host.DrainPrintCalls(), "\n")
	if !strings.Contains(printed, "malformed JSON") {
		t.Errorf("expected malformed JSON report, got: %s", printed)
	}
	if err := engine.DoString("check", `assert(gmcp_count == 0, "handler ran on bad JSON")`); err != nil {
		t.Error(err)
	}

	// Valid message afterwards still dispatches
	engine.OnGMCP("Char.Vitals", `{"hp":1}`)
	if err := engine.DoString("check2", `assert(gmcp_count == 1)`); err != nil {
		t.Error(err)
	}
}

// TestGMCPNestingBoundedWhileDecoding verifies server-controlled nesting
// is rejected by the decoder itself. Checking depth only after a full
// recursive decode let a ~10 MB message overflow the goroutine stack.
func TestGMCPNestingBoundedWhileDecoding(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("setup", `
		gmcp_count = 0
		rune.gmcp.on("Test.Deep", function() gmcp_count = gmcp_count + 1 end)
	`); err != nil {
		t.Fatal(err)
	}

	nested := func(depth int) string {
		return strings.Repeat("[", depth) + strings.Repeat("]", depth)
	}

	engine.OnGMCP("Test.Deep", nested(jsonMaxDepth))
	engine.OnGMCP("Test.Deep", nested(jsonMaxDepth+1))
	engine.OnGMCP("Test.Deep", nested(5_000_000))

	printed := strings.Join(host.DrainPrintCalls(), "\n")
	if got := strings.Count(printed, "container levels"); got != 2 {
		t.Errorf("expected 2 depth reports, got %d: %s", got, printed)
	}
	if err := engine.DoString("check", `assert(gmcp_count == 1, "gmcp_count = " .. gmcp_count)`); err != nil {
		t.Error(err)
	}
}

// TestGMCPHandshakeAndSubscriptions verifies the gmcp_enabled hook
// sends Core.Hello (with the real version) and Core.Supports.Set, and
// that subscribing while enabled re-sends the full set.
func TestGMCPHandshakeAndSubscriptions(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("subscribe", `rune.gmcp.subscribe("Char")`); err != nil {
		t.Fatal(err)
	}

	// Go fires gmcp_enabled only after the option is active on the
	// connection; mirror that ordering.
	host.GMCPNegotiated = true
	engine.NotifyGMCPEnabled()

	if len(host.GMCPSends) < 2 {
		t.Fatalf("expected Core.Hello + Core.Supports.Set, got %v", host.GMCPSends)
	}
	hello := host.GMCPSends[0]
	if hello.Package != "Core.Hello" ||
		!strings.Contains(hello.Data, `"client":"Rune"`) ||
		!strings.Contains(hello.Data, `"version":"`+version.Number+`"`) {
		t.Errorf("Core.Hello = %+v", hello)
	}
	supports := host.GMCPSends[1]
	if supports.Package != "Core.Supports.Set" || supports.Data != `["Char 1"]` {
		t.Errorf("Core.Supports.Set = %+v", supports)
	}

	// Subscribing while enabled re-sends the whole set
	host.GMCPSends = nil
	if err := engine.DoString("subscribe2", `rune.gmcp.subscribe("Room", 2)`); err != nil {
		t.Fatal(err)
	}
	if len(host.GMCPSends) != 1 || host.GMCPSends[0].Data != `["Char 1","Room 2"]` {
		t.Errorf("re-sent supports = %v", host.GMCPSends)
	}

	// is_enabled mirrors the connection: false once GMCP is down
	host.GMCPNegotiated = false
	if err := engine.DoString("check", `assert(rune.gmcp.is_enabled() == false)`); err != nil {
		t.Error(err)
	}
}

// TestGMCPStateQueriedNotCached verifies negotiation state is read
// live from the host rather than cached in the VM. A fresh Lua state
// on a connection where GMCP is already up - exactly the situation
// after /reload - must report enabled and send subscription changes
// immediately, even though it never saw the gmcp_enabled edge.
func TestGMCPStateQueriedNotCached(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	host.GMCPNegotiated = true

	if err := engine.DoString("check", `assert(rune.gmcp.is_enabled() == true,
		"is_enabled must reflect the connection, not a VM-lifetime cache")`); err != nil {
		t.Error(err)
	}

	if err := engine.DoString("subscribe", `rune.gmcp.subscribe("Room")`); err != nil {
		t.Fatal(err)
	}
	if len(host.GMCPSends) != 1 ||
		host.GMCPSends[0].Package != "Core.Supports.Set" ||
		host.GMCPSends[0].Data != `["Room 1"]` {
		t.Errorf("subscribe on an active connection must send supports immediately, got %v", host.GMCPSends)
	}

	// While GMCP is down, subscriptions accumulate silently for the
	// next handshake.
	host.GMCPNegotiated = false
	host.GMCPSends = nil
	if err := engine.DoString("subscribe2", `rune.gmcp.subscribe("Char")`); err != nil {
		t.Fatal(err)
	}
	if len(host.GMCPSends) != 0 {
		t.Errorf("subscribe while inactive must not send, got %v", host.GMCPSends)
	}
}

// TestGMCPFailingHandlerQuarantined verifies a throwing GMCP handler
// is disabled after repeated failures instead of erroring forever.
func TestGMCPFailingHandlerQuarantined(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	setup := `
		ok_count = 0
		rune.gmcp.on("Char.Vitals", function() error("boom") end, { name = "bad" })
		rune.gmcp.on("Char.Vitals", function() ok_count = ok_count + 1 end, { name = "good" })
	`
	if err := engine.DoString("setup", setup); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 4; i++ {
		engine.OnGMCP("Char.Vitals", `{}`)
	}

	printed := strings.Join(host.DrainPrintCalls(), "\n")
	if !strings.Contains(printed, "disabled after 3 consecutive errors") {
		t.Errorf("expected quarantine notice, got:\n%s", printed)
	}
	// The healthy handler ran every time despite its broken sibling
	if err := engine.DoString("check", `assert(ok_count == 4, "good handler starved: " .. ok_count)`); err != nil {
		t.Error(err)
	}
}

// TestGMCPSendEncodesLuaValues verifies rune.gmcp.send round-trips a
// Lua table through the JSON bridge, and failures echo instead of raise.
func TestGMCPSendEncodesLuaValues(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("send", `rune.gmcp.send("Char.Login", { name = "drake" })`); err != nil {
		t.Fatal(err)
	}
	if len(host.GMCPSends) != 1 || host.GMCPSends[0].Package != "Char.Login" ||
		host.GMCPSends[0].Data != `{"name":"drake"}` {
		t.Errorf("sends = %v", host.GMCPSends)
	}

	host.GMCPErr = errNotConnected
	if err := engine.DoString("sendfail", `
		local ok, err = rune.gmcp.send("Core.Ping")
		assert(ok == nil and err ~= nil)
	`); err != nil {
		t.Fatalf("send failure raised instead of returning: %v", err)
	}
	if printed := strings.Join(host.DrainPrintCalls(), "\n"); !strings.Contains(printed, "not connected") {
		t.Errorf("expected send failure echoed, got: %s", printed)
	}
}

// FuzzGMCPDecode drives the GMCP JSON path (control-byte repair, then the
// bounded decoder) with arbitrary payloads. It must never panic, and a
// payload that decodes must still decode after repair is applied again.
//
//	go test ./lua -run '^$' -fuzz FuzzGMCPDecode -fuzztime 2m
func FuzzGMCPDecode(f *testing.F) {
	for _, s := range []string{
		`{"hp":120,"maxhp":150,"sp":80,"maxsp":100}`,
		`{"chan":"chat","msg":"` + "\x1b[35m[chat]\x1b[0m hi" + `"}`,
		`{"num":1,"exits":{"n":2,"s":3},"name":"The Mead Hall"}`,
		`[1,2,[3,[4,[5]]]]`, `"é😀"`, `{"a":`, `1e999`, `{"a":"\`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		repaired := escapeRawJSONControlsInStrings(raw)
		if _, err := decodeJSON(repaired, boundedJSON); err != nil {
			return
		}
		if _, err := decodeJSON(escapeRawJSONControlsInStrings(repaired), boundedJSON); err != nil {
			t.Fatalf("repair is not stable: %q -> %q: %v", raw, repaired, err)
		}
	})
}
