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

	if !s.resetConnectionState() {
		return
	}
	connectionID = s.connectionID
	s.net.BeginConnect(connectionID)
	// The old socket is retired now, not when the dial resolves.
	s.publishConnection(false, "")
	s.workers.Go(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		defer cancel()

		err := s.net.Connect(ctx, addr, connectionID)
		s.postInternalEvent(connectFinished{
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
		s.publishConnection(false, "")
		s.engine.NotifyError(event.err.Error())
		return
	}
	s.publishConnection(true, event.address)
	s.engine.NotifyConnected(event.address)
}

func (s *Session) publishConnection(connected bool, address string) {
	s.clientState.Connected = connected
	s.clientState.Address = address
	s.publishClientState()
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
	if !s.resetConnectionState() {
		return
	}
	s.publishConnection(false, "")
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

// resetConnectionState retires the old connection and commits its last
// visible prompt. Flushing an open span can start another connection from
// Lua. If it does, that transition owns the reset and its notifications.
func (s *Session) resetConnectionState() bool {
	s.connectionID++
	id := s.connectionID
	s.finishPartialLine()
	if s.connectionID != id {
		return false
	}
	s.partialLine.reset()
	s.activeBatch = nil
	s.protocol = network.NewProtocol(s.clientState.Width, s.clientState.Height)
	s.engine.DiscardSpans()
	return s.connectionID == id
}
