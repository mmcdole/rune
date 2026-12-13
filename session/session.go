// Package session owns the client event loop, Lua engine lifecycle, and connection state.
package session

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/lua"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/storage"
	"github.com/mmcdole/rune/text"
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
	ConfigDir       string // Directory for the user's files (init.lua, store.json, worlds)
	StateDir        string // Directory for files Rune writes while running (logs, ctl); empty: ConfigDir
	ConnectTarget   string // CLI connect target (world, host port, or address)
	ControlName     string // Opt-in local IPC control socket name (--control); empty disables IPC
	ControlReadOnly bool   // Reject IPC send requests (--control-readonly)
}

// Session owns the client and Lua VM. After startup only the event loop
// mutates their state. Workers post results back as typed internal events.
type Session struct {
	config Config
	net    Network
	ui     ui.UI
	engine *lua.Engine
	timer  *timer.Service

	// Run owns the lifetime of the event loop and all I/O workers.
	ctx            context.Context
	cancel         context.CancelFunc
	workers        sync.WaitGroup
	internalEvents chan internalEvent
	timerEvents    chan timer.Event

	// Lua and presentation
	started       bool // the first successful script load completed startup
	reloadPending bool
	presentation  presentationState

	// Connection and server output
	clientState  lua.ClientState
	connectionID uint64 // rejects work from retired connections
	protocol     *network.Protocol
	partialLine  partialLineBuffer
	prompt       promptOverlay
	activeBatch  *eventBatchState // lets reentrant sends wait for the final prompt rewrite

	draft   draftState
	history []input.Submission

	store        *storage.Store
	storeLoadErr error
	profiles     *storage.Profiles
	log          *storage.Log
	update       updatePolicy
	ctlBuf       *ctl.OutputBuffer
}

// New prepares a session without starting any goroutines.
func New(net Network, display ui.UI, cfg Config) *Session {
	if cfg.StateDir == "" {
		cfg.StateDir = cfg.ConfigDir
	}

	timerEvents := make(chan timer.Event, 256)
	s := &Session{
		config:         cfg,
		net:            net,
		ui:             display,
		timer:          timer.NewService(timerEvents),
		timerEvents:    timerEvents,
		internalEvents: make(chan internalEvent, 256),
		protocol:       network.NewProtocol(0, 0),
		prompt:         newPromptOverlay(display),
		log:            storage.NewLog(cfg.StateDir),
		profiles:       storage.NewProfiles(cfg.StateDir),
	}
	if cfg.ControlName != "" {
		s.ctlBuf = ctl.NewOutputBuffer(ctl.DefaultBufferCapacity)
	}
	s.store, s.storeLoadErr = storage.OpenStore(cfg.ConfigDir)
	s.engine = lua.NewEngine(luaHost{s})
	s.engine.RegisterDirectories(cfg.ConfigDir, cfg.StateDir)

	return s
}

// Run starts a session once and waits for the UI, Lua and workers to stop.
func (s *Session) Run(ctx context.Context) error {
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer s.shutdown()
	if s.ctx.Err() != nil {
		return nil
	}

	// Report a duplicate control name in the shell before opening the UI.
	loopDone := make(chan struct{})
	server, err := s.listenControl(loopDone)
	if err != nil {
		return err
	}
	if server != nil {
		defer server.Close()
	}

	go s.runSession(server, loopDone)
	err = s.ui.Run()
	s.cancel()
	<-loopDone // Wait for the last Lua call before closing the VM.
	return err
}

// runSession owns Lua from the first startup script through the last event.
func (s *Session) runSession(server *ctl.Server, done chan<- struct{}) {
	defer close(done)
	if s.ctlBuf != nil {
		defer s.ctlBuf.CloseAll()
	}
	defer s.ui.Quit()

	if s.ctx.Err() != nil {
		return
	}
	// Quitting the UI frees a startup script blocked on a full output queue.
	stopBootQuit := context.AfterFunc(s.ctx, s.ui.Quit)
	if err := s.startup(); err != nil {
		s.printLocal(text.Red(fmt.Sprintf("[System] Boot Error: %v", err)))
	}
	// The Lua ready hook can change bindings. Enable input after the final flush.
	if display, ok := s.ui.(interface{ EnableInput() }); ok && s.ctx.Err() == nil {
		display.EnableInput()
	}
	// During normal use an editor must restore the terminal before the UI quits.
	stopBootQuit()
	if s.ctx.Err() != nil {
		return
	}
	if server != nil {
		server.Start()
	}
	s.processEvents()
}

func (s *Session) shutdown() {
	s.cancel()
	s.net.Disconnect()
	s.workers.Wait()
	s.engine.Close()
	s.timer.Stop()
	s.log.Stop()
	s.ui.Quit()
}

// processEvents serializes all calls into Lua. Prefer queued UI events so
// server floods cannot hold up typing. Other sources have no relative order.
func (s *Session) processEvents() {
	events, inbound := s.ui.Events(), s.net.Inbound()
	barTicker := time.NewTicker(250 * time.Millisecond)
	defer barTicker.Stop()
	for s.ctx.Err() == nil {
		s.applyPendingReload()
		if s.ctx.Err() != nil {
			return // Reload scripts can call rune.quit.
		}

		select {
		case event := <-events:
			s.handleUIEvent(event)
			continue
		default:
		}

		select {
		case <-s.ctx.Done():
			return
		case event := <-events:
			s.handleUIEvent(event)
		case msg := <-inbound:
			s.handleInbound(msg)
		case event := <-s.internalEvents:
			s.handleInternalEvent(event)
		case event := <-s.timerEvents:
			s.handleTimer(event)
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

// internalEvent carries data, never code, from workers and control requests.
type internalEvent interface {
	isInternalEvent()
}

func (s *Session) handleInternalEvent(event internalEvent) {
	defer s.flushPresentation()
	switch event := event.(type) {
	case connectFinished:
		s.handleConnectFinished(event)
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

func (s *Session) handleTimer(evt timer.Event) {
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
func (s *Session) postInternalEvent(event internalEvent) bool {
	if s.ctx.Err() != nil {
		return false
	}
	select {
	case <-s.ctx.Done():
		return false
	case s.internalEvents <- event:
		return true
	}
}
