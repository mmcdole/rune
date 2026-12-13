package session

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/timer"
	"github.com/mmcdole/rune/ui"
)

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

func TestEventLoopServicesOtherSourcesDuringContinuousUIInput(t *testing.T) {
	s, net, display := newTestSession(t)
	net.inbound <- network.Inbound{
		Kind:         network.InboundBatch,
		ConnectionID: s.connectionID,
		Batch:        network.NewParser().Receive([]byte("hello\r\n")),
	}
	s.timerEvents <- timer.Event{ID: 123}
	s.internalEvents <- ctlStatusReq{reply: make(chan ctl.Status, 1)}

	// Keep UI input ready until all three sources get a turn.
	display.events <- ui.OpenEditorMsg{}
	remaining := 4096
	display.openEditorFn = func(string) (string, bool) {
		remaining--
		if len(net.inbound)+len(s.timerEvents)+len(s.internalEvents) == 0 || remaining == 0 {
			s.cancel()
		} else {
			display.events <- ui.OpenEditorMsg{}
		}
		return "", false
	}
	s.processEvents()
	if remaining == 0 {
		t.Fatalf("starved sources: network=%d timers=%d internal=%d",
			len(net.inbound), len(s.timerEvents), len(s.internalEvents))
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

func TestCancelledLoopLeavesQueuedInputAlone(t *testing.T) {
	s, _, display := newTestSession(t)
	display.events <- ui.InputChangedMsg{Text: "queued"}
	s.cancel()
	s.processEvents()
	if len(display.events) != 1 {
		t.Fatal("processed queued input after shutdown")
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

type runningUI struct {
	*mockUI
	ready chan struct{}
}

func (u *runningUI) EnableInput() { close(u.ready) }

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
	checkCancellation(t, display, display.ready)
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

func TestAlreadyCancelledRunSkipsStartup(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "init.lua"), []byte(`assert(rune.store.set("ran",true))`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(newMockNetwork(), newMockUI(), Config{ConfigDir: dir})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "store.json")); !os.IsNotExist(err) {
		t.Fatalf("startup script wrote store.json despite pre-cancellation (stat=%v)", err)
	}
}

type failedUI struct {
	*mockUI
	failure error
}

func (u *failedUI) Run() error { return u.failure }

func TestRunReturnsUIFailure(t *testing.T) {
	display := &failedUI{newMockUI(), errors.New("UI failed")}
	s := New(newMockNetwork(), display, Config{ConfigDir: t.TempDir()})
	if err := s.Run(t.Context()); err != display.failure {
		t.Fatalf("lost UI error: %v", err)
	}
	if s.ctx.Err() == nil {
		t.Fatal("session still active")
	}
}
