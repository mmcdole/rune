package session

import (
	"strings"
	"testing"
	"time"
)

// awaitInternalEvent handles one asynchronous result exactly as the Session
// event loop would.
func awaitInternalEvent(t *testing.T, s *Session) {
	t.Helper()
	select {
	case event := <-s.internalEvents:
		s.handleInternalEvent(event)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for internal event")
	}
}

func TestStaleConnectCompletionCannotReplaceCurrentConnection(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.connectionID = 2
	s.clientState.Connected = true
	s.clientState.Address = "current.example:4000"

	s.handleInternalEvent(connectFinished{
		connectionID: 1,
		address:      "stale.example:4000",
	})

	if !s.clientState.Connected || s.clientState.Address != "current.example:4000" {
		t.Fatalf("stale dial replaced current state: %+v", s.clientState)
	}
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
