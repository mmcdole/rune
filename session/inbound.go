package session

import (
	"bytes"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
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
	// Cancel any pending IPC prompt-settle timer first so TCP-split server lines
	// never emit bogus prompt fragments.
	s.stopControlPromptTimer()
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
	s.stopControlPromptTimer()
	connectionID := s.connectionID
	s.prompt.commitIfConfirmed()
	if confirmed {
		s.engine.FlushSpans()
		if s.connectionID != connectionID {
			return
		}
	}

	alreadyRecordedSame := s.prompt.active && s.prompt.ctlRecorded && s.prompt.ctlRecordedRaw == payload

	line := text.NewLine(payload)
	modified := s.engine.OnPrompt(line, confirmed)
	// A prompt hook may replace the connection before it returns.
	if s.connectionID != connectionID {
		return
	}
	modified = text.SanitizeDisplay(modified)
	cleanSafe := text.StripANSI(text.SanitizeDisplay(payload))
	s.prompt.replace(modified, payload, cleanSafe, confirmed)

	if confirmed {
		if !alreadyRecordedSame {
			s.recordControlEntry(ctl.KindPrompt, payload)
		}
		s.prompt.ctlRecorded = true
		s.prompt.ctlRecordedRaw = payload
	} else if alreadyRecordedSame {
		s.prompt.ctlRecorded = true
		s.prompt.ctlRecordedRaw = payload
	} else {
		s.armControlPromptTimer()
	}
}

// finishPartialLine discards the raw partial line and commits its already
// processed prompt overlay before local output or an accepted game send.
// Without an active overlay it leaves unrelated spans unchanged.
func (s *Session) finishPartialLine() {
	s.stopControlPromptTimer()
	if s.prompt.active && !s.prompt.ctlRecorded {
		s.recordControlEntry(ctl.KindPrompt, s.prompt.raw)
		s.prompt.ctlRecorded = true
		s.prompt.ctlRecordedRaw = s.prompt.raw
	}
	s.partialLine.discard()
	if s.prompt.commit() {
		s.engine.FlushSpans()
	}
}

// partialLineBuffer owns the partial server line. It joins application data
// across event batches and extracts lines terminated by LF, CRLF, LFCR, or
// bare CR. A delimiter's optional partner may arrive in a later event and is
// swallowed without delaying the completed line.
type partialLineBuffer struct {
	buffer bytes.Buffer

	// pendingPartner is the second byte of a delimiter pair whose first byte
	// was already consumed ('\r' after \n or '\n' after \r). If the next data
	// starts with it, it is swallowed.
	pendingPartner byte
}

func (b *partialLineBuffer) appendData(data []byte) []string {
	if b.pendingPartner != 0 {
		if len(data) == 0 {
			return nil
		}
		if data[0] == b.pendingPartner {
			data = data[1:]
		}
		b.pendingPartner = 0
	}
	if len(data) == 0 {
		return nil
	}

	b.buffer.Write(data)
	buf := b.buffer.Bytes()
	var lines []string
	last := 0

	for i := 0; i < len(buf); i++ {
		c := buf[i]
		if c != '\n' && c != '\r' {
			continue
		}
		// \r\n and \n\r each end one line; partner is the other half.
		partner := byte('\n')
		if c == '\n' {
			partner = '\r'
		}
		lines = append(lines, string(buf[last:i]))
		if i+1 < len(buf) && buf[i+1] == partner {
			i++
		} else if i+1 == len(buf) {
			// The partner may arrive in the next event.
			b.pendingPartner = partner
		}
		last = i + 1
	}

	if last > 0 {
		remaining := buf[last:]
		b.buffer.Reset()
		b.buffer.Write(remaining)
	}

	return lines
}

// peek returns the partial line without consuming it, or "" when there is none.
func (b *partialLineBuffer) peek() string {
	if !b.hasPartialLine() {
		return ""
	}
	return b.buffer.String()
}

// take clears and returns the partial line at a prompt boundary. Without a
// partial line it returns "" and keeps any buffered bytes.
func (b *partialLineBuffer) take() string {
	if !b.hasPartialLine() {
		return ""
	}
	line := b.buffer.String()
	b.buffer.Reset()
	return line
}

// discard drops the partial line at a local boundary. Buffered bytes without
// content survive, because the next server line begins with them.
// pendingPartner survives too: a swallowed delimiter partner belongs to the
// previous completed line, which a local boundary does not affect.
func (b *partialLineBuffer) discard() {
	if b.hasPartialLine() {
		b.buffer.Reset()
	}
}

// reset drops the partial line and any pending delimiter partner, for a new
// connection.
func (b *partialLineBuffer) reset() {
	b.buffer.Reset()
	b.pendingPartner = 0
}

// hasPartialLine reports whether the buffered bytes form a partial line: text
// with printable content. Bytes without content, such as a colour reset after
// the last delimiter or an escape sequence split across reads, are only the
// start of the next line. They are never observed, confirmed, or finished as
// a prompt; they stay buffered and become part of that line's raw text.
func (b *partialLineBuffer) hasPartialLine() bool {
	return text.HasContent(b.buffer.Bytes())
}

// promptOverlay tracks server text displayed below scrollback. active remains
// true when Lua gags the text to an empty string.
type promptOverlay struct {
	display        ui.UI
	text           string
	raw            string // pre-gag raw payload for ctlBuf recording
	rawClean       string // pre-gag sanitized ANSI-stripped prompt text for IPC status
	ctlRecorded    bool   // whether the current prompt has been emitted to ctlBuf
	ctlRecordedRaw string // raw payload last emitted to ctlBuf (dedupes GA confirmation)
	active         bool
	confirmed      bool
}

func newPromptOverlay(display ui.UI) promptOverlay {
	return promptOverlay{display: display}
}

func (p *promptOverlay) replace(text, raw, rawClean string, confirmed bool) {
	p.text = text
	p.raw = raw
	p.rawClean = rawClean
	p.ctlRecorded = false
	p.ctlRecordedRaw = ""
	p.active = true
	p.confirmed = confirmed
	p.display.SetPrompt(text)
}

// commitOrDiscard commits a confirmed prompt and discards a superseded partial line.
func (p *promptOverlay) commitOrDiscard() {
	if !p.active {
		return
	}
	if p.confirmed {
		p.commit()
		return
	}
	p.discard()
}

// commitIfConfirmed commits a confirmed prompt before replacing the overlay.
func (p *promptOverlay) commitIfConfirmed() {
	if p.active && p.confirmed {
		p.commit()
	}
}

// commit moves the active prompt overlay to scrollback. Overlay text without
// printable content, such as a Lua rewrite to a bare colour code, adds no
// scrollback row. It returns true even when Lua gagged the overlay text.
func (p *promptOverlay) commit() bool {
	if !p.active {
		return false
	}
	committed := p.text
	if !text.HasContent(committed) {
		committed = ""
	}
	p.display.CommitPrompt(committed)
	p.reset()
	return true
}

func (p *promptOverlay) discard() {
	if !p.active {
		return
	}
	p.reset()
	p.display.SetPrompt("")
}

func (p *promptOverlay) reset() {
	p.text = ""
	p.raw = ""
	p.rawClean = ""
	p.ctlRecorded = false
	p.ctlRecordedRaw = ""
	p.active = false
	p.confirmed = false
}
