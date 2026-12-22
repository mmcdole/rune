package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/ui"
)

// TestBootDoesNotReportLuaReentryErrors exercises the complete startup path.
// Core presentation callbacks synchronously query binds and bars, so boot must
// reuse the callback's active Lua execution rather than reentering the
// already-running State. User configuration uses a separate one-way callback.
func TestBootDoesNotReportLuaReentryErrors(t *testing.T) {
	_, _, uiMock := bootTestSession(t, Config{ConfigDir: t.TempDir()})

	for _, printed := range uiMock.drainPrinted() {
		if strings.Contains(printed, "state is executing") {
			t.Fatalf("boot reported Lua reentry error: %q", printed)
		}
	}
}

// assertSessionUsable checks that core policy and presentation state were
// installed even when a user script failed.
func assertSessionUsable(t *testing.T, s *Session, net *mockNetwork, uiMock *mockUI) {
	t.Helper()

	if binds := uiMock.pushedBinds(); len(binds) == 0 {
		t.Error("binds never pushed to the UI - key routing is broken")
	}

	net.connected = true
	userInput(s, "north")
	if sent := net.drainSent(); len(sent) != 1 || sent[0] != "north" {
		t.Errorf("input pipeline broken after script error: sent %v", sent)
	}

	userInput(s, "/help")
	if printed := uiMock.drainPrinted(); !contains(printed, "/connect") {
		t.Error("slash commands broken after script error")
	}
}

// TestBrokenInitLuaStillBootsFully verifies that a syntax error in init.lua is
// reported without preventing core policy from loading.
func TestBrokenInitLuaStillBootsFully(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "init.lua"),
		[]byte("this is not lua ((("), 0o644); err != nil {
		t.Fatal(err)
	}

	s, net, uiMock := bootTestSession(t, Config{ConfigDir: dir})

	if printed := uiMock.drainPrinted(); !contains(printed, "[Script Error] init.lua") {
		t.Errorf("script failure not reported, got %v", printed)
	}
	assertSessionUsable(t, s, net, uiMock)
}

// TestReloadWithBrokenScriptKeepsClientAlive verifies that /reload reports an
// init.lua error while leaving the rebuilt Session usable.
func TestReloadWithBrokenScriptKeepsClientAlive(t *testing.T) {
	s, net, uiMock := newTestSession(t)

	if err := os.WriteFile(filepath.Join(s.config.ConfigDir, "init.lua"),
		[]byte("syntax error here ((("), 0o644); err != nil {
		t.Fatal(err)
	}
	reloadNow(s)

	printed := uiMock.drainPrinted()
	if !contains(printed, "[Script Error] init.lua") {
		t.Errorf("reload failure not reported, got %v", printed)
	}
	if !contains(printed, "Scripts reloaded") {
		t.Errorf("reload did not complete, got %v", printed)
	}
	assertSessionUsable(t, s, net, uiMock)
}

// --- CLI connect target ---

// TestCLITargetConnectsOnStartup verifies "rune host port" dials on
// first boot, with the scheme-preserving address form.
func TestCLITargetConnectsOnStartup(t *testing.T) {
	s, net, uiMock := bootTestSession(t, Config{
		ConfigDir:     t.TempDir(),
		ConnectTarget: "mud.example.com 4000",
	})
	awaitInbound(t, s)

	if dialed := net.dialed(); len(dialed) != 1 || dialed[0] != "mud.example.com:4000" {
		t.Fatalf("dialed %v, want [mud.example.com:4000]", dialed)
	}
	if printed := uiMock.drainPrinted(); !contains(printed, "Connected to") {
		t.Errorf("expected connected notice, got %v", printed)
	}
}

// TestCLITargetResolvesWorldNames verifies a bare world name on the
// CLI resolves through the saved worlds, like /connect does. They start in
// store.json, where older versions kept them.
func TestCLITargetResolvesWorldNames(t *testing.T) {
	dir := t.TempDir()
	store := `{"worlds": {"arctic": {"address": "tls://mud.arcticmud.org:2701"}}}`
	if err := os.WriteFile(filepath.Join(dir, "store.json"), []byte(store), 0o644); err != nil {
		t.Fatal(err)
	}

	s, net, _ := bootTestSession(t, Config{ConfigDir: dir, ConnectTarget: "arctic"})
	awaitInbound(t, s)

	if dialed := net.dialed(); len(dialed) != 1 || dialed[0] != "tls://mud.arcticmud.org:2701" {
		t.Fatalf("dialed %v, want the saved world address", dialed)
	}
}

// TestCLITargetNotRepeatedOnReload verifies the target is consumed by
// the first boot: /reload must not redial.
func TestCLITargetNotRepeatedOnReload(t *testing.T) {
	s, net, _ := bootTestSession(t, Config{
		ConfigDir:     t.TempDir(),
		ConnectTarget: "mud.example.com:4000",
	})
	awaitInbound(t, s)

	reloadNow(s)

	if dialed := net.dialed(); len(dialed) != 1 {
		t.Fatalf("reload redialed: %v", dialed)
	}
}

