package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/text"
)

const defaultControlPromptDelay = 50 * time.Millisecond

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
	id      uint64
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

// ctlBackend adapts *Session to ctl.Backend without exporting IPC methods on
// Session.
type ctlBackend struct {
	s        *Session
	ctx      context.Context
	loopDone <-chan struct{}
}

var _ ctl.Backend = ctlBackend{}

// call posts a typed request onto Session.internalEvents and awaits its single
// buffered reply. Awaiting loopDone (rather than sessionCtx) lets an in-flight
// handler such as /quit cancel sessionCtx while still finishing and delivering
// its reply before processEvents exits.
func call[T any](reqCtx, sessionCtx context.Context, loopDone <-chan struct{}, events chan<- internalEvent, makeReq func(chan T) internalEvent) (T, chan T, error) {
	var zero T
	if sessionCtx.Err() != nil {
		return zero, nil, ctl.ErrSessionClosed
	}
	if reqCtx.Err() != nil {
		return zero, nil, reqCtx.Err()
	}
	reply := make(chan T, 1)
	select {
	case events <- makeReq(reply):
	case <-sessionCtx.Done():
		return zero, nil, ctl.ErrSessionClosed
	case <-loopDone:
		return zero, nil, ctl.ErrSessionClosed
	case <-reqCtx.Done():
		return zero, nil, reqCtx.Err()
	}

	select {
	case res := <-reply:
		return res, reply, nil
	case <-loopDone:
		select {
		case res := <-reply:
			return res, reply, nil
		default:
			return zero, reply, ctl.ErrSessionClosed
		}
	case <-reqCtx.Done():
		return zero, reply, reqCtx.Err()
	}
}

func (b ctlBackend) Status(ctx context.Context) (ctl.Status, error) {
	st, _, err := call(ctx, b.ctx, b.loopDone, b.s.internalEvents, func(ch chan ctl.Status) internalEvent {
		return ctlStatusReq{reply: ch}
	})
	return st, err
}

func (b ctlBackend) Send(ctx context.Context, req ctl.SendRequest) (ctl.SendResponse, error) {
	res, _, err := call(ctx, b.ctx, b.loopDone, b.s.internalEvents, func(ch chan ctlSendReply) internalEvent {
		return ctlSendReq{req: req, reply: ch}
	})
	if err != nil {
		return ctl.SendResponse{}, err
	}
	return res.resp, res.err
}

func (b ctlBackend) Output(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, error) {
	entries, _, err := call(ctx, b.ctx, b.loopDone, b.s.internalEvents, func(ch chan []ctl.Entry) internalEvent {
		return ctlOutputReq{query: q, reply: ch}
	})
	return entries, err
}

func (b ctlBackend) Follow(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, <-chan ctl.Entry, func(), error) {
	res, reply, err := call(ctx, b.ctx, b.loopDone, b.s.internalEvents, func(ch chan ctlFollowReply) internalEvent {
		return ctlFollowReq{ctx: ctx, query: q, reply: ch}
	})
	if err != nil {
		if reply != nil {
			// If the request was already enqueued and subscribed just as ctx
			// cancelled, drain its reply and unsubscribe so no subscriber leaks.
			go func() {
				select {
				case late := <-reply:
					if late.id != 0 {
						b.s.postInternalEvent(b.ctx, ctlUnsubscribe{id: late.id})
					}
				case <-b.ctx.Done():
				}
			}()
		}
		return nil, nil, nil, err
	}
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			if res.id == 0 {
				return
			}
			b.s.postInternalEvent(b.ctx, ctlUnsubscribe{id: res.id})
		})
	}
	return res.backlog, res.stream, unsub, nil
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
		Prompt:    s.currentPrompt(),
		Seq:       s.controlSeq(),
	}
}

