// Package session owns the client event loop, Lua engine lifecycle, and connection state.
package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

// Session owns application and Lua state. Its event loop serializes all access
// to that state, while network, UI, timer, and background I/O remain adapters.
// An unexported luaHost adapter exposes host operations to lua.Engine.
type Session struct {
	// Dependencies and configuration
	net    Network
	ui     ui.UI
	timer  *timer.Service
	config Config

	// Lua runtime
	engine *lua.Engine

	// Event sources and background-work lifetime
	// internalEvents carries typed outcomes from Session-owned asynchronous
	// work back to the event loop. Only the event loop applies them to Session
	// or Lua state.
	internalEvents chan internalEvent
	timerEvents    chan timer.Event
	// One stale flag per UI snapshot, set during an event and cleared by
	// flushPresentation when it publishes that snapshot.
	reloadPending        bool      // set by Reload; applied after the current event
	uiConfig             ui.Config // the settings the UI has; zero matches its start state
	bindsDirty           bool
	layoutDirty          bool
	barsDirty            bool
	backgroundCtx        context.Context
	cancelBackgroundWork context.CancelFunc
	backgroundWork       sync.WaitGroup // dial and HTTP workers; only Session starts work

	// Client and connection state
	clientState  lua.ClientState
	connectionID uint64            // Rejects work from previous connections
	protocol     *network.Protocol // Session-confined Telnet state

	// Input and history
	currentInput   string // Tracked so Lua can query via rune.input.get()
	currentCursor  int    // Zero-based UTF-8 byte offset exposed to Lua
	inputRev       uint64 // last Session edit, including cursor moves
	inputTextRev   uint64 // last Session text replacement
	pushedCursor   int    // rune position sent to the editor by setInputCursor
	historyEntries []input.Submission

	// Inbound text and its display lifecycle.
	// activeBatch is set only while one event batch is being applied, so a
	// re-entrant Send can defer its partial-line finish until the batch's
	// prompt callbacks have installed their final rewrite or gag.
	partialLine partialLineBuffer
	prompt      promptOverlay
	activeBatch *eventBatchState

	// Durable state and active log
	store          *storage.Store
	profiles       *storage.Profiles
	log            *storage.Log
	storeLoadErr   error // diagnostic reported once, even across reloads
	updateCheckRan bool
	update         updatePolicy

	// Local IPC control socket (opt-in via Config.ControlName)
	ctlBuf    *ctl.OutputBuffer
	ctlServer *ctl.Server
}

// internalEvent is a typed message produced by Session-owned asynchronous or
// deferred work. It carries data, never code: Session applies every result on
// its event loop so only that goroutine mutates application and Lua state.
type internalEvent interface {
	isInternalEvent()
}

type connectFinished struct {
	connectionID uint64
	address      string
	err          error
}

func (connectFinished) isInternalEvent() {}

type httpFinished struct {
	callbackID int
	response   *lua.HTTPResponse
	errorText  string
}

func (httpFinished) isInternalEvent() {}

// New creates a new Session. It is passive - no goroutines start here.
func New(net Network, uiInstance ui.UI, cfg Config) *Session {
	timerEvents := make(chan timer.Event, 256)
	// Run replaces this context with one scoped to its caller; it exists so
	// the fields are usable in tests that never call Run.
	backgroundCtx, cancelBackgroundWork := context.WithCancel(context.Background())
	// Callers that give only a config directory (tests passing a temp dir)
	// keep everything Rune writes inside it.
	if cfg.StateDir == "" {
		cfg.StateDir = cfg.ConfigDir
	}

	s := &Session{
		net:                  net,
		ui:                   uiInstance,
		timer:                timer.NewService(timerEvents),
		timerEvents:          timerEvents,
		internalEvents:       make(chan internalEvent, 256),
		backgroundCtx:        backgroundCtx,
		cancelBackgroundWork: cancelBackgroundWork,
		config:               cfg,
		prompt:               newPromptOverlay(uiInstance),
	}
	if cfg.ControlName != "" {
		s.ctlBuf = ctl.NewOutputBuffer(ctl.DefaultBufferCapacity)
	}
	s.protocol = network.NewProtocol(0, 0)

	s.store, s.storeLoadErr = storage.OpenStore(cfg.ConfigDir)
	s.log = storage.NewLog(cfg.StateDir)
	s.profiles = storage.NewProfiles(cfg.StateDir)
	s.engine = lua.NewEngine(luaHost{s})
	s.engine.RegisterDirectories(cfg.ConfigDir, cfg.StateDir)

	return s
}

