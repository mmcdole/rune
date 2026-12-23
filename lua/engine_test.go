package lua

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/version"
)

func TestRegisteredDirectoriesSurviveInit(t *testing.T) {
	engine := NewEngine(NewMockHost())
	defer engine.Close()
	engine.RegisterDirectories(`config's "directory"`, `C:\state dir`)
	for range 2 {
		if err := engine.Init(); err != nil {
			t.Fatal(err)
		}
		assertLua(t, engine, `
			assert(rune.config_dir == [[config's "directory"]])
			assert(rune.state_dir == [[C:\state dir]])
			rune.config_dir, rune.state_dir = nil, "changed"
		`)
	}
}

// Every embedded core file is in coreOrder exactly once, and every listed
// file exists, so a new file cannot be silently skipped at boot.
func TestCoreOrderMatchesEmbeddedFiles(t *testing.T) {
	entries, err := coreFS.ReadDir("core")
	if err != nil {
		t.Fatal(err)
	}
	embedded := map[string]bool{}
	for _, e := range entries {
		embedded[strings.TrimSuffix(e.Name(), ".lua")] = true
	}
	seen := map[string]bool{}
	for _, name := range coreOrder {
		if seen[name] {
			t.Errorf("%s is listed twice in coreOrder", name)
		}
		seen[name] = true
		if !embedded[name] {
			t.Errorf("coreOrder lists %s.lua, which is not embedded", name)
		}
	}
	for name := range embedded {
		if !seen[name] {
			t.Errorf("core/%s.lua is embedded but missing from coreOrder", name)
		}
	}
}

