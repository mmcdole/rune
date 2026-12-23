// Package session owns the client event loop, Lua engine lifecycle, and connection state.
package session

import (
	"context"
	"sync"
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/lua"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/storage"
	"github.com/mmcdole/rune/timer"
	"github.com/mmcdole/rune/ui"
)

// Network is the connection layer Session drives. In production this
// is *network.TCPClient; tests substitute a mock so the event loop
// can be exercised without sockets.
type Network interface {
	BeginConnect(connectionID uint64)
	Connect(ctx context.Context, address string, connectionID uint64) error
	Disconnect()
	SendLine(connectionID uint64, line string) error
	SendFrame(connectionID uint64, frame []byte) error
	Inbound() <-chan network.Inbound
}

var _ Network = (*network.TCPClient)(nil)

// Config holds startup settings for a Session.
type Config struct {
	ConfigDir       string // Directory for the user's files (init.lua, store.json, worlds.json)
	StateDir        string // Directory for files Rune writes while running (logs, ctl); empty: ConfigDir
	ConnectTarget   string // CLI connect target (world, host port, or address)
	ControlName     string // Opt-in local IPC control socket name (--control); empty disables IPC
	ControlReadOnly bool   // Reject IPC send requests (--control-readonly)
}

// Session owns the client and Lua VM. After startup only the event loop
// mutates their state. Workers post typed results back to the loop.
type Session struct {
	config Config
	net    Network
	ui     ui.UI
	engine *lua.Engine
	timer  *timer.Service

	// Run owns the lifetime of the event loop and all I/O workers.
	ctx           context.Context
	cancel        context.CancelFunc
	loopDone      chan struct{}
	workers       sync.WaitGroup
	sessionEvents chan sessionEvent
	timerEvents   chan timer.Event

	// Lua and presentation
	started       bool // the first successful script load completed startup
	reloadPending bool
	presentation  presentationState

	// Connection and server output
	clientState   lua.ClientState
	connectionID  uint64 // rejects work from retired connections
	protocol      *network.Protocol
	outputSize    ui.OutputSizeChangedMsg
	outputSettled *time.Timer // fires once outputSize stops changing
	partialLine   partialLineBuffer
	prompt        promptOverlay
	activeBatch   *inboundBatch // lets reentrant sends wait for the final prompt rewrite

	draft   draftState
	history []input.Submission

	store     *storage.Store
	worlds    *storage.Store
	storeErrs []error // reported at boot
	profiles  *storage.Profiles
	log       *storage.Log
	update    updatePolicy
	control   *ctl.Server
	ctlBuf    *ctl.OutputBuffer
}

const outputSettleTime = 300 * time.Millisecond

// New prepares a session without starting any goroutines.
func New(net Network, display ui.UI, cfg Config) *Session {
	if cfg.StateDir == "" {
		cfg.StateDir = cfg.ConfigDir
	}

	timerEvents := make(chan timer.Event, 256)
	s := &Session{
		config:        cfg,
		net:           net,
		ui:            display,
		timer:         timer.NewService(timerEvents),
		timerEvents:   timerEvents,
		sessionEvents: make(chan sessionEvent, 256),
		loopDone:      make(chan struct{}),
		protocol:      network.NewProtocol(0, 0),
		outputSettled: time.NewTimer(outputSettleTime),
		prompt:        newPromptOverlay(display),
		log:           storage.NewLog(cfg.StateDir),
		profiles:      storage.NewProfiles(cfg.StateDir),
	}
	s.outputSettled.Stop()
	if cfg.ControlName != "" {
		s.ctlBuf = ctl.NewOutputBuffer(ctl.DefaultBufferCapacity)
	}
	var storeErr, worldsErr error
	s.store, storeErr = storage.OpenStore(cfg.ConfigDir)
	s.worlds, worldsErr = storage.OpenWorlds(cfg.ConfigDir, s.store)
	s.storeErrs = []error{storeErr, worldsErr}
	s.engine = lua.NewEngine(luaHost{s})
	s.engine.RegisterDirectories(cfg.ConfigDir, cfg.StateDir)

	return s
}

// Run manages the UI and event loop. When either exits,
// Run stops the other and waits for both before releasing resources.
func (s *Session) Run(ctx context.Context) error {
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer s.shutdown()

	if s.ctx.Err() != nil {
		return nil
	}
	if err := s.openControlSocket(); err != nil {
		return err
	}

	go s.runEventLoop()
	err := s.ui.Run()

	s.cancel()
	<-s.loopDone
	return err
}

