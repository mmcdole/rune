package session

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/ui"
)

// --- Boot and user script recovery ---

// bootSessionInDir builds and boots a session against a caller-owned
// config dir without failing the test on boot errors - these tests
// exist precisely to exercise boot with broken user scripts.
func bootSessionInDir(t *testing.T, dir string) (*Session, *mockNetwork, *mockUI) {
	t.Helper()

	net := newMockNetwork()
	uiMock := newMockUI()
	s := New(net, uiMock, Config{
		ConfigDir: dir,
	})
	if err := s.startup(); err != nil {
		t.Fatalf("boot must not fail on user-script errors: %v", err)
	}
	cleanupTestSession(t, s)
	return s, net, uiMock
}

// TestBootDoesNotReportLuaReentryErrors exercises the complete startup path.
// Core presentation callbacks synchronously query binds and bars, so boot must
// reuse the callback's active Lua execution rather than reentering the
// already-running State. User configuration uses a separate one-way callback.
func TestBootDoesNotReportLuaReentryErrors(t *testing.T) {
	_, _, uiMock := bootSessionInDir(t, t.TempDir())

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

	s, net, uiMock := bootSessionInDir(t, dir)

	if printed := uiMock.drainPrinted(); !contains(printed, "[Script Error] init.lua") {
		t.Errorf("script failure not reported, got %v", printed)
	}
	assertSessionUsable(t, s, net, uiMock)
}