// Run starts the session and blocks until exit and background I/O cleanup.
func (s *Session) Run(ctx context.Context) error {
	// The event loop and its asynchronous producers share the caller's lifetime.
	s.cancelBackgroundWork()
	s.backgroundWork.Wait()
	ctx, cancel := context.WithCancel(ctx)
	s.backgroundCtx = ctx
	s.cancelBackgroundWork = cancel

	defer func() {
		cancel()
		if s.ctlServer != nil {
			_ = s.ctlServer.Close()
			s.ctlServer = nil
		}
		s.net.Disconnect()
		// The event loop has stopped, so no more workers can be started.
		s.backgroundWork.Wait()
		s.engine.Close()
		s.timer.Stop()
		s.log.Stop()
		s.ui.Quit()
	}()

	eventLoopDone := make(chan struct{})

	// Bind the opt-in control socket before starting the TUI so invalid names
	// or live duplicate sessions fail immediately without grabbing the terminal.
	if s.config.ControlName != "" {
		srv, err := ctl.Listen(s.config.StateDir, s.config.ControlName, ctlBackend{
			s:        s,
			ctx:      ctx,
			loopDone: eventLoopDone,
		})
		if err != nil {
			return err
		}
		s.ctlServer = srv
	}

	if err := s.startup(); err != nil {
		s.printLocal(text.Red(fmt.Sprintf("[System] Boot Error: %v", err)))
	}

	go func() {
		defer func() {
			if s.ctlBuf != nil {
				s.ctlBuf.CloseAll()
			}
			close(eventLoopDone)
		}()
		s.processEvents(ctx)
		s.ui.Quit() // Parent cancellation must also unblock ui.Run.
	}()

	if s.ctlServer != nil {
		s.ctlServer.Start()
	}

	err := s.ui.Run()

	// Join the event loop before the deferred engine.Close tears down
	// the Lua state: processEvents may be mid-call into the VM. UI
	// sends are no-ops after Run returns, and Lua execution is bounded
	// by the engine watchdog, so this cannot block indefinitely.
	cancel()
	<-eventLoopDone

	return err
}

// startup boots the first VM as one presentation transaction, like the event
// handlers that run afterwards. A /reload boots inside applyPendingReload,
// which flushes the same way.
func (s *Session) startup() error {
	defer s.flushPresentation()
	return s.boot()
}

// boot loads the VM state.
func (s *Session) boot() error {
	if s.storeLoadErr != nil {
		s.printLocal(text.Red("[System] " + s.storeLoadErr.Error()))
		s.storeLoadErr = nil
	}
	if err := s.engine.Init(); err != nil {
		return err
	}
	// A rebuilt VM always republishes every snapshot, even one no script
	// changed, and even if the rest of boot fails.
	s.bindsDirty = true
	s.layoutDirty = true
	s.barsDirty = true
	// A rebuilt VM starts from default state; restore the live client
	// state before any script runs so init.lua reads real dimensions
	// and connection status from rune.state. No hook fires for this -
	// scripts apply their initial layout from state, not from a
	// synthetic resize event.
	s.engine.UpdateState(s.clientState)
	if err := s.engine.LoadCore(); err != nil {
		return err
	}
	// User scripts must never abort boot: a syntax error in a new
	// user's first init.lua would otherwise skip the ready hook and
	// the binds/layout push, leaving a half-dead client. Each failure
	// is reported individually and the rest of boot proceeds.
	s.loadUserScript()
	s.engine.NotifyReady()
	s.checkUpdatesAtStartup()

	// CLI connect target: routed through the /connect command so a
	// world name, "host port", or address all resolve identically.
	// Consumed on the first boot only - /reload must not reconnect.
	if s.config.ConnectTarget != "" {
		target := s.config.ConnectTarget
		s.config.ConnectTarget = ""
		if err := s.engine.ExecuteInputLine(input.Line{Text: "/connect " + target, Mode: input.ModeCommand}, false); err != nil {
			s.printLocal(text.Red("[Error] " + err.Error()))
		}
	}
	return nil
}

// loadUserScript loads init.lua. A failure never propagates: the client must come
// up fully functional (binds, bars, ready hook) around a broken user
// script, so the user can fix it and /reload.
func (s *Session) loadUserScript() {
	initPath := filepath.Join(s.config.ConfigDir, "init.lua")
	if _, err := os.Stat(initPath); err == nil {
		if err := s.engine.DoFile(initPath); err != nil {
			// Printed directly (not via the "error" hook) so it is visible even
			// when the failed script broke the hook system.
			s.printLocal(text.Red(fmt.Sprintf("[Script Error] init.lua: %v", err)))
			s.printLocal(text.Red("  the rest of the client loaded normally - fix the script and /reload"))
		}
	}
}

