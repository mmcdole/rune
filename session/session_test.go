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

	s, net, _ := bootTestSession(t, Config{ConfigDir: dir, ConnectTarget: "arctic"})
	awaitInternalEvent(t, s)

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
	awaitInternalEvent(t, s)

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

		done := make(chan struct{})
		go func() {
			defer close(done)
			s.processEvents()
		}()

		var events []string
		deadline := time.After(5 * time.Second)
		for !slices.Contains(events, "print:END") {
			select {
			case <-deadline:
				s.cancel()
				<-done
				t.Fatalf("round %d: END never printed; display events %q", round, events)
			case <-time.After(time.Millisecond):
				events = append(events, uiMock.drainDisplayEvents()...)
			}
		}
		s.cancel()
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
	s.cancel()

	if s.postInternalEvent(httpFinished{}) {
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
	go func() {
		close(started)
		posted <- s.postInternalEvent(httpFinished{})
	}()
	<-started

	s.cancel()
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

// --- UI events and input mirror ---

func TestSetInputSubmissionForwardsExplicitMode(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	want := input.Verbatim("café;still data")

	luaHost{s}.InputSetSubmission(want)

	if len(uiMock.submissions) != 1 || uiMock.submissions[0] != want {
		t.Fatalf("explicit input updates = %+v, want [%+v]", uiMock.submissions, want)
	}
	if got := s.draft.text; got != want.Text {
		t.Fatalf("Session input mirror = %q, want %q", got, want.Text)
	}
	if got, wantCursor := s.draft.cursor, len(want.Text); got != wantCursor {
		t.Fatalf("Session cursor mirror = %d, want %d", got, wantCursor)
	}
}

func TestInputCursorConvertsAtUIBoundary(t *testing.T) {
	s, _, uiMock := newTestSession(t)

	s.handleUIEvent(ui.InputChangedMsg{Text: "café gob", Cursor: 8})
	if got, want := s.draft.cursor, len("café gob"); got != want {
		t.Fatalf("cursor after input change = %d, want %d", got, want)
	}

	s.handleUIEvent(ui.CursorMovedMsg{Cursor: 4})
	if got, want := s.draft.cursor, len("café"); got != want {
		t.Fatalf("cursor after UI move = %d, want %d", got, want)
	}

	s.setInputCursor(4)
	if got, want := s.draft.cursor, 3; got != want {
		t.Fatalf("cursor inside UTF-8 sequence = %d, want %d", got, want)
	}
	if got, want := uiMock.inputCursor[len(uiMock.inputCursor)-1], 3; got != want {
		t.Fatalf("widget cursor = %d, want %d", got, want)
	}

	s.setInputCursor(len("café"))
	if got, want := uiMock.inputCursor[len(uiMock.inputCursor)-1], 4; got != want {
		t.Fatalf("widget cursor after multibyte text = %d, want %d", got, want)
	}
}

func TestSearchStateIsIndependentFromScrollState(t *testing.T) {
	s, _, _ := newTestSession(t)

	s.handleUIEvent(ui.SearchStateChangedMsg(true))
	if !s.clientState.SearchActive {
		t.Fatal("search-active UI event did not update client state")
	}
	if s.clientState.Scrolled {
		t.Fatal("search marked output as scrolled")
	}

	s.handleUIEvent(ui.SearchStateChangedMsg(false))
	if s.clientState.SearchActive {
		t.Fatal("search-close UI event left client state active")
	}
}

func TestNamedEditorAppliesOnlySuccessfulResults(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		ok           bool
	}{
		{"multiline", "north\neast\n\tkill goblin  ", true},
		{"empty", "", true},
		{"cancelled", "ignored", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, display := newTestSession(t)
			s.draft.text = "keep me"
			display.openEditorFn = func(initial string) (string, bool) {
				if initial != "UI draft" {
					t.Fatalf("editor received %q", initial)
				}
				return tc.result, tc.ok
			}
			s.handleUIEvent(ui.OpenEditorMsg{Text: "UI draft"})
			want := "keep me"
			if tc.ok {
				want = tc.result
			}
			if s.draft.text != want {
				t.Fatalf("draft %q, want %q", s.draft.text, want)
			}
		})
	}
}