// TestDoFileLoadsSiblingModuleSurvivesClobberedPackageAndRestoresPath verifies
// DoFile's script-loading invariants: a file can require a module beside it, a
// script that clobbers the package global cannot panic the process on the next
// file load, and a successful load leaves package.path exactly as it found it.
func TestDoFileLoadsSiblingModuleSurvivesClobberedPackageAndRestoresPath(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	dir := t.TempDir()
	module := filepath.Join(dir, "sibling.lua")
	if err := os.WriteFile(module, []byte(`return "file ran"`), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "loaded.lua")
	if err := os.WriteFile(script, []byte(`rune.send_raw(require("sibling"))`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Normal path: package.path is restored byte-identically.
	if err := engine.DoString("snap", `path_before = package.path`); err != nil {
		t.Fatal(err)
	}
	if err := engine.DoFile(script); err != nil {
		t.Fatalf("DoFile: %v", err)
	}
	if err := engine.DoString("check", `assert(package.path == path_before, "package.path not restored")`); err != nil {
		t.Error(err)
	}

	// Clobbered package global: the load still runs instead of panicking.
	if err := engine.DoString("sabotage", `package = 5`); err != nil {
		t.Fatal(err)
	}
	if err := engine.DoFile(script); err != nil {
		t.Fatalf("DoFile with clobbered package: %v", err)
	}
	if sent := host.DrainNetworkCalls(); len(sent) != 2 {
		t.Errorf("expected the file to run both times, sent %v", sent)
	}
}

// TestClobberedStateTableDoesNotPanic verifies a user script that
// overwrites rune._state cannot crash the client: UpdateState skips the
// push instead of panicking the process on an unchecked type assertion.
// State pushes ride connection, resize, and scroll events, so before
// the checked lookup this was a delayed hard crash from one bad script
// line.
func TestClobberedStateTableDoesNotPanic(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()

	for _, sabotage := range []string{
		"rune._state = 5",
		`rune._state = "text"`,
		"rune._state = nil",
	} {
		if err := engine.DoString("sabotage", sabotage); err != nil {
			t.Fatalf("%s: %v", sabotage, err)
		}
		engine.UpdateState(ClientState{Connected: true, Address: "mud.example.com:4000", Width: 80, Height: 24})
	}

	// The VM survives and everything else keeps working.
	if err := engine.DoString("after", `rune.send_raw("still alive")`); err != nil {
		t.Fatalf("VM unusable after clobbered-state update: %v", err)
	}
	if sent := host.DrainNetworkCalls(); len(sent) != 1 || sent[0] != "still alive" {
		t.Errorf("expected send after clobbered-state update, got %v", sent)
	}

	// Re-init (what /reload does) rebuilds the mirror and pushes land again.
	if err := engine.Init(); err != nil {
		t.Fatal(err)
	}
	engine.UpdateState(ClientState{Connected: true, Address: "mud.example.com:4000"})
	if err := engine.DoString("check", `
		assert(rune._state.connected == true, "state push lost after reload")
		assert(rune._state.address == "mud.example.com:4000")
	`); err != nil {
		t.Error(err)
	}
}

// TestVersionSingleSourced verifies rune.version comes from the Go
// version package (the same value TTYPE/MNES report).
func TestVersionSingleSourced(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("check",
		`assert(rune.version == "`+version.Number+`", "rune.version = " .. tostring(rune.version))`); err != nil {
		t.Error(err)
	}
}

// TestRegistryGrowsForLargeConcat verifies the VM can serialize large
// tables. This was a gopher-lua failure mode: table.concat pushed every
// element onto a fixed-size data stack, so tables past a few thousand
// entries (e.g. CBOR-encoding a mob database) failed even though
// building or decoding the same table worked. The test stays as a
// regression guard on the backend seam.
func TestRegistryGrowsForLargeConcat(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	err := engine.DoString("bigconcat", `
		local t = {}
		for i = 1, 20000 do t[i] = "chunk_" .. i end
		local blob = table.concat(t)
		assert(#blob > 0)
	`)
	if err != nil {
		t.Fatalf("large table.concat failed: %v", err)
	}
}

// TestRaisedErrorsCarrySinglePosition verifies host-raised errors
// (argument type errors, c.Errorf) carry exactly one script position
// prefix on the active backend — a doubled prefix means the backend
// stacked its own decoration on top of the seam's Where().
func TestRaisedErrorsCarrySinglePosition(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	err := engine.DoString("prefix.lua", "rune._send_raw({})")
	if err == nil {
		t.Fatal("expected an argument type error")
	}
	first := strings.SplitN(err.Error(), "\n", 2)[0]
	if !strings.Contains(first, "string expected, got table") {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := strings.Count(first, ":1: "); got != 1 {
		t.Errorf("want exactly one position prefix, got %d in %q", got, first)
	}
}

func TestDoFileTildePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("home", home)
	t.Chdir(t.TempDir())
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	for _, tc := range []struct{ path, file string }{
		{"~/script.lua", filepath.Join(home, "script.lua")},
		{"~user/script.lua", filepath.Join("~user", "script.lua")},
	} {
		t.Run(tc.path, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(tc.file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tc.file, []byte(`loaded_tilde_path = true`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := engine.DoString("reset", `loaded_tilde_path = false`); err != nil {
				t.Fatal(err)
			}
			if err := engine.DoFile(tc.path); err != nil {
				t.Fatal(err)
			}
			if err := engine.DoString("check", `assert(loaded_tilde_path)`); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestInputEchoHookStylesAndGags verifies the "input_echo" event: the core
// handler styles the echo, and a user handler returning false hides
// it entirely.
func TestInputEchoHookStylesAndGags(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	styled, show := engine.OnInputEcho("north")
	if !show {
		t.Fatal("default echo unexpectedly hidden")
	}
	if !strings.Contains(styled, "> north") {
		t.Errorf("expected core styling with '> ' prefix, got %q", styled)
	}

	gag := `rune.hooks.on("input_echo", function(text)
		if text == "secret" then return false end
	end, {priority = 1})`
	if err := engine.DoString("gag", gag); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if _, show := engine.OnInputEcho("secret"); show {
		t.Error("echo hook returning false should hide the echo")
	}
	if _, show := engine.OnInputEcho("hello"); !show {
		t.Error("non-matching input should still echo")
	}
}

func TestEchoVisualizesTerminalControlsBeforeHooksAndFallback(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()

	if err := engine.DoString("capture", `
		rune.hooks.on("input_echo", function(text)
			return "captured:" .. text
		end, {priority = 1})
	`); err != nil {
		t.Fatal(err)
	}

	styled, show := engine.OnInputEcho("safe\x1b]52;c;x\a\tend")
	if !show {
		t.Fatal("safe echo unexpectedly hidden")
	}
	seen := text.StripANSI(styled)
	if !strings.Contains(seen, "captured:safe␛]52") || !strings.Contains(seen, "␇") || !strings.ContainsRune(seen, '\t') {
		t.Fatalf("styled echo did not visualize controls: %q", seen)
	}

	if err := engine.DoString("break-hooks", `rune.hooks = nil`); err != nil {
		t.Fatal(err)
	}
	styled, show = engine.OnInputEcho("\x1b[2J\x00")
	if !show || !strings.Contains(text.StripANSI(styled), "␛[2J␀") {
		t.Fatalf("degraded echo is unsafe: %q (show=%v)", styled, show)
	}
}

// TestInputEchoRunsEchoPipeline verifies rune.input.echo prints a line the
// way a typed line is echoed: core styling, input_echo hooks that rewrite or hide,
// and control characters made visible. It takes a string and returns nothing.
func TestInputEchoRunsEchoPipeline(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	host.DrainPrintCalls()

	assertLua(t, engine, `assert(select("#", rune.input.echo("north")) == 0, "returns nothing")`)
	printed := host.DrainPrintCalls()
	if len(printed) != 1 || text.StripANSI(printed[0]) != "> north" {
		t.Fatalf("echo printed %q, want one styled \"> north\"", printed)
	}

	assertLua(t, engine, `
		rune.hooks.on("input_echo", function(t)
			if t == "secret" then return false end
			if t == "old" then return "new" end -- the core styles it after
		end, { name = "test-echo", priority = 1 })
		rune.input.echo("secret")
		rune.input.echo("old")
		rune.input.echo("a\27[2Jb")
	`)
	printed = host.DrainPrintCalls()
	if len(printed) != 2 {
		t.Fatalf("printed %q, want the hidden line gone and two lines left", printed)
	}
	if got := text.StripANSI(printed[0]); got != "> new" {
		t.Errorf("rewritten echo = %q, want \"> new\"", got)
	}
	if got := text.StripANSI(printed[1]); !strings.Contains(got, "a␛[2Jb") {
		t.Errorf("control characters not made visible: %q", got)
	}

	assertLua(t, engine, `assert(not pcall(rune.input.echo, nil), "a non-string must error")`)
}

func TestTimeReadsHostClock(t *testing.T) {
	engine, host, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `_G.start = rune.time(); assert(start == 1700000000, tostring(start))`)
	host.Advance(1500 * time.Millisecond)
	assertLua(t, engine, `assert(rune.time() - start == 1.5, tostring(rune.time() - start))`)
}

func TestNotificationForwardsAllArguments(t *testing.T) {
	engine, _, cleanup := setupTest(t)
	defer cleanup()
	assertLua(t, engine, `
		local function record(...)
			table.insert(seen, {n = select("#", ...), ...})
			return false
		end
		rune.hooks.on("probe", record)
		rune.hooks.on("probe", record)
	`)
	for _, profile := range []bool{false, true} {
		if profile {
			assertLua(t, engine, `rune.profile.start()`)
		}
		assertLua(t, engine, `seen = {}`)
		engine.notify("probe")
		engine.notify("probe", "first", nil, false, nil)
		assertLua(t, engine, `
			assert(#seen == 4)
			for i = 1, 2 do
				assert(seen[i].n == 0)
				local args = seen[i+2]
				assert(args.n == 4 and args[1] == "first" and args[2] == nil)
				assert(args[3] == false and args[4] == nil)
			end
		`)
	}
}