// runEventLoop owns Lua from the first startup script through the last event.
func (s *Session) runEventLoop() {
	defer close(s.loopDone)
	if s.ctlBuf != nil {
		defer s.ctlBuf.CloseAll()
	}
	defer s.ui.Quit()

	if s.ctx.Err() != nil {
		return
	}
	s.startup()
	if s.ctx.Err() != nil {
		return
	}

	if s.control != nil {
		s.control.Start()
	}
	s.processEvents()
}

func (s *Session) shutdown() {
	if s.control != nil {
		s.control.Close()
	}
	s.cancel()
	s.net.Disconnect()
	s.workers.Wait()
	s.engine.Close()
	s.timer.Stop()
	s.log.Stop()
	s.ui.Quit()
}

// processEvents serializes all calls into Lua. Each channel preserves enqueue order.
func (s *Session) processEvents() {
	uiEvents, networkEvents := s.ui.Events(), s.net.Inbound()
	barTicker := time.NewTicker(250 * time.Millisecond)
	defer barTicker.Stop()
	for s.ctx.Err() == nil {
		s.applyPendingReload()
		if s.ctx.Err() != nil {
			return // Reload scripts can call rune.quit.
		}

		// Give queued UI events priority so server floods don't delay typing.
		// Otherwise, wait for any source, including new UI events.
		select {
		case event := <-uiEvents:
			s.handleUIEvent(event)
			continue
		default:
		}

		select {
		case <-s.ctx.Done():
			return
		case event := <-uiEvents:
			s.handleUIEvent(event)
		case event := <-networkEvents:
			s.handleNetworkEvent(event)
		case event := <-s.sessionEvents:
			s.handleSessionEvent(event)
		case event := <-s.timerEvents:
			s.handleTimerEvent(event)
		case <-s.outputSettled.C:
			s.reportOutputSize()
		case <-barTicker.C:
			s.handleBarTick()
		}
	}
}

// Each handler flushes once, after all callbacks for its event have run.
func (s *Session) handleUIEvent(event ui.UIEvent) {
	defer s.flushPresentation()
	switch event := event.(type) {
	case ui.InputSubmittedMsg:
		s.submit(event)
	case ui.OpenEditorMsg:
		if result, ok := s.ui.OpenEditor(event.Text); ok {
			s.setInput(result, nil)
		}
	case ui.ExecuteBindMsg:
		s.engine.HandleKeyBind(string(event))
	case ui.WindowSizeChangedMsg:
		s.resize(event.Width, event.Height)
	case ui.OutputSizeChangedMsg:
		s.resizeOutput(event)
	case ui.ScrollStateChangedMsg:
		s.clientState.Scrolled = event.Scrolled
		s.clientState.ScrollLines = event.NewLines
		s.publishClientState()
	case ui.SearchStateChangedMsg:
		s.clientState.SearchActive = bool(event)
		s.publishClientState()
	case ui.PickerSelectMsg:
		s.engine.OnPickerResult(event.CallbackID, event.Value, event.Accepted)
	case ui.InputChangedMsg:
		if s.applyUIDraft(event.Rev, event.Text, input.RuneCursorToByte(event.Text, event.Cursor)) {
			s.engine.NotifyDraftChanged(event.Text)
		}
	case ui.CursorMovedMsg:
		if event.Rev != s.draft.rev {
			return
		}
		s.draft.cursor = input.RuneCursorToByte(s.draft.text, event.Cursor)
	}
}

// sessionEvent carries a worker result or a control request. Both share
// one queue so the loop handles them in the order they were enqueued.
type sessionEvent interface {
	sessionEvent()
}

func (s *Session) handleSessionEvent(event sessionEvent) {
	defer s.flushPresentation()
	switch event := event.(type) {
	case connectFailed:
		if event.connectionID == s.connectionID {
			s.engine.NotifyError(event.err.Error())
		}
	case httpFinished:
		s.engine.OnHTTPResult(event.callbackID, event.response, event.errorText)
	case ctlStatusReq:
		s.handleControlStatus(event)
	case ctlSendReq:
		s.handleControlSend(event)
	case ctlOutputReq:
		s.handleControlOutput(event)
	case ctlFollowReq:
		s.handleControlFollow(event)
	case ctlUnsubscribe:
		s.handleControlUnsubscribe(event)
	}
}

func (s *Session) handleTimerEvent(evt timer.Event) {
	defer s.flushPresentation()
	s.engine.OnTimer(evt.ID)
}

// handleBarTick re-renders bars, whose content may depend on time.
func (s *Session) handleBarTick() {
	defer s.flushPresentation()
	s.presentation.barsDirty = true
}

// Reject late results even when the queue has space. Cancellation also
// releases workers already blocked on a full queue.
func (s *Session) postSessionEvent(event sessionEvent) bool {
	if s.ctx.Err() != nil {
		return false
	}
	select {
	case <-s.ctx.Done():
		return false
	case s.sessionEvents <- event:
		return true
	}
}
