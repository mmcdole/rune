package session

import (
	"context"
	"time"

	"github.com/mmcdole/rune/network"
)

type connectFinished struct {
	connectionID uint64
	address      string
	err          error
}

func (connectFinished) isInternalEvent() {}

// connect starts a dial without blocking the Session loop.
func (s *Session) connect(addr string) {
	// The connecting hook runs against the existing connection, so it may
	// still send on it before the socket is retired.
	connectionID := s.connectionID
	s.engine.NotifyConnecting(addr)
	if s.connectionID != connectionID {
		return // the hook replaced the connection
	}

	s.connectionID++
	connectionID = s.connectionID
	s.resetConnectionState()
	s.net.BeginConnect(connectionID)
	// The old socket is retired now, not when the dial resolves.
	s.clientState.Connected = false
	s.clientState.Address = ""
	s.publishClientState()
	backgroundCtx := s.backgroundCtx
	s.backgroundWork.Go(func() {
		ctx, cancel := context.WithTimeout(backgroundCtx, 10*time.Second)
		defer cancel()

		err := s.net.Connect(ctx, addr, connectionID)
		s.postInternalEvent(backgroundCtx, connectFinished{
			connectionID: connectionID,
			address:      addr,
			err:          err,
		})
	})
}

func (s *Session) handleConnectFinished(event connectFinished) {
	if s.connectionID != event.connectionID {
		return
	}
	if event.err != nil {
		s.clientState.Connected = false
		s.clientState.Address = ""
		s.publishClientState()
		s.engine.NotifyError(event.err.Error())
	} else {
		s.clientState.Connected = true
		s.clientState.Address = event.address
		s.publishClientState()
		s.engine.NotifyConnected(event.address)
	}
}

func (s *Session) disconnect() {
	// The disconnecting hook runs against the live connection, so it may
	// still send farewells on it.
	connectionID := s.connectionID
	s.engine.NotifyDisconnecting()
	if s.connectionID != connectionID {
		return // the hook replaced the connection
	}

	s.net.Disconnect()
	s.finishDisconnect()
}

// finishDisconnect invalidates old work and publishes the closed state before
// notifying scripts, which may start a new connection from disconnected.
func (s *Session) finishDisconnect() {
	s.connectionID++
	s.resetConnectionState()
	s.clientState.Connected = false
	s.clientState.Address = ""
	s.publishClientState()
	s.engine.NotifyDisconnected()
}

func (s *Session) send(data string) error {
	err := s.net.SendLine(s.connectionID, data)
	if err != nil {
		return err
	}
	if state := s.activeBatch; state != nil && state.connectionID == s.connectionID {
		state.partialFinishPending = true
	} else {
		s.finishPartialLine()
	}
	return nil
}

func (s *Session) gmcpSend(pkg, data string) error {
	frame, err := s.protocol.GMCPFrame(pkg, data)
	if err != nil {
		return err
	}
	return s.net.SendFrame(s.connectionID, frame)
}

func (s *Session) gmcpActive() bool {
	return s.protocol.GMCPActive()
}

// resetConnectionState ends the previous connection's output and drops
// everything scoped to it. Visible partial-line text is committed to
// scrollback, as on submission, so a farewell or final prompt survives the
// close; then the partial line, batch state, Telnet state, and any open spans
// with no committed text are dropped.
func (s *Session) resetConnectionState() {
	s.finishPartialLine()
	s.partialLine.reset()
	s.activeBatch = nil
	s.protocol = network.NewProtocol(s.clientState.Width, s.clientState.Height)
	s.engine.DiscardSpans()
}
