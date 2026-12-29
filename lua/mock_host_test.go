package lua

import (
	"errors"
	"maps"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/storage"
	"github.com/mmcdole/rune/ui"
)

var errNotConnected = errors.New("not connected")

// Compile-time check that MockHost implements Host
var _ Host = (*MockHost)(nil)

// MockHost implements all service interfaces for testing.
type MockHost struct {
	clock time.Time
	mu    sync.Mutex

	// Captured calls
	SendCalls       []string
	PrintCalls      []string
	Hidden          bool
	QuitCalled      bool
	ConnectCalls    []string
	DisconnectCalls int
	ReloadCalls     int
	PaneCalls       []struct{ Op, Name, Data string }
	ScrollCalls     []ui.PaneScrollOp
	PickerCalls     []ui.PickerOptions
	SearchCalls     []ui.SearchOptions
	ClipboardCalls  []string
	BindsChanges    int
	LayoutChanges   int
	BarsChanges     int
	ScheduledTimers []struct {
		ID       int
		Duration time.Duration
		Repeat   bool
	}

	// Timer ID generation
	nextTimerID int
	// Explicit snapshots supplied by tests; the mock does not run a clock.
	TimerRemainingByID map[int]time.Duration

	// When set, Send fails with this error instead of recording the call
	SendErr error

	// When set, OpenEditor delegates here (e.g. to simulate a slow editor)
	OpenEditorFn func(initial string) (string, bool)

	// Session log capture (see Host.LogStart)
	LogPath   string
	LogRaw    bool
	LogWrites []string

	// Durable stores (see Host.Store and Host.Worlds)
	StoreFile  mockStore
	WorldsFile mockStore

	// Profile snapshot files (see Host.ProfileSave): name -> raw JSON.
	// ProfileErr, when set, fails every Profile* call.
	Profiles   map[string]string
	ProfileErr error

	// GMCP capture (see Host.GMCPSend)
	GMCPSends      []struct{ Package, Data string }
	GMCPErr        error // when set, GMCPSend fails with this error
	GMCPNegotiated bool  // what GMCPActive reports

	// HTTP capture (see Host.HTTPRequest)
	HTTPCalls []HTTPRequest

	// Input line state (see Host.InputGet/InputSet); mirrors the real
	// UI, where InputSet moves the cursor to the end of the text
	InputText   string
	InputCursor int
	InputMode   input.SubmissionMode

	// Command history, oldest first.
	History []input.Submission
}

func NewMockHost() *MockHost {
	return &MockHost{clock: time.Unix(1_700_000_000, 0)}
}

// Now returns the mock clock; tests move it with Advance.
func (m *MockHost) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clock
}

// Advance moves the mock clock forward.
func (m *MockHost) Advance(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clock = m.clock.Add(d)
}

func (m *MockHost) Send(data string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.SendErr != nil {
		return m.SendErr
	}
	m.SendCalls = append(m.SendCalls, data)
	return nil
}

func (m *MockHost) Print(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PrintCalls = append(m.PrintCalls, text)
}

func (m *MockHost) Quit() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.QuitCalled = true
}

func (m *MockHost) Connect(addr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ConnectCalls = append(m.ConnectCalls, addr)
}

func (m *MockHost) Disconnect() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.DisconnectCalls++
}

func (m *MockHost) GMCPSend(pkg, data string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.GMCPErr != nil {
		return m.GMCPErr
	}
	m.GMCPSends = append(m.GMCPSends, struct{ Package, Data string }{pkg, data})
	return nil
}

func (m *MockHost) GMCPActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.GMCPNegotiated
}

func (m *MockHost) Reload() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ReloadCalls++
}

func (m *MockHost) PaneWrite(name, text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PaneCalls = append(m.PaneCalls, struct{ Op, Name, Data string }{"write", name, text})
}

func (m *MockHost) PaneReplace(name, text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PaneCalls = append(m.PaneCalls, struct{ Op, Name, Data string }{"replace", name, text})
}

func (m *MockHost) PaneClear(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PaneCalls = append(m.PaneCalls, struct{ Op, Name, Data string }{"clear", name, ""})
}

func (m *MockHost) PaneScroll(name string, op ui.PaneScrollOp, lines int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ScrollCalls = append(m.ScrollCalls, op)
}

