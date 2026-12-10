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

// Control socket internal events. HTTP handler goroutines post these typed
// requests onto Session.internalEvents and await the buffered reply channel so
// all Session and Lua state reads/mutations stay serialized on the event loop.

type ctlStatusReply struct {
	status ctl.Status
}

type ctlStatusReq struct {
	reply chan ctlStatusReply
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

type ctlOutputReply struct {
	entries []ctl.Entry
}

type ctlOutputReq struct {
	query ctl.OutputQuery
	reply chan ctlOutputReply
}

func (ctlOutputReq) isInternalEvent() {}

type ctlFollowReply struct {
	backlog []ctl.Entry
	id      uint64
	stream  <-chan ctl.Entry
}

type ctlFollowReq struct {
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
	s   *Session
	ctx context.Context
}

var _ ctl.Backend = ctlBackend{}

func (b ctlBackend) post(reqCtx context.Context, ev internalEvent) error {
	if b.ctx.Err() != nil {
		return ctl.ErrSessionClosed
	}
	if reqCtx.Err() != nil {
		return reqCtx.Err()
	}
	select {
	case b.s.internalEvents <- ev:
		return nil
	case <-b.ctx.Done():
		return ctl.ErrSessionClosed
	case <-reqCtx.Done():
		return reqCtx.Err()
	}
}

func awaitReply[T any](reqCtx, sessionCtx context.Context, reply <-chan T) (T, error) {
	var zero T
	// Check reply first so a command that stops the session (e.g. /quit)
	// still delivers its response if already ready.
	select {
	case res := <-reply:
		return res, nil
	default:
	}
	select {
	case res := <-reply:
		return res, nil
	case <-sessionCtx.Done():
		select {
		case res := <-reply:
			return res, nil
		default:
			return zero, ctl.ErrSessionClosed
		}
	case <-reqCtx.Done():
		return zero, reqCtx.Err()
	}
}

func (b ctlBackend) Status(ctx context.Context) (ctl.Status, error) {
	reply := make(chan ctlStatusReply, 1)
	if err := b.post(ctx, ctlStatusReq{reply: reply}); err != nil {
		return ctl.Status{}, err
	}
	res, err := awaitReply(ctx, b.ctx, reply)
	if err != nil {
		return ctl.Status{}, err
	}
	return res.status, nil
}

func (b ctlBackend) Send(ctx context.Context, req ctl.SendRequest) (ctl.SendResponse, error) {
	reply := make(chan ctlSendReply, 1)
	if err := b.post(ctx, ctlSendReq{req: req, reply: reply}); err != nil {
		return ctl.SendResponse{}, err
	}
	res, err := awaitReply(ctx, b.ctx, reply)
	if err != nil {
		return ctl.SendResponse{}, err
	}
	return res.resp, res.err
}

func (b ctlBackend) Output(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, error) {
	reply := make(chan ctlOutputReply, 1)
	if err := b.post(ctx, ctlOutputReq{query: q, reply: reply}); err != nil {
		return nil, err
	}
	res, err := awaitReply(ctx, b.ctx, reply)
	if err != nil {
		return nil, err
	}
	return res.entries, nil
}

func (b ctlBackend) Follow(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, <-chan ctl.Entry, func(), error) {
	reply := make(chan ctlFollowReply, 1)
	if err := b.post(ctx, ctlFollowReq{query: q, reply: reply}); err != nil {
		return nil, nil, nil, err
	}
	res, err := awaitReply(ctx, b.ctx, reply)
	if err != nil {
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
	req.reply <- ctlStatusReply{
		status: ctl.Status{
			Name:      s.config.ControlName,
			PID:       os.Getpid(),
			Connected: s.clientState.Connected,
			Address:   s.clientState.Address,
			TLS:       s.clientState.Connected && network.IsTLSAddress(s.clientState.Address),
			ReadOnly:  s.config.ControlReadOnly,
			Prompt:    s.currentPrompt(),
			Seq:       s.controlSeq(),
		},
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
		s.finishPartialLine()
		for _, line := range req.req.Lines {
			hidden := !s.protocol.LocalEchoEnabled()
			if err := s.send(line); err != nil {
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
	defer func() {
		if err := finish(executionErr); err != nil {
			s.ui.Print(text.Red("[Error] " + err.Error()))
		}
	}()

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
		if err := s.engine.ExecuteInputLine(line, hidden); err != nil {
			executionErr = fmt.Errorf("input line %d: %w", index+1, err)
			break
		}
	}

	if executionErr != nil {
		req.reply <- ctlSendReply{err: executionErr}
		return
	}
	req.reply <- ctlSendReply{resp: ctl.SendResponse{Seq: s.controlSeq()}}
}

func (s *Session) handleControlOutput(req ctlOutputReq) {
	if s.ctlBuf == nil {
		req.reply <- ctlOutputReply{entries: []ctl.Entry{}}
		return
	}
	req.reply <- ctlOutputReply{entries: s.ctlBuf.Query(req.query)}
}

func (s *Session) handleControlFollow(req ctlFollowReq) {
	if s.ctlBuf == nil {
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

func (s *Session) echoControlSend(line string) {
	visible := text.VisualizeTerminalControls(line, true)
	s.ui.Print(text.SanitizeDisplay(text.Green("[ipc] >>> " + visible)))
	s.logWrite("[ipc] >>> " + text.StripANSI(visible))
	s.recordControlEntry(ctl.KindSend, text.StripANSI(line), line)
}

func (s *Session) recordControlEntry(kind, clean, raw string) {
	if s.ctlBuf == nil {
		return
	}
	s.ctlBuf.Append(kind, clean, raw, time.Now())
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