// TestCLITargetUnknownWorldReportsCleanly verifies a typo'd target
// produces the /connect usage error, not a crash or a script error.
func TestCLITargetUnknownWorldReportsCleanly(t *testing.T) {
	_, net, uiMock := bootTestSession(t, Config{
		ConfigDir:     t.TempDir(),
		ConnectTarget: "no-such-world",
	})

	if dialed := net.dialed(); len(dialed) != 0 {
		t.Fatalf("unexpected dial: %v", dialed)
	}
	if printed := uiMock.drainPrinted(); !contains(printed, "[Usage]") {
		t.Errorf("expected usage guidance, got %v", printed)
	}
}

// --- Reload ---

// Reload must be deferred until the current event finishes - it tears down
// the VM that is executing the /reload command - and must leave a working
// scripting environment behind.
func TestReloadIsDeferredAndRebuildsVM(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("setup", `rune.alias.exact("n", "north")`); err != nil {
		t.Fatal(err)
	}

	if err := s.engine.DoString("request reload", `rune.reload()`); err != nil {
		t.Fatal(err)
	}

	// Reload is pending, not executed inline.
	if !s.reloadPending {
		t.Fatal("reload did not mark itself pending")
	}
	s.applyPendingReload()

	if printed := uiMock.drainPrinted(); !contains(printed, "Scripts reloaded") {
		t.Errorf("expected reload completion notice, got %v", printed)
	}

	// The old VM's registrations are gone; the new VM works
	userInput(s, "n")
	if sent := net.drainSent(); len(sent) != 1 || sent[0] != "n" {
		t.Errorf("expected alias gone after reload, got %v", sent)
	}
	if err := s.engine.DoString("check", `assert(rune.hooks ~= nil)`); err != nil {
		t.Errorf("scripting broken after reload: %v", err)
	}
}

func TestReloadRestoresDimensionsWithoutSyntheticResize(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.handleUIEvent(ui.WindowSizeChangedMsg{Width: 100, Height: 30})

	initLua := `
		width_at_load = rune.state.width
		height_at_load = rune.state.height
		resize_fired = false
		rune.hooks.on("window_size_changed", function() resize_fired = true end)
	`
	initPath := filepath.Join(s.config.ConfigDir, "init.lua")
	if err := os.WriteFile(initPath, []byte(initLua), 0o644); err != nil {
		t.Fatal(err)
	}

	reloadNow(s)

	assertSessionLua(t, s.engine, `
		assert(width_at_load == 100 and height_at_load == 30,
			"init.lua must see the restored size, got " ..
			tostring(width_at_load) .. "x" .. tostring(height_at_load))
		assert(rune.state.width == 100 and rune.state.height == 30)
		assert(resize_fired == false, "reload must not fire a synthetic resize")
	`)
}

func TestReloadRequestsInOneEventRebuildOnce(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	if err := s.engine.DoString("setup", `
		local count, value = 0, "before"
		rune.hooks.on("reloading", function()
			count = count + 1
			rune.session.set("reloading_count", tostring(count))
			rune.session.set("value", value)
			rune.reload() -- joins the reload in progress
		end)
		rune.reload()
		rune.reload()
		value = "after"
	`); err != nil {
		t.Fatal(err)
	}
	uiMock.drainPrinted()
	s.applyPendingReload()
	s.applyPendingReload()
	printed := uiMock.drainPrinted()
	reloaded := 0
	for _, line := range printed {
		if strings.Contains(line, "Scripts reloaded") {
			reloaded++
		}
	}
	if reloaded != 1 {
		t.Fatalf("rebuilt %d times, want once: %v", reloaded, printed)
	}
	assertSessionLua(t, s.engine, `
		assert(rune.session.get("reloading_count") == "1", "reloading fired more than once")
		assert(rune.session.get("value") == "after", "reloading ran before the requesting event finished")
	`)
}

func TestFirstSuccessfulReloadCompletesStartupOnce(t *testing.T) {
	net := newMockNetwork()
	display := newMockUI()
	s := New(net, display, Config{ConfigDir: t.TempDir(), ConnectTarget: "mud.example.com:4000"})
	startTestSession(t, s)

	// Expire the first core script's execution budget before it can run.
	timeout := s.engine.CallTimeout
	s.engine.CallTimeout = -time.Second
	s.startup()
	if s.started || !strings.Contains(joinedPrinted(display), "[System] Boot Error:") {
		t.Fatal("expected core load failure to be reported")
	}
	if got := net.dialed(); len(got) != 0 {
		t.Fatalf("dialed before recovery: %v", got)
	}
	s.engine.CallTimeout = timeout
	reloadNow(s)
	awaitInbound(t, s)
	reloadNow(s)
	s.workers.Wait()
	if got := net.dialed(); !slices.Equal(got, []string{"mud.example.com:4000"}) {
		t.Fatalf("dialed after recovery: %v", got)
	}
}