// requestReload marks a VM reload pending so the event loop rebuilds once the
// current event finishes. Several requests in one event rebuild once.
func (s *Session) requestReload() {
	if s.reloadPending {
		return
	}
	s.reloadPending = true
	s.engine.NotifyReloading()
}

// applyPendingReload rebuilds the VM as its own presentation transaction.
func (s *Session) applyPendingReload() {
	if !s.reloadPending {
		return
	}
	defer s.flushPresentation()
	s.reloadPending = false
	if err := s.boot(); err != nil {
		s.printLocal(text.Red(fmt.Sprintf("Reload Failed: %v", err)))
	} else {
		s.engine.NotifyReloaded()
	}
}

// processEvents is the complete inventory of work that may mutate Session or
// call Lua. UI events share one FIFO lane; ordering between independent lanes
// is otherwise unspecified. Pending UI events are handled before any other
// lane: during a server flood the inbound lane is always ready, and a fair
// select would make every keystroke and submitted command wait behind output
// batches. UI events arrive at human rate, so they cannot starve the network.
// A reload requested during an event runs before the next one.
func (s *Session) processEvents(ctx context.Context) {
	barTicker := time.NewTicker(250 * time.Millisecond)
	defer barTicker.Stop()
	for ctx.Err() == nil {
		s.applyPendingReload()

		select {
		case event := <-s.ui.Events():
			s.handleUIEvent(event)
			continue
		default:
		}

		select {
		case <-ctx.Done():
			return
		case event := <-s.internalEvents:
			s.handleInternalEvent(event)
		case inbound := <-s.net.Inbound():
			s.handleInbound(inbound)
		case evt := <-s.timerEvents:
			s.handleTimer(evt)
		case <-barTicker.C:
			s.handleBarTick()
		case event := <-s.ui.Events():
			s.handleUIEvent(event)
		}
	}
}

// Every handler below is one presentation transaction: Lua may change binds,
// layout, or bars any number of times inside it, and the deferred flush
// publishes each changed snapshot once when the handler returns.

// handleUIEvent applies one accepted UI action or state observation.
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
		s.clientState.Width = event.Width
		s.clientState.Height = event.Height
		if frame := s.protocol.SetWindowSize(event.Width, event.Height); len(frame) > 0 {
			_ = s.net.SendFrame(s.connectionID, frame)
		}
		// State first, then the hook: handlers observe matching rune.state
		// values, and a layout or bar change they make lands in the flush
		// that ends this resize event.
		s.publishClientState()
		s.engine.NotifyWindowSizeChanged(event.Width, event.Height)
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
		if event.Rev != s.inputRev {
			return
		}
		s.currentCursor = input.RuneCursorToByte(s.currentInput, event.Cursor)
	}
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
	s.barsDirty = true
}

// applyUIDraft mirrors a UI edit unless Session has since replaced the text.
// A cursor-only push still applies to the incoming text. Use the same rune
// position the editor received, even if the byte offset changes.
func (s *Session) applyUIDraft(rev uint64, text string, cursor int) bool {
	if rev < s.inputTextRev {
		return false
	}
	if rev < s.inputRev {
		cursor = input.RuneCursorToByte(text, s.pushedCursor)
	}
	s.currentInput = text
	s.currentCursor = cursor
	return true
}

// setInput applies an ordinary edit unless history supplies an explicit mode.
// Even equal text can reset the cursor or change the mode.
func (s *Session) setInput(text string, mode *input.SubmissionMode) {
	text = input.NormalizeDraftText(text)
	changed := text != s.currentInput
	s.inputRev++
	s.inputTextRev = s.inputRev
	s.currentInput = text
	s.currentCursor = len(text)
	if mode == nil {
		s.ui.SetInput(text, s.inputRev)
	} else {
		s.ui.SetInputSubmission(input.Submission{Text: text, Mode: *mode}, s.inputRev)
	}
	// An observer can replace the draft again before this call returns.
	if changed {
		s.engine.NotifyDraftChanged(text)
	}
}

// setInputCursor clamps a UTF-8 byte offset from Lua and forwards the
// corresponding rune offset to the UI.
func (s *Session) setInputCursor(pos int) {
	pos = input.ClampByteCursor(s.currentInput, pos)
	s.currentCursor = pos
	s.inputRev++
	s.pushedCursor = input.ByteCursorToRune(s.currentInput, pos)
	s.ui.SetInputCursor(s.pushedCursor, s.inputRev)
}

// postInternalEvent returns false instead of stranding a producer after its
// Session lifetime has ended. The up-front Err check makes cancellation
// deterministic: without it, a cancelled context racing a writable queue may
// still enqueue the event.
func (s *Session) postInternalEvent(ctx context.Context, event internalEvent) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case s.internalEvents <- event:
		return true
	}
}
