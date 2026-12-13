package session

import (
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/text"
)

// eventBatchState holds the decisions scoped to one network.EventBatch.
type eventBatchState struct {
	connectionID                  uint64
	serverDataSincePromptBoundary bool // a batch ending with it observes the partial line
	partialFinishPending          bool // an accepted send finishes the partial line at batch end
}

// handleInbound rejects stale network work and routes the current connection's
// messages.
func (s *Session) handleInbound(inbound network.Inbound) {
	defer s.flushPresentation()
	if inbound.ConnectionID != s.connectionID {
		return
	}

	switch inbound.Kind {
	case network.InboundDisconnect:
		// The transport already closed the socket, so there is no live
		// connection for a disconnecting hook to send on.
		s.finishDisconnect()
	case network.InboundConnected:
		s.publishConnection(true, inbound.Address)
		s.engine.NotifyConnected(inbound.Address)
	case network.InboundBatch:
		s.handleEventBatch(inbound.ConnectionID, inbound.Batch)
	}
}

// handleEventBatch synchronously applies one event batch, including any Lua
// callbacks caused by its Protocol effects.
func (s *Session) handleEventBatch(connectionID uint64, batch network.EventBatch) {
	state := &eventBatchState{connectionID: connectionID}
	s.activeBatch = state
	defer s.endEventBatch(state)

	applyEffect := func(effect network.Effect) bool {
		s.applyProtocolEffect(state, effect)
		return s.connectionID == state.connectionID
	}
	processedAll := s.protocol.Process(batch, applyEffect)
	if !processedAll || !state.serverDataSincePromptBoundary {
		return
	}

	if partial := s.partialLine.peek(); partial != "" {
		s.handlePromptObservation(partial, false)
	}
}

// endEventBatch closes the scope visible to re-entrant Send calls and
// performs an accepted send's deferred partial-line finish on the same
// connection.
func (s *Session) endEventBatch(state *eventBatchState) {
	if s.activeBatch == state {
		s.activeBatch = nil
	}
	if s.connectionID == state.connectionID && state.partialFinishPending {
		s.finishPartialLine()
	}
}

// applyProtocolEffect performs one synchronous consequence of a Telnet event.
// The Process callback decides separately whether the connection is still
// current and the batch may continue.
func (s *Session) applyProtocolEffect(state *eventBatchState, effect network.Effect) {
	switch effect.Kind {
	case network.EffectSendFrame:
		if err := s.net.SendFrame(state.connectionID, effect.Data); err != nil {
			s.disconnect()
		}
	case network.EffectServerData:
		state.serverDataSincePromptBoundary = true
		s.handleServerData(effect.Data, state.connectionID)
	case network.EffectPromptBoundary:
		state.serverDataSincePromptBoundary = false
		s.handlePromptBoundary()
	case network.EffectGMCPEnabled:
		s.engine.NotifyGMCPEnabled()
	case network.EffectGMCPMessage:
		s.engine.OnGMCP(effect.Package, effect.Payload)
	}
}

// handleServerData extends the partial line. It processes complete lines
// immediately and leaves any partial remainder for a prompt observation at
// batch end.
func (s *Session) handleServerData(payload []byte, connectionID uint64) {
	lines := s.partialLine.appendData(payload)
	for _, line := range lines {
		s.handleServerLine(line)
		if s.connectionID != connectionID {
			return
		}
	}
}

// handlePromptBoundary interprets a Telnet GA/EOR prompt boundary by
// confirming and consuming the partial line.
func (s *Session) handlePromptBoundary() {
	payload := s.partialLine.take()
	if payload != "" {
		s.handlePromptObservation(payload, true)
	}
}

// handleServerLine processes a complete server line.
func (s *Session) handleServerLine(payload string) {
	// A complete line replaces a partial line, but follows a confirmed prompt.
	s.prompt.commitOrDiscard()

	connectionID := s.connectionID
	line := text.NewLine(payload)
	s.recordControlEntry(ctl.KindLine, line.Raw)
	modified, show := s.engine.OnOutput(line)
	if s.connectionID != connectionID {
		// A later trigger in the same dispatch may have opened span state after
		// the connection-changing hook discarded it. Nothing from the old line
		// may survive into the replacement connection.
		s.engine.DiscardSpans()
		return
	}
	if show {
		// Display egress owns terminal safety: strip everything but
		// SGR so server clear/cursor sequences cannot erase UI borders and input
		// (issue #69). Lua hooks above saw the raw line.
		s.ui.Print(text.SanitizeDisplay(modified))
	}
}

// handlePromptObservation runs prompt hooks and replaces the prompt overlay.
// Partial lines replace each other; confirmed prompts are committed before
// later server text.
func (s *Session) handlePromptObservation(payload string, confirmed bool) {
	connectionID := s.connectionID
	s.prompt.commitIfConfirmed()
	if confirmed {
		s.engine.FlushSpans()
		if s.connectionID != connectionID {
			return
		}
	}

	line := text.NewLine(payload)
	modified := s.engine.OnPrompt(line, confirmed)
	// A prompt hook may replace the connection before it returns.
	if s.connectionID != connectionID {
		return
	}
	s.prompt.replace(text.SanitizeDisplay(modified), confirmed)
	if confirmed {
		s.recordControlEntry(ctl.KindPrompt, payload)
	} else {
		s.recordControlEntry(ctl.KindPartial, payload)
	}
}

// finishPartialLine discards the raw partial line and commits its already
// processed prompt overlay before local output or an accepted game send.
// Without an active overlay it leaves unrelated spans unchanged.
func (s *Session) finishPartialLine() {
	if s.ctlBuf != nil {
		s.ctlBuf.CommitPartial(time.Now())
	}
	s.partialLine.discard()
	if s.prompt.commit() {
		s.engine.FlushSpans()
	}
}