func TestScriptDraftChangesNotifyBeforeReturning(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  local seen = {}
  rune.hooks.on("input_changed", function(text)
   assert(rune.input.get() == text)
   seen[#seen + 1] = text
  end)
  rune.input.set("first")
  assert(#seen == 1 and seen[1] == "first")
  rune.input.set("first")
  assert(#seen == 1, "unchanged text notified twice")
  rune.input.set("second")
  assert(#seen == 2 and seen[2] == "second")
 `)
	if s.draft.text != "second" {
		t.Fatalf("draft = %q", s.draft.text)
	}
}

func TestDraftObserverCanEditDraftSynchronously(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  local seen = {}
  rune.hooks.on("input_changed", function(text)
   seen[#seen + 1] = text
   if text == "first" then rune.input.set("second") end
  end)
  rune.input.set("first")
  assert(table.concat(seen, "|") == "first|second")
  assert(rune.input.get() == "second")
 `)
	if s.draft.text != "second" {
		t.Fatalf("draft = %q", s.draft.text)
	}
}

func TestScriptDraftObserversSeeCanonicalText(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  local seen
  rune.hooks.on("input_changed", function(text) seen = text end)
  rune.input.set("one\r\ntwo\rthree")
  assert(seen == "one\ntwo\nthree")
  assert(rune.input.get() == seen)
 `)
	if s.draft.text != "one\ntwo\nthree" {
		t.Fatalf("draft = %q", s.draft.text)
	}
}

func TestCompletionUsesDraftAfterEarlierHookEditsIt(t *testing.T) {
	s, _, _ := newTestSession(t)
	userInput(s, "goblin kitten kitchen")
	assertSessionLua(t, s.engine, `
		rune.hooks.on("input_changed", function(text)
			if text == "go" then rune.input.set("ki") end
		end, {priority = 10})
		rune.input.set("go")
	`)
	// The outer event still says "go" when completion runs. Both Tab
	// presses must use the matches for the replacement draft.
	for _, want := range []string{"kitchen ", "kitten "} {
		s.engine.HandleKeyBind("tab")
		if s.draft.text != want || s.draft.cursor != len(want) {
			t.Fatalf("after Tab: %q at %d, want %q at %d", s.draft.text, s.draft.cursor, want, len(want))
		}
	}
}

func TestSameTextRestoreAndEditorStillApplyDraft(t *testing.T) {
	s, _, display := newTestSession(t)
	assertSessionLua(t, s.engine, `
		changes = {}
		rune.hooks.on("input_changed", function(text)
			changes[#changes + 1] = text
		end)
		rune.input.set("café\r\nlook")
		rune.input.set_cursor(0)
		rune._input.restore("café\rlook", "verbatim")
		assert(#changes == 1 and changes[1] == "café\nlook")
	`)
	want := input.Verbatim("café\nlook")
	if len(display.submissions) != 1 || display.submissions[0] != want || s.draft.cursor != len(want.Text) || s.draft.rev != 3 {
		t.Fatalf("restore = %+v, cursor %d revision %d", display.submissions, s.draft.cursor, s.draft.rev)
	}
	display.openEditorFn = func(string) (string, bool) { return "café\r\nlook", true }
	s.handleUIEvent(ui.OpenEditorMsg{})
	display.openEditorFn = func(string) (string, bool) { return "new\rdraft", true }
	s.handleUIEvent(ui.OpenEditorMsg{})
	assertSessionLua(t, s.engine, `assert(#changes == 2 and changes[2] == "new\ndraft")`)
}

func TestAppliedDraftSupersedesQueuedTypingWithoutNotifyingAgain(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
  changes = {}
  rune.hooks.on("input_changed", function(text) changes[#changes + 1] = text end)
  rune.input.set("script edit")
  rune.input.set_cursor(3)
 `)
	// The UI had already queued typing before it received the script's edit,
	// which then replaced that typing on screen. Observers never see it.
	s.handleUIEvent(ui.InputChangedMsg{Text: "older typing", Cursor: 12})
	if s.draft.text != "script edit" || s.draft.cursor != 3 {
		t.Fatalf("mirror = %q at %d", s.draft.text, s.draft.cursor)
	}
	assertSessionLua(t, s.engine, `assert(table.concat(changes, "|") == "script edit")`)

	// Typing after the edit is current and reaches observers.
	s.handleUIEvent(ui.InputChangedMsg{Text: "script edits", Cursor: 12, Rev: 2})
	assertSessionLua(t, s.engine, `assert(table.concat(changes, "|") == "script edit|script edits")`)
}

// A held key can run a second script edit before the UI applies the first.
// A report the UI made in between must not roll the mirror back, or the next
// edit repeats work the second one already did.
func TestStaleDraftReportKeepsNewerScriptEdit(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.handleUIEvent(ui.InputChangedMsg{Text: "go north west", Cursor: 13})
	assertSessionLua(t, s.engine, `rune.input.set("go north ")`)
	assertSessionLua(t, s.engine, `rune.input.set("go ")`)
	// The UI reports a cursor move made after applying only the first edit.
	s.handleUIEvent(ui.CursorMovedMsg{Cursor: 9, Rev: 1})
	if s.draft.text != "go " || s.draft.cursor != 3 {
		t.Fatalf("mirror = %q at %d, want %q at 3", s.draft.text, s.draft.cursor, "go ")
	}
	assertSessionLua(t, s.engine, `rune.input.set(rune.input.get() .. "east")`)
	if s.draft.text != "go east" {
		t.Fatalf("third edit built on %q", s.draft.text)
	}
}

func TestQueuedTextSurvivesCursorPush(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.handleUIEvent(ui.InputChangedMsg{Text: "ab", Cursor: 2})
	rev := s.draft.rev
	s.setInputCursor(1)
	// Both edits were queued before the editor saw the cursor move. Clamp
	// each independently, even when the first edit temporarily empties it.
	s.handleUIEvent(ui.InputChangedMsg{Text: "", Cursor: 0, Rev: rev})
	s.handleUIEvent(ui.InputChangedMsg{Text: "界b", Cursor: 2, Rev: rev})
	if s.draft.text != "界b" || s.draft.cursor != len("界") {
		t.Fatalf("got %q cursor %d", s.draft.text, s.draft.cursor)
	}
	s.handleUIEvent(ui.CursorMovedMsg{Cursor: 2, Rev: rev})
	if s.draft.cursor != len("界") {
		t.Fatal("stale cursor replaced the script cursor")
	}
}

type runningUI struct {
	*mockUI
	started chan struct{}
}

func (u *runningUI) Run() error {
	close(u.started)
	return u.mockUI.Run()
}

type blockedBootUI struct {
	*mockUI
	printing chan struct{}
}

func (u *blockedBootUI) Print(string) {
	select {
	case <-u.printing:
	default:
		close(u.printing)
	}
	<-u.done
}

func TestRunStopsOnParentCancellation(t *testing.T) {
	display := &runningUI{newMockUI(), make(chan struct{})}
	checkCancellation(t, display, display.started)
}

func TestParentCancellationUnblocksBootOutput(t *testing.T) {
	display := &blockedBootUI{newMockUI(), make(chan struct{})}
	checkCancellation(t, display, display.printing)
}

func checkCancellation(t *testing.T, display ui.UI, ready <-chan struct{}) {
	t.Helper()
	s := New(newMockNetwork(), display, Config{ConfigDir: t.TempDir()})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Run exited before cancellation: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("UI never reached cancellation point")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		display.Quit()
		t.Fatal("canceling Run did not stop the UI")
	}
}

func TestCancelledLoopLeavesQueuedInputAlone(t *testing.T) {
	s, _, display := newTestSession(t)
	display.events <- ui.InputChangedMsg{Text: "queued"}
	s.cancel()
	s.processEvents()
	if len(display.events) != 1 {
		t.Fatal("processed queued input after shutdown")
	}
}

func TestFirstSuccessfulReloadCompletesStartupOnce(t *testing.T) {
	net := newMockNetwork()
	s := New(net, newMockUI(), Config{ConfigDir: t.TempDir(), ConnectTarget: "mud.example.com:4000"})
	startTestSession(t, s)

	// Expire the first core script's execution budget before it can run.
	timeout := s.engine.CallTimeout
	s.engine.CallTimeout = -time.Second
	if err := s.startup(); err == nil {
		t.Fatal("expected core load failure")
	}
	if got := net.dialed(); len(got) != 0 {
		t.Fatalf("dialed before recovery: %v", got)
	}
	s.engine.CallTimeout = timeout
	reloadNow(s)
	awaitInternalEvent(t, s)
	reloadNow(s)
	s.workers.Wait()
	if got := net.dialed(); !slices.Equal(got, []string{"mud.example.com:4000"}) {
		t.Fatalf("dialed after recovery: %v", got)
	}
}

func TestQuitDuringReloadLeavesQueuedInputAlone(t *testing.T) {
	s, _, display := newTestSession(t)
	if err := os.WriteFile(filepath.Join(s.config.ConfigDir, "init.lua"), []byte("rune.quit()"), 0600); err != nil {
		t.Fatal(err)
	}
	s.requestReload()
	display.events <- ui.InputChangedMsg{Text: "queued"}
	s.processEvents()
	if len(display.events) != 1 {
		t.Fatal("processed input after reload quit")
	}
}

func TestCancellationWaitsForEditorToRestoreTerminal(t *testing.T) {
	display := newMockUI()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	display.openEditorFn = func(string) (string, bool) {
		cancel()
		select {
		case <-display.done:
			t.Error("UI quit while the editor owned the terminal")
		case <-time.After(100 * time.Millisecond):
		}
		return "", false
	}
	display.events <- ui.OpenEditorMsg{}
	s := New(newMockNetwork(), display, Config{ConfigDir: t.TempDir()})
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		display.Quit()
		t.Fatal("Run did not stop after editor returned")
	}
}