func (m *MockHost) OnBindsChange() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.BindsChanges++
}

func (m *MockHost) OnLayoutChange() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.LayoutChanges++
}

func (m *MockHost) OnBarsChange() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.BarsChanges++
}

func (m *MockHost) ShowPicker(opts ui.PickerOptions) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PickerCalls = append(m.PickerCalls, opts)
}

func (m *MockHost) ShowSearch(opts ui.SearchOptions) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.SearchCalls = append(m.SearchCalls, opts)
}

func (m *MockHost) ClipboardSet(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ClipboardCalls = append(m.ClipboardCalls, text)
}

func (m *MockHost) HistoryEntries() []input.Submission {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]input.Submission(nil), m.History...)
}

func (m *MockHost) HistoryAdd(cmd string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Mirror the session's contract: skip empty and adjacent-duplicate
	// entries, so Lua-layer tests observe real history semantics.
	entry := input.Command(cmd)
	if cmd == "" || (len(m.History) > 0 && m.History[len(m.History)-1] == entry) {
		return
	}
	m.History = append(m.History, entry)
}

func (m *MockHost) Store() JSONStore  { return &m.StoreFile }
func (m *MockHost) Worlds() JSONStore { return &m.WorldsFile }

// mockStore is an in-memory JSONStore. Err, when set, fails every edit.
type mockStore struct {
	Data map[string]string
	Err  error
}

func (s *mockStore) Get(key string) (string, bool) {
	v, ok := s.Data[key]
	return v, ok
}

func (s *mockStore) Keys() []string { return slices.Sorted(maps.Keys(s.Data)) }

func (s *mockStore) Set(key, rawJSON string) error {
	if s.Err != nil {
		return s.Err
	}
	if s.Data == nil {
		s.Data = make(map[string]string)
	}
	s.Data[key] = rawJSON
	return nil
}

func (s *mockStore) Delete(key string) error {
	if s.Err != nil {
		return s.Err
	}
	delete(s.Data, key)
	return nil
}

func (m *MockHost) LogStart(path string, raw bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.LogPath = path
	m.LogRaw = raw
	return path, nil
}

func (m *MockHost) LogStop() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	was := m.LogPath != ""
	m.LogRaw = false
	m.LogPath = ""
	return was
}

func (m *MockHost) LogWrite(text string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.LogPath == "" {
		return false
	}
	m.LogWrites = append(m.LogWrites, text)
	return true
}

func (m *MockHost) ActiveLog() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.LogPath, m.LogRaw
}

func (m *MockHost) ProfileSave(name, rawJSON string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ProfileErr != nil {
		return m.ProfileErr
	}
	if err := storage.CheckProfileName(name); err != nil {
		return err
	}
	if m.Profiles == nil {
		m.Profiles = make(map[string]string)
	}
	m.Profiles[name] = rawJSON
	return nil
}

func (m *MockHost) ProfileLoad(name string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ProfileErr != nil {
		return "", false, m.ProfileErr
	}
	if err := storage.CheckProfileName(name); err != nil {
		return "", false, err
	}
	raw, ok := m.Profiles[name]
	return raw, ok, nil
}

func (m *MockHost) ProfileList() ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ProfileErr != nil {
		return nil, m.ProfileErr
	}
	names := make([]string, 0, len(m.Profiles))
	for name := range m.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (m *MockHost) ProfileDelete(name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ProfileErr != nil {
		return false, m.ProfileErr
	}
	if err := storage.CheckProfileName(name); err != nil {
		return false, err
	}
	_, ok := m.Profiles[name]
	delete(m.Profiles, name)
	return ok, nil
}

func (m *MockHost) HTTPRequest(req HTTPRequest) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.HTTPCalls = append(m.HTTPCalls, req)
}

func (m *MockHost) InputHidden() bool { return m.Hidden }

func (m *MockHost) InputGet() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.InputText
}

func (m *MockHost) InputSet(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.InputText = text
	m.InputCursor = len(text)
	switch {
	case text == "":
		m.InputMode = input.ModeCommand
	case m.InputMode == input.ModeVerbatim || input.RequiresDraftEditor(text):
		m.InputMode = input.ModeVerbatim
	default:
		m.InputMode = input.ModeCommand
	}
}