// TestReloadWithBrokenScriptKeepsClientAlive verifies that /reload reports an
// init.lua error while leaving the rebuilt Session usable.
func TestReloadWithBrokenScriptKeepsClientAlive(t *testing.T) {
	dir := t.TempDir()
	s, net, uiMock := bootSessionInDir(t, dir)
	uiMock.drainPrinted()

	if err := os.WriteFile(filepath.Join(dir, "init.lua"),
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

// bootWithTarget builds and boots a session with a CLI connect target.
func bootWithTarget(t *testing.T, dir, target string) (*Session, *mockNetwork, *mockUI) {
	t.Helper()

	net := newMockNetwork()
	uiMock := newMockUI()
	s := New(net, uiMock, Config{
		ConfigDir:     dir,
		ConnectTarget: target,
	})
	if err := s.startup(); err != nil {
		t.Fatalf("boot failed: %v", err)
	}
	cleanupTestSession(t, s)
	return s, net, uiMock
}

// TestCLITargetConnectsOnStartup verifies "rune host port" dials on
// first boot, with the scheme-preserving address form.
func TestCLITargetConnectsOnStartup(t *testing.T) {
	s, net, uiMock := bootWithTarget(t, t.TempDir(), "mud.example.com 4000")
	awaitInternalEvent(t, s)

	if dialed := net.dialed(); len(dialed) != 1 || dialed[0] != "mud.example.com:4000" {
		t.Fatalf("dialed %v, want [mud.example.com:4000]", dialed)
	}
	if printed := uiMock.drainPrinted(); !contains(printed, "Connected to") {
		t.Errorf("expected connected notice, got %v", printed)
	}
}

// TestCLITargetResolvesWorldNames verifies a bare world name on the
// CLI resolves through the saved-worlds store, like /connect does.
func TestCLITargetResolvesWorldNames(t *testing.T) {
	dir := t.TempDir()
	store := `{"worlds": {"arctic": {"address": "tls://mud.arcticmud.org:2701"}}}`
	if err := os.WriteFile(filepath.Join(dir, "store.json"), []byte(store), 0o644); err != nil {
		t.Fatal(err)
	}

	s, net, _ := bootWithTarget(t, dir, "arctic")
	awaitInternalEvent(t, s)

	if dialed := net.dialed(); len(dialed) != 1 || dialed[0] != "tls://mud.arcticmud.org:2701" {
		t.Fatalf("dialed %v, want the saved world address", dialed)
	}
}

// TestCLITargetNotRepeatedOnReload verifies the target is consumed by
// the first boot: /reload must not redial.
func TestCLITargetNotRepeatedOnReload(t *testing.T) {
	s, net, _ := bootWithTarget(t, t.TempDir(), "mud.example.com:4000")
	awaitInternalEvent(t, s)

	reloadNow(s)

	if dialed := net.dialed(); len(dialed) != 1 {
		t.Fatalf("reload redialed: %v", dialed)
	}
}

// TestCLITargetUnknownWorldReportsCleanly verifies a typo'd target
// produces the /connect usage error, not a crash or a script error.
func TestCLITargetUnknownWorldReportsCleanly(t *testing.T) {
	_, net, uiMock := bootWithTarget(t, t.TempDir(), "no-such-world")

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
		reloading_count = 0
		rune.hooks.on("reloading", function() reloading_count = reloading_count + 1 end)
		rune.reload()
		rune.reload()
		assert(reloading_count == 1, "reloading fired " .. reloading_count .. " times")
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
}

// --- Event loop and internal events ---

// TestEventLoopHandlesPendingUIEventsBeforeInbound: during a server flood
// the inbound lane is always ready. A submitted command must not wait behind
// queued output batches, so a UI event pending alongside them is handled
// first. A fair select would pick the inbound lane first half the time;
// repeated rounds make that ordering fail reliably.
func TestEventLoopHandlesPendingUIEventsBeforeInbound(t *testing.T) {
	for round := range 10 {
		s, net, uiMock := newTestSession(t)
		parser := network.NewParser()
		for _, line := range []string{"one", "two", "three", "END"} {
			net.inbound <- network.Inbound{
				Kind:         network.InboundBatch,
				ConnectionID: s.connectionID,
				Batch:        parser.Receive([]byte(line + "\r\n")),
			}
		}
		uiMock.events <- ui.InputSubmittedMsg{Submission: input.Command("look")}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.processEvents(ctx)
		}()

		var events []string
		deadline := time.After(5 * time.Second)
		for !slices.Contains(events, "print:END") {
			select {
			case <-deadline:
				cancel()
				<-done
				t.Fatalf("round %d: END never printed; display events %q", round, events)
			case <-time.After(time.Millisecond):
				events = append(events, uiMock.drainDisplayEvents()...)
			}
		}
		cancel()
		<-done

		echo := slices.IndexFunc(events, func(e string) bool {
			return strings.HasPrefix(e, "print:") && strings.Contains(e, "> look")
		})
		first := slices.Index(events, "print:one")
		if echo < 0 || echo > first {
			t.Fatalf("round %d: submitted command handled after queued output; display events %q", round, events)
		}
	}
}

func TestPostAfterSessionEndsIsRejectedEvenWithQueueSpace(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.cancelBackgroundWork()

	if s.postInternalEvent(s.backgroundCtx, httpFinished{}) {
		t.Fatal("posted an event on a cancelled context")
	}
	if len(s.internalEvents) != 0 {
		t.Fatalf("cancelled post enqueued %d events", len(s.internalEvents))
	}
}

func TestInternalEventProducerStopsWhenSessionEnds(t *testing.T) {
	s, _, _ := newTestSession(t)
	for len(s.internalEvents) < cap(s.internalEvents) {
		s.internalEvents <- httpFinished{}
	}

	posted := make(chan bool, 1)
	started := make(chan struct{})
	backgroundCtx := s.backgroundCtx
	go func() {
		close(started)
		posted <- s.postInternalEvent(backgroundCtx, httpFinished{})
	}()
	<-started

	s.cancelBackgroundWork()
	select {
	case ok := <-posted:
		if ok {
			t.Fatal("producer reported posting after Session stopped")
		}
	case <-time.After(time.Second):
		t.Fatal("producer remained blocked after Session stopped")
	}
}

// --- Background work shutdown ---

// Hold a cancelled operation in cleanup until the test lets it return.
// This distinguishes cancellation from actually joining the worker.
type shutdownProbe struct {
	started   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
}

func (p *shutdownProbe) wait(ctx context.Context) error {
	close(p.started)
	<-ctx.Done()
	close(p.cancelled)
	<-p.release
	return ctx.Err()
}

type shutdownNetwork struct {
	*mockNetwork
	probe *shutdownProbe
}

func (n *shutdownNetwork) Connect(ctx context.Context, _ string, _ uint64) error {
	return n.probe.wait(ctx)
}

type shutdownTransport struct{ probe *shutdownProbe }

func (tr shutdownTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, tr.probe.wait(r.Context())
}

func TestRunWaitsForBackgroundIO(t *testing.T) {
	for _, kind := range []string{"dial", "http"} {
		t.Run(kind, func(t *testing.T) {
			probe := &shutdownProbe{make(chan struct{}), make(chan struct{}), make(chan struct{})}
			var net Network = newMockNetwork()
			script := `rune._connect("pending.example:4000")`
			if kind == "dial" {
				net = &shutdownNetwork{newMockNetwork(), probe}
			} else {
				previous := http.DefaultTransport
				http.DefaultTransport = shutdownTransport{probe}
				defer func() { http.DefaultTransport = previous }()
				script = `rune.http.get("http://pending.example/")`
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "init.lua"), []byte(script), 0o644); err != nil {
				t.Fatal(err)
			}
			ui := newMockUI()
			s := New(net, ui, Config{ConfigDir: dir})
			done := make(chan struct{})
			var runErr error
			go func() {
				runErr = s.Run(context.Background())
				close(done)
			}()
			defer func() {
				ui.Quit()
				close(probe.release)
				select {
				case <-done:
					if runErr != nil {
						t.Errorf("Run: %v", runErr)
					}
				case <-time.After(5 * time.Second):
					t.Error("Run did not stop after releasing background I/O")
				}
			}()
			select {
			case <-probe.started:
			case <-time.After(5 * time.Second):
				t.Fatal("background I/O did not start")
			}
			ui.Quit()
			select {
			case <-probe.cancelled:
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown did not cancel background I/O")
			}
			select {
			case <-done:
				t.Fatal("Run returned while background I/O was still cleaning up")
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}
