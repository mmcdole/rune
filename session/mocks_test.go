package session

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/lua"
	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/ui"
)

// Telnet wire bytes used by Session tests (network keeps its constants unexported).
const (
	bIAC  byte = 255
	bSE   byte = 240
	bEOR  byte = 239
	bGA   byte = 249
	bSB   byte = 250
	bWILL byte = 251
	bWONT byte = 252
	bDO   byte = 253
	bDONT byte = 254

	optEcho byte = 1
	optGMCP byte = 201
)

// mockNetwork implements Network without sockets. Like TCPClient, it
// validates the connection ID on every send, so ordering bugs between hook
// dispatch and connection turnover fail here too.
type mockNetwork struct {
	frameErr error // returned by SendFrame when set

	mu              sync.Mutex
	sent            []string
	gmcpSent        []struct{ Package, Data string }
	connected       bool
	connectionID    uint64   // ID BeginConnect reserved; sends must carry it
	connectedTo     []string // every Connect address, in order
	inbound         chan network.Inbound
	parser          *network.Parser
	frames          [][]byte
	disconnectCalls int
}

var _ Network = (*mockNetwork)(nil)

func newMockNetwork() *mockNetwork {
	return &mockNetwork{
		inbound: make(chan network.Inbound, 64),
		parser:  network.NewParser(),
	}
}

func (m *mockNetwork) BeginConnect(connectionID uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connectionID = connectionID
	m.connected = false // the old socket is retired, like TCPClient
	m.parser = network.NewParser()
}

func (m *mockNetwork) Connect(ctx context.Context, address string, connectionID uint64) error {
	m.mu.Lock()
	if connectionID != m.connectionID {
		m.mu.Unlock()
		return context.Canceled // superseded dial
	}
	m.connected = true
	m.connectedTo = append(m.connectedTo, address)
	m.mu.Unlock()
	select {
	case m.inbound <- network.Inbound{Kind: network.InboundConnected, ConnectionID: connectionID, Address: address}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *mockNetwork) dialed() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.connectedTo...)
}

func (m *mockNetwork) Disconnect() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disconnectCalls++
	m.connected = false
	m.parser = network.NewParser()
}

func (m *mockNetwork) SendLine(connectionID uint64, data string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.connected || connectionID != m.connectionID {
		return network.ErrNotConnected
	}
	m.sent = append(m.sent, data)
	return nil
}

func (m *mockNetwork) SendFrame(connectionID uint64, frame []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.frameErr != nil {
		return m.frameErr
	}
	if !m.connected || connectionID != m.connectionID {
		return network.ErrNotConnected
	}
	m.frames = append(m.frames, append([]byte(nil), frame...))
	if len(frame) >= 5 && frame[0] == bIAC && frame[1] == bSB && frame[2] == optGMCP && frame[len(frame)-2] == bIAC && frame[len(frame)-1] == bSE {
		payload := string(frame[3 : len(frame)-2])
		pkg, data, _ := strings.Cut(payload, " ")
		m.gmcpSent = append(m.gmcpSent, struct{ Package, Data string }{pkg, data})
	}
	return nil
}

func (m *mockNetwork) Inbound() <-chan network.Inbound { return m.inbound }

func (m *mockNetwork) drainGMCPSent() []struct{ Package, Data string } {
	m.mu.Lock()
	defer m.mu.Unlock()
	sent := m.gmcpSent
	m.gmcpSent = nil
	return sent
}

func (m *mockNetwork) drainFrames() [][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	frames := make([][]byte, len(m.frames))
	for i, frame := range m.frames {
		frames[i] = append([]byte(nil), frame...)
	}
	m.frames = nil
	return frames
}

func (m *mockNetwork) drainSent() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	sent := m.sent
	m.sent = nil
	return sent
}

// mockUI implements ui.UI, capturing display calls.
type mockUI struct {
	quitOnce      sync.Once
	mu            sync.Mutex
	printed       []string
	displayEvents []string
	prompts       []string // every SetPrompt call, including clears
	submissions   []input.Submission
	inputCursor   []int
	bars          map[string]ui.BarContent // last UpdateBars payload
	barPushes     int                      // UpdateBars call count
	bindsPushed   input.Bindings           // last UpdateBinds payload
	bindPushes    int                      // UpdateBinds call count
	layoutPushes  int                      // UpdateLayout call count
	layout        ui.LayoutTree            // last UpdateLayout payload
	config        ui.Config                // last UpdateConfig payload
	configPushes  []ui.Config              // every UpdateConfig payload
	openEditorFn  func(string) (string, bool)
	events        chan ui.UIEvent
	done          chan struct{}
}

var _ ui.UI = (*mockUI)(nil)

func newMockUI() *mockUI {
	return &mockUI{
		events: make(chan ui.UIEvent, 64),
		done:   make(chan struct{}),
	}
}

func (m *mockUI) Run() error                { <-m.done; return nil }
func (m *mockUI) Quit()                     { m.quitOnce.Do(func() { close(m.done) }) }
func (m *mockUI) EnableInput()              {}
func (m *mockUI) Events() <-chan ui.UIEvent { return m.events }

func (m *mockUI) Print(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.printed = append(m.printed, text)
	m.displayEvents = append(m.displayEvents, "print:"+text)
}

func (m *mockUI) SetPrompt(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prompts = append(m.prompts, text)
	m.displayEvents = append(m.displayEvents, "prompt:"+text)
}

func (m *mockUI) CommitPrompt(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if text != "" {
		m.printed = append(m.printed, text)
	}
	m.prompts = append(m.prompts, "")
	m.displayEvents = append(m.displayEvents, "commit:"+text)
}

func (m *mockUI) SetInput(text string, rev uint64) {}