func (m *MockHost) InputSetSubmission(submission input.Submission) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.InputText = submission.Text
	m.InputCursor = len(submission.Text)
	m.InputMode = submission.Mode
}

func (m *MockHost) InputGetCursor() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.InputCursor
}

func (m *MockHost) InputSetCursor(pos int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.InputCursor = input.ClampByteCursor(m.InputText, pos)
}

func (m *MockHost) OpenEditor(initial string) (string, bool) {
	if m.OpenEditorFn != nil {
		return m.OpenEditorFn(initial)
	}
	return "", false
}

func (m *MockHost) TimerAfter(d time.Duration) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextTimerID++
	id := m.nextTimerID
	m.ScheduledTimers = append(m.ScheduledTimers, struct {
		ID       int
		Duration time.Duration
		Repeat   bool
	}{id, d, false})
	return id
}

func (m *MockHost) TimerEvery(d time.Duration) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextTimerID++
	id := m.nextTimerID
	m.ScheduledTimers = append(m.ScheduledTimers, struct {
		ID       int
		Duration time.Duration
		Repeat   bool
	}{id, d, true})
	return id
}

func (m *MockHost) TimerRemaining(id int) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.TimerRemainingByID[id]
}

func (m *MockHost) TimerCancel(id int) {
	// No-op for tests
}

func (m *MockHost) TimerCancelAll() {
	// No-op for tests
}

// Helper methods for tests

func (m *MockHost) DrainNetworkCalls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	calls := m.SendCalls
	m.SendCalls = nil
	return calls
}

func (m *MockHost) DrainPrintCalls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	calls := m.PrintCalls
	m.PrintCalls = nil
	return calls
}

func (m *MockHost) DrainScheduledTimers() []struct {
	ID       int
	Duration time.Duration
	Repeat   bool
} {
	m.mu.Lock()
	defer m.mu.Unlock()
	timers := m.ScheduledTimers
	m.ScheduledTimers = nil
	return timers
}

// DrainSnapshotChanges returns and resets the binds, layout, and bars
// stale-snapshot notification counts.
func (m *MockHost) DrainSnapshotChanges() (binds, layout, bars int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	binds, layout, bars = m.BindsChanges, m.LayoutChanges, m.BarsChanges
	m.BindsChanges, m.LayoutChanges, m.BarsChanges = 0, 0, 0
	return binds, layout, bars
}

func (m *MockHost) DrainLayoutChanges() int {
	_, layout, _ := m.DrainSnapshotChanges()
	return layout
}

func TestMockSetInputUsesVerbatimAdmissionAndStickyReset(t *testing.T) {
	host := NewMockHost()

	for _, value := range []string{"one\ntwo", "safe\x1b[31m", "left\u202eright"} {
		host.InputSetSubmission(input.Command("seed"))
		host.InputSet(value)
		if host.InputMode != input.ModeVerbatim {
			t.Fatalf("InputSet(%q) mode = %s, want verbatim", value, host.InputMode)
		}
	}

	host.InputSet("plain; /quit")
	if got := host.InputGet(); got != "plain; /quit" {
		t.Fatalf("sticky input = %q, want %q", got, "plain; /quit")
	}
	if host.InputMode != input.ModeVerbatim {
		t.Fatalf("plain replacement mode = %s, want sticky verbatim", host.InputMode)
	}

	host.InputSet("")
	if got := host.InputGet(); got != "" {
		t.Fatalf("cleared input = %q, want empty", got)
	}
	if host.InputMode != input.ModeCommand {
		t.Fatalf("cleared input mode = %s, want command", host.InputMode)
	}
}

func TestMockHostInputCursorUsesByteBoundaries(t *testing.T) {
	host := &MockHost{InputText: "café"}

	host.InputSetCursor(4)
	if got, want := host.InputGetCursor(), 3; got != want {
		t.Fatalf("cursor inside UTF-8 sequence = %d, want %d", got, want)
	}

	host.InputSetCursor(6)
	if got, want := host.InputGetCursor(), len("café"); got != want {
		t.Fatalf("cursor beyond input = %d, want %d", got, want)
	}

	host.InputSetCursor(-1)
	if got := host.InputGetCursor(); got != 0 {
		t.Fatalf("negative cursor = %d, want 0", got)
	}
}
