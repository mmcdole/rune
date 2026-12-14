package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/text"
)

// Control socket internal events. HTTP handler goroutines post these typed
// requests onto Session.internalEvents and await the buffered reply channel so
// all Session and Lua state reads/mutations stay serialized on the event loop.

type ctlStatusReq struct {
	reply chan ctl.Status
}

func (ctlStatusReq) isInternalEvent() {}

type ctlSendReply struct {
	resp ctl.SendResponse
	err  error
}

type ctlSendReq struct {
	ctx   context.Context
	req   ctl.SendRequest
	reply chan ctlSendReply
}

func (ctlSendReq) isInternalEvent() {}

type ctlOutputReq struct {
	query ctl.OutputQuery
	reply chan []ctl.Entry
}

func (ctlOutputReq) isInternalEvent() {}

type ctlFollowReply struct {
	backlog []ctl.Entry
	stream  <-chan ctl.Entry
}

type ctlFollowReq struct {
	ctx   context.Context
	query ctl.OutputQuery
	reply chan ctlFollowReply
}

func (ctlFollowReq) isInternalEvent() {}

type ctlUnsubscribe struct {
	id uint64
}

func (ctlUnsubscribe) isInternalEvent() {}

func (s *Session) openControlSocket() error {
	if s.config.ControlName == "" {
		return nil
	}
	var err error
	s.control, err = ctl.Listen(s.config.StateDir, s.config.ControlName, ctlBackend{s})
	return err
}

// ctlBackend adapts *Session to ctl.Backend without exporting IPC methods on
// Session.
type ctlBackend struct {
	s *Session
}

var _ ctl.Backend = ctlBackend{}