func (m *mockUI) SetInputSubmission(submission input.Submission, rev uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.submissions = append(m.submissions, submission)
}

func (m *mockUI) SetInputCursor(pos int, rev uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inputCursor = append(m.inputCursor, pos)
}

func (m *mockUI) OpenEditor(initial string) (string, bool) {
	if m.openEditorFn != nil {
		return m.openEditorFn(initial)
	}
	return "", false
}

func (m *mockUI) UpdateBars(content map[string]ui.BarContent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bars = content
	m.barPushes++
}

func (m *mockUI) UpdateBinds(keys input.Bindings) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bindsPushed = keys
	m.bindPushes++
}

func (m *mockUI) UpdateLayout(layout ui.LayoutTree) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.layout = layout
	m.layoutPushes++
}

func (m *mockUI) UpdateConfig(cfg ui.Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.config = cfg
	m.configPushes = append(m.configPushes, cfg)
}

func (m *mockUI) ShowPicker(opts ui.PickerOptions)                      {}
func (m *mockUI) ShowSearch(opts ui.SearchOptions)                      {}
func (m *mockUI) SetClipboard(text string)                              {}
func (m *mockUI) WritePane(name, text string)                           {}
func (m *mockUI) ReplacePane(name, text string)                         {}
func (m *mockUI) ClearPane(name string)                                 {}
func (m *mockUI) ScrollPane(name string, op ui.PaneScrollOp, lines int) {}

func (m *mockUI) pushedConfig() ui.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config
}

func (m *mockUI) drainConfigPushes() []ui.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	pushes := append([]ui.Config(nil), m.configPushes...)
	m.configPushes = nil
	return pushes
}

func (m *mockUI) drainBindPushes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.bindPushes
	m.bindPushes = 0
	return n
}

func (m *mockUI) drainLayoutPushes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.layoutPushes
	m.layoutPushes = 0
	return n
}

func (m *mockUI) drainBarPushes() (int, map[string]ui.BarContent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count, bars := m.barPushes, m.bars
	m.barPushes = 0
	return count, bars
}

func (m *mockUI) pushedLayout() ui.LayoutTree {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.layout
}

func (m *mockUI) pushedBinds() input.Bindings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bindsPushed
}

func (m *mockUI) drainPrinted() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	printed := m.printed
	m.printed = nil
	return printed
}

func (m *mockUI) drainPrompts() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	prompts := m.prompts
	m.prompts = nil
	return prompts
}

func (m *mockUI) drainDisplayEvents() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.displayEvents
	m.displayEvents = nil
	return events
}

// --- Session test helpers ---

// Synchronous tests drive handlers directly and own the same lifetime as Run.
func startTestSession(t testing.TB, s *Session) {
	s.ctx, s.cancel = context.WithCancel(t.Context())
	t.Cleanup(s.shutdown)
}

// bootTestSession boots a Session against mocks with the real embedded core
// scripts, without starting Run's goroutines - tests call the same handlers
// the event loop dispatches to, synchronously. Printed startup lines are left
// buffered so boot tests can inspect them.
func bootTestSession(t *testing.T, cfg Config) (*Session, *mockNetwork, *mockUI) {
	t.Helper()

	net := newMockNetwork()
	uiMock := newMockUI()
	s := New(net, uiMock, cfg)
	startTestSession(t, s)
	s.startup()
	if !s.started {
		t.Fatalf("boot failed: %v", uiMock.drainPrinted())
	}

	return s, net, uiMock
}

// newTestSession boots a Session in a fresh temp config dir and discards the
// startup banner.
func newTestSession(t *testing.T) (*Session, *mockNetwork, *mockUI) {
	t.Helper()

	s, net, uiMock := bootTestSession(t, Config{ConfigDir: t.TempDir()})
	uiMock.drainPrinted() // discard startup banner
	return s, net, uiMock
}

func userInput(s *Session, text string) {
	submitTestSubmission(s, input.Command(text))
}

func serverWire(s *Session, wire []byte) {
	batch := s.net.(*mockNetwork).parser.Receive(wire)
	s.handleNetworkEvent(network.Inbound{
		Kind:         network.InboundBatch,
		ConnectionID: s.connectionID,
		Batch:        batch,
	})
}

func serverData(s *Session, data string) {
	serverWire(s, []byte(data))
}

func completeLine(s *Session, line string) {
	serverData(s, line+"\r\n")
}

func serverGA(s *Session) {
	serverWire(s, []byte{bIAC, bGA})
}

func serverEOR(s *Session) {
	serverWire(s, []byte{bIAC, bEOR})
}

func serverNegotiatesGMCP(s *Session) {
	serverWire(s, []byte{bIAC, bWILL, optGMCP})
}

func contains(list []string, substr string) bool {
	for _, s := range list {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

// reloadNow requests a reload and applies it as the event loop would after
// the current event.
func reloadNow(s *Session) {
	s.requestReload()
	s.applyPendingReload()
}

func assertSessionLua(t *testing.T, engine *lua.Engine, code string) {
	t.Helper()
	if err := engine.DoString("assert", code); err != nil {
		t.Fatal(err)
	}
}

func submitTestSubmission(s *Session, submission input.Submission) {
	s.handleUIEvent(ui.InputSubmittedMsg{Submission: submission, Rev: s.draft.rev})
}

func awaitInbound(t *testing.T, s *Session) network.InboundKind {
	t.Helper()
	select {
	case msg := <-s.net.Inbound():
		s.handleNetworkEvent(msg)
		return msg.Kind
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for network event")
		return 0
	}
}

// awaitSessionEvent handles one asynchronous result exactly as the Session
// event loop would.
func awaitSessionEvent(t *testing.T, s *Session) {
	t.Helper()
	select {
	case event := <-s.sessionEvents:
		s.handleSessionEvent(event)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for session event")
	}
}