func (s *Session) handleControlSend(req ctlSendReq) {
	if s.config.ControlReadOnly {
		req.reply <- ctlSendReply{err: ctl.ErrReadOnly}
		return
	}
	if len(req.req.Lines) == 0 {
		req.reply <- ctlSendReply{err: fmt.Errorf("%w: lines must not be empty", ctl.ErrInvalidRequest)}
		return
	}

	if req.req.Raw {
		if !s.clientState.Connected {
			req.reply <- ctlSendReply{err: ctl.ErrNotConnected}
			return
		}
		for _, line := range req.req.Lines {
			hidden := !s.protocol.LocalEchoEnabled()
			if err := s.send(line); err != nil {
				if !s.clientState.Connected || err.Error() == "not connected" {
					err = ctl.ErrNotConnected
				}
				req.reply <- ctlSendReply{err: err}
				return
			}
			if !hidden {
				s.echoControlSend(line)
			}
		}
		req.reply <- ctlSendReply{resp: ctl.SendResponse{Seq: s.controlSeq()}}
		return
	}

	for _, authored := range req.req.Lines {
		if !input.ValidCommandText(authored) {
			req.reply <- ctlSendReply{err: fmt.Errorf("%w: invalid command text", ctl.ErrInvalidRequest)}
			return
		}
	}

	s.finishPartialLine()

	finish := s.engine.BeginExecution()
	var executionErr error
	cursorSeq := s.controlSeq()
	cursorCaptured := false

	for index, authored := range req.req.Lines {
		if s.backgroundCtx.Err() != nil {
			break
		}
		hidden := !s.protocol.LocalEchoEnabled()
		line, keep, err := s.engine.ProcessSubmittedLine(input.Line{Text: authored, Mode: input.ModeCommand}, hidden)
		if err != nil {
			err = fmt.Errorf("input line %d: %w", index+1, err)
			if errors.Is(err, context.DeadlineExceeded) {
				executionErr = err
				break
			}
			s.engine.NotifyError(err.Error())
			continue
		}
		if !keep {
			continue
		}
		if !hidden {
			s.echoControlSend(line.Text)
		}
		// Capture the cursor right before the first line executes so callers
		// using --since <seq> see synchronous local output (e.g. /lua) and
		// async server output without seeing the echoed send itself.
		if !cursorCaptured {
			cursorSeq = s.controlSeq()
			cursorCaptured = true
		}
		if err := s.engine.ExecuteInputLine(line, hidden); err != nil {
			executionErr = fmt.Errorf("input line %d: %w", index+1, err)
			break
		}
	}

	if err := finish(executionErr); err != nil {
		s.printLocal(text.Red("[Error] " + err.Error()))
		if executionErr == nil {
			executionErr = err
		}
	}
	if executionErr != nil {
		req.reply <- ctlSendReply{err: executionErr}
		return
	}
	req.reply <- ctlSendReply{resp: ctl.SendResponse{Seq: cursorSeq}}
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
	req.reply <- ctlFollowReply{backlog: backlog, id: id, stream: ch}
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
	s.recordControlEntry(ctl.KindLocal, safe)
}

func (s *Session) echoControlSend(line string) {
	visible := text.VisualizeTerminalControls(line, true)
	s.ui.Print(text.SanitizeDisplay(text.Green("[ipc] >>> " + visible)))
	s.logWrite("[ipc] >>> " + visible)
	s.recordControlEntry(ctl.KindSend, line)
}

func (s *Session) recordControlEntry(kind, raw string) {
	if s.ctlBuf == nil {
		return
	}
	safeRaw := text.SanitizeDisplay(raw)
	s.ctlBuf.Append(kind, text.StripANSI(safeRaw), safeRaw, time.Now())
}

func (s *Session) armControlPromptTimer() {
	if s.ctlBuf == nil {
		return
	}
	s.stopControlPromptTimer()
	delay := s.ctlPromptDelay
	if delay <= 0 {
		delay = defaultControlPromptDelay
	}
	s.ctlPromptTimer = time.NewTimer(delay)
	s.ctlPromptTimerC = s.ctlPromptTimer.C
}

func (s *Session) stopControlPromptTimer() {
	if s.ctlPromptTimer != nil {
		s.ctlPromptTimer.Stop()
		s.ctlPromptTimer = nil
	}
	s.ctlPromptTimerC = nil
}

func (s *Session) handleControlPromptSettle() {
	s.stopControlPromptTimer()
	if s.prompt.active && !s.prompt.confirmed && !s.prompt.ctlRecorded {
		s.recordControlEntry(ctl.KindPrompt, s.prompt.raw)
		s.prompt.ctlRecorded = true
		s.prompt.ctlRecordedRaw = s.prompt.raw
	}
}

func (s *Session) controlSeq() uint64 {
	if s.ctlBuf == nil {
		return 0
	}
	return s.ctlBuf.CurrentSeq()
}

func (s *Session) currentPrompt() string {
	if !s.prompt.active {
		return ""
	}
	return s.prompt.rawClean
}