// Once queued, wait for loopDone so /quit can cancel the session and still
// return its buffered reply before the loop exits.
func call[T any](ctx context.Context, b ctlBackend, makeReq func(chan T) internalEvent) (T, error) {
	var zero T
	if b.s.ctx.Err() != nil {
		return zero, ctl.ErrSessionClosed
	}
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	reply := make(chan T, 1)
	select {
	case b.s.internalEvents <- makeReq(reply):
	case <-b.s.ctx.Done():
		return zero, ctl.ErrSessionClosed
	case <-b.s.loopDone:
		return zero, ctl.ErrSessionClosed
	case <-ctx.Done():
		return zero, ctx.Err()
	}

	select {
	case res := <-reply:
		return res, nil
	case <-b.s.loopDone:
		select {
		case res := <-reply:
			return res, nil
		default:
			return zero, ctl.ErrSessionClosed
		}
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

func (b ctlBackend) Status(ctx context.Context) (ctl.Status, error) {
	return call(ctx, b, func(ch chan ctl.Status) internalEvent {
		return ctlStatusReq{reply: ch}
	})
}

func (b ctlBackend) Send(ctx context.Context, req ctl.SendRequest) (ctl.SendResponse, error) {
	res, err := call(ctx, b, func(ch chan ctlSendReply) internalEvent {
		return ctlSendReq{ctx: ctx, req: req, reply: ch}
	})
	if err != nil {
		return ctl.SendResponse{}, err
	}
	return res.resp, res.err
}

func (b ctlBackend) Output(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, error) {
	return call(ctx, b, func(ch chan []ctl.Entry) internalEvent {
		return ctlOutputReq{query: q, reply: ch}
	})
}

func (b ctlBackend) Follow(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, <-chan ctl.Entry, func(), error) {
	ctx, unsubscribe := context.WithCancel(ctx)
	res, err := call(ctx, b, func(ch chan ctlFollowReply) internalEvent {
		return ctlFollowReq{ctx: ctx, query: q, reply: ch}
	})
	if err != nil {
		unsubscribe()
		return nil, nil, nil, err
	}
	return res.backlog, res.stream, unsubscribe, nil
}

// Session event-loop handlers for control socket requests.

func (s *Session) handleControlStatus(req ctlStatusReq) {
	req.reply <- ctl.Status{
		Name:      s.config.ControlName,
		PID:       os.Getpid(),
		Connected: s.clientState.Connected,
		Address:   s.clientState.Address,
		TLS:       s.clientState.Connected && network.IsTLSAddress(s.clientState.Address),
		ReadOnly:  s.config.ControlReadOnly,
		Seq:       s.controlSeq(),
	}
}

func (s *Session) handleControlSend(event ctlSendReq) {
	// Cancellation applies to the queued request, never to individual lines.
	if err := event.ctx.Err(); err != nil {
		event.reply <- ctlSendReply{err: err}
		return
	}

	req := event.req
	var seq uint64
	var err error
	switch {
	case s.config.ControlReadOnly:
		err = ctl.ErrReadOnly
	case len(req.Lines) == 0:
		err = fmt.Errorf("%w: lines must not be empty", ctl.ErrInvalidRequest)
	case req.Raw:
		seq, err = s.sendControlRaw(req.Lines)
	default:
		seq, err = s.runControlCommands(req.Lines)
	}
	event.reply <- ctlSendReply{resp: ctl.SendResponse{Seq: seq}, err: err}
}

// Raw sends bypass Lua input hooks and echo only lines accepted by the socket.
func (s *Session) sendControlRaw(lines []string) (uint64, error) {
	if !s.clientState.Connected {
		return 0, ctl.ErrNotConnected
	}
	for _, line := range lines {
		hidden := !s.protocol.LocalEchoEnabled()
		if err := s.send(line); err != nil {
			if !s.clientState.Connected || errors.Is(err, network.ErrNotConnected) {
				return 0, ctl.ErrNotConnected
			}
			return 0, err
		}
		if !hidden {
			s.echoControlSend(line)
		}
	}
	return s.controlSeq(), nil
}

func (s *Session) runControlCommands(lines []string) (uint64, error) {
	for _, authored := range lines {
		if !input.ValidCommandText(authored) {
			return 0, fmt.Errorf("%w: invalid command text", ctl.ErrInvalidRequest)
		}
	}

	s.finishPartialLine()

	finish := s.engine.BeginExecution()
	cursorSeq := s.controlSeq()
	cursorCaptured := false

	executionErr := s.runInputLines(lines, input.ModeCommand, func(line string, hidden bool) {
		if !hidden {
			s.echoControlSend(line)
		}
		// Capture the cursor right before the first line executes so callers
		// using --since <seq> see synchronous local output (e.g. /lua) and
		// async server output without seeing the echoed send itself.
		if !cursorCaptured {
			cursorSeq = s.controlSeq()
			cursorCaptured = true
		}
	})

	if err := finish(executionErr); err != nil {
		s.printLocal(text.Red("[Error] " + err.Error()))
		if executionErr == nil {
			executionErr = err
		}
	}
	if executionErr != nil {
		return 0, executionErr
	}
	return cursorSeq, nil
}

func (s *Session) handleControlOutput(req ctlOutputReq) {
	if s.ctlBuf == nil {
		req.reply <- []ctl.Entry{}
		return
	}
	req.reply <- s.ctlBuf.Query(req.query)
}

func (s *Session) handleControlFollow(req ctlFollowReq) {
	if s.ctlBuf == nil || req.ctx.Err() != nil {
		ch := make(chan ctl.Entry)
		close(ch)
		req.reply <- ctlFollowReply{backlog: []ctl.Entry{}, stream: ch}
		return
	}
	backlog, id, ch := s.ctlBuf.Subscribe(req.query)
	// Tie cleanup to the request even if the caller never receives the reply.
	context.AfterFunc(req.ctx, func() {
		s.postInternalEvent(ctlUnsubscribe{id: id})
	})
	req.reply <- ctlFollowReply{backlog: backlog, stream: ch}
}

func (s *Session) handleControlUnsubscribe(ev ctlUnsubscribe) {
	if s.ctlBuf != nil {
		s.ctlBuf.Unsubscribe(ev.id)
	}
}

// printLocal sanitizes msg, prints it to the main output window, and records it
// in the IPC ring buffer as local output.
func (s *Session) printLocal(msg string) {
	safe := text.SanitizeDisplay(msg)
	s.ui.Print(safe)
	if s.ctlBuf != nil {
		s.appendSafeControlEntry(ctl.KindLocal, safe)
	}
}

func (s *Session) echoControlSend(line string) {
	visible := text.VisualizeTerminalControls(line, true)
	s.ui.Print(text.SanitizeDisplay(text.Green("[ipc] >>> " + visible)))
	s.logWrite("[ipc] >>> " + visible)
	s.recordControlEntry(ctl.KindSend, line)
}

func (s *Session) recordControlEntry(kind, raw string) {
	if s.ctlBuf != nil {
		s.appendSafeControlEntry(kind, text.SanitizeDisplay(raw))
	}
}

func (s *Session) appendSafeControlEntry(kind, safe string) {
	s.ctlBuf.Append(kind, text.StripANSI(safe), safe, time.Now())
}

func (s *Session) controlSeq() uint64 {
	if s.ctlBuf == nil {
		return 0
	}
	return s.ctlBuf.CurrentSeq()
}
