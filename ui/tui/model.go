package tui

import (
	"image"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"
	osc52 "github.com/aymanbagabas/go-osc52/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
	"github.com/mmcdole/rune/ui/tui/style"
	"github.com/mmcdole/rune/ui/tui/widget"
)

// Model is the main Bubble Tea model for the TUI. It routes messages
// between the session and the widgets; input-mode policy lives in the
// inputController; layout planning and canvas rendering are separate.
type Model struct {
	// Layout
	bars   map[string]*widget.Bar // bar namespace
	styles style.Styles

	// Widgets
	output *widget.Pane
	input  *widget.Input
	panes  map[string]pane

	// Input-mode state machine (normal / modal picker / inline picker / search)
	inputCtl *inputController

	// Output geometry and focus for the active/committed search result.
	searchView searchViewState

	// Push-based state from Session
	layout     ui.LayoutTree
	layoutPlan layoutPlan

	// Render throttle. Dirty means undrawn changes. A zero renderInterval
	// renders immediately during Update and schedules no ticks.
	renderInterval time.Duration
	throttled      bool
	dirty          bool
	screen         string
	renders        int

	// Renderer state reused between renders: the cell grid and the styled
	// border cell for each junction glyph.
	canvas      uv.ScreenBuffer
	needsClear  bool // layout changed; erase uncovered cells on the next render
	borderCells map[string]*uv.Cell

	// Last scroll state the Session queue accepted; see reportScrollState.
	// The zero value is live, which is also Session's starting state, so an
	// untouched output window reports nothing.
	reportedScroll ui.ScrollStateChangedMsg

	// State
	width        int
	height       int
	events       chan<- ui.UIEvent
	mouseEnabled bool
	numpadMode   bool
	initialized  bool
}

// NewModel creates a new TUI model.
func NewModel(events chan<- ui.UIEvent) *Model {
	styles := style.DefaultStyles()
	output := widget.NewPane(ui.OutputPaneName, 100000, styles)
	search := widget.NewSearch(output.Scrollback(), styles)
	input := widget.NewInput(styles, search)

	m := &Model{
		output:      output,
		input:       input,
		panes:       map[string]pane{ui.OutputPaneName: output},
		events:      events,
		bars:        make(map[string]*widget.Bar),
		borderCells: make(map[string]*uv.Cell),
		styles:      styles,
		layout:      ui.DefaultLayoutTree(),
	}
	m.inputCtl = &inputController{input: input, host: m}

	return m
}

// Init implements tea.Model. No standing tick: renderTicks are scheduled on
// demand when something changes.
func (m *Model) Init() tea.Cmd {
	return nil
}

// Update applies a message, resolves changed geometry, and renders when due.
// Ordinary output only appends and marks pixels dirty. View returns the last
// rendered screen and never changes session-visible scroll state.
//
// A key press renders at once even inside a throttle window: echo of the
// user's own typing is where latency is felt, and keys arrive at human rate,
// so the window still bounds rendering under a server flood.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	render, layout := m.dispatch(msg)

	previousOutput := m.layoutPlan.output
	if layout {
		m.applyLayout()
	}
	m.applySearchPosition(previousOutput != m.layoutPlan.output)

	if render {
		m.dirty = true
	}
	if _, key := msg.(tea.KeyPressMsg); key && m.throttled && m.dirty {
		m.render()
		m.dirty = false
	}
	return m, m.renderIfDue()
}

// dispatch applies one message to state. Nothing here renders, reports
// scroll state, or schedules work: Update does that once, afterwards.
// The return values describe changed pixels and changed geometry. Text arriving
// in ordinary panes needs rendering, but does not resize unrelated widgets.
func (m *Model) dispatch(msg tea.Msg) (render, layout bool) {
	switch msg := msg.(type) {
	// System
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.initialized = true
		m.notifySession(ui.WindowSizeChangedMsg{Width: msg.Width, Height: msg.Height})
	case renderTick:
		// Allow pending pixels and scroll reports through. The scheduler
		// ends the tick chain when neither needs more work.
		m.throttled = false
		return false, false
	case tea.KeyPressMsg:
		before := m.input.LayoutState()
		m.inputCtl.HandleKey(msg)
		// A rejected event or submission can append a warning to output.
		return true, before != m.input.LayoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]
	case tea.PasteMsg:
		before := m.input.LayoutState()
		m.inputCtl.HandlePaste(msg.Content)
		return true, before != m.input.LayoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]
	case tea.MouseWheelMsg:
		m.handleMouseWheel(msg)
		return true, false

	// Session config updates
	case updateBindsMsg:
		m.input.SetBindings(input.Bindings(msg))
		return true, false
	case updateBarsMsg:
		return m.syncBars(msg)
	case updateLayoutMsg:
		m.layout = ui.LayoutTree(msg)
	case updateConfigMsg:
		m.inputCtl.SetKeepOnSubmit(msg.KeepInput)
		m.mouseEnabled = msg.Mouse
		m.numpadMode = msg.Numpad
		return true, false

	// Scrollback appends and the prompt overlay.
	case printLineMsg:
		m.output.Write(string(msg))
		return true, m.layoutPlan.autoPanes[ui.OutputPaneName]
	case setPromptMsg:
		changed := m.output.SetPrompt(string(msg))
		return changed, changed && m.layoutPlan.autoPanes[ui.OutputPaneName]
	case commitPromptMsg:
		changed := m.output.CommitPrompt(string(msg))
		return changed, changed && m.layoutPlan.autoPanes[ui.OutputPaneName]

	// Pane buffer content. Placement and visibility are layout-tree state
	// and arrive as UpdateLayoutMsg instead.
	case paneWriteMsg:
		m.pane(msg.Name).Write(msg.Text)
		return true, m.layoutPlan.autoPanes[msg.Name]
	case paneReplaceMsg:
		m.dropOutputSearch(msg.Name)
		p := m.pane(msg.Name)
		p.Clear()
		p.Write(msg.Text)
		// Clearing output can also close search and resize the input area.
		return true, msg.Name == ui.OutputPaneName || m.layoutPlan.autoPanes[msg.Name]
	case paneClearMsg:
		m.dropOutputSearch(msg.Name)
		if p, ok := m.panes[msg.Name]; ok {
			p.Clear()
		}
		return true, msg.Name == ui.OutputPaneName || m.layoutPlan.autoPanes[msg.Name]

	// Input control
	case showPickerMsg:
		m.inputCtl.ShowPicker(msg.options)
	case showSearchMsg:
		m.inputCtl.ShowSearch(msg.options)
	case setInputMsg:
		m.inputCtl.rev = msg.rev
		m.inputCtl.SetText(msg.text)
	case setInputSubmissionMsg:
		m.inputCtl.rev = msg.rev
		m.inputCtl.SetSubmission(msg.submission)

	// Input primitives (from Lua)
	case inputSetCursorMsg:
		m.inputCtl.rev = msg.rev
		m.inputCtl.SetCursor(msg.pos)
		return true, m.layoutPlan.autoPanes[ui.OutputPaneName]

	// Clipboard (from Lua). OSC 52 asks the terminal emulator to set
	// the system clipboard; it renders nothing, so it bypasses the
	// renderer and goes to the terminal on stderr.
	case setClipboardMsg:
		osc52.New(string(msg)).WriteTo(os.Stderr) //nolint:errcheck // best-effort: no way to report terminal-side failure
		return false, false

	// Pane scrolling (from Lua). Every named pane follows the same pane
	// contract.
	case paneScrollUpMsg:
		m.scrollPane(msg.Name, func(pane pane) { pane.ScrollUp(msg.Lines) })
		return true, false
	case paneScrollDownMsg:
		m.scrollPane(msg.Name, func(pane pane) { pane.ScrollDown(msg.Lines) })
		return true, false
	case paneScrollToTopMsg:
		m.scrollPane(msg.Name, func(pane pane) { pane.ScrollToTop() })
		return true, false
	case paneScrollToBottomMsg:
		m.scrollPane(msg.Name, func(pane pane) { pane.ScrollToBottom() })
		return true, false
	default:
		return false, false
	}
	return true, true
}

// syncBars reconciles the bar registry with the latest successful Lua snapshot.
// Panes and built-in widgets have separate owners and namespaces.
func (m *Model) syncBars(content map[string]ui.BarContent) (changed, layout bool) {
	for name, bar := range m.bars {
		if _, exists := content[name]; !exists {
			delete(m.bars, name)
			changed = true
			layout = layout || bar.MeasureHeight(0, 1) != 0
		}
	}

	for name, barContent := range content {
		bar, exists := m.bars[name]
		if !exists {
			bar = new(widget.Bar)
			m.bars[name] = bar
			changed = true
		}
		contentChanged, visibilityChanged := bar.SetContent(barContent)
		changed = changed || contentChanged
		layout = layout || visibilityChanged
	}
	return changed, layout
}

// dropOutputSearch abandons an active scrollback search before the output
// buffer it anchors to is emptied.
func (m *Model) dropOutputSearch(name string) {
	if name != ui.OutputPaneName {
		return
	}
	if m.input.SearchActive() {
		m.inputCtl.closeSearch(false)
	}
	m.searchView = searchViewState{}
}

// scrollPane applies one navigation operation to an existing pane.
func (m *Model) scrollPane(name string, scroll func(pane)) {
	pane, ok := m.panes[name]
	if !ok {
		return
	}
	if pane == m.output {
		m.clearCommittedSearchFocus()
	}
	scroll(pane)
}

// wheelScrollLines is how far one mouse-wheel tick scrolls the output
// output window. Matches the common terminal-emulator default.
const wheelScrollLines = 3

// wheelPane returns the name of the pane under the pointer, or "" when the
// pointer is over the output window or a leaf that is not a pane.
func (m *Model) wheelPane(x, y int) string {
	pt := image.Pt(x, y)
	for _, leaf := range m.layoutPlan.leaves {
		if !pt.In(leaf.outer) {
			continue
		}
		if leaf.node.Type == ui.LayoutTypePane && leaf.node.Name != ui.OutputPaneName {
			return leaf.node.Name
		}
		return ""
	}
	return ""
}

// handleMouseWheel scrolls the pane under the pointer when it is not the
// output window. Elsewhere it moves the search selection while search is open
// and scrolls the output window otherwise.
func (m *Model) handleMouseWheel(msg tea.MouseWheelMsg) {
	if name := m.wheelPane(msg.X, msg.Y); name != "" {
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scrollPane(name, func(p pane) { p.ScrollUp(wheelScrollLines) })
		case tea.MouseWheelDown:
			m.scrollPane(name, func(p pane) { p.ScrollDown(wheelScrollLines) })
		}
		return
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		if !m.inputCtl.selectOlderSearch() {
			m.clearCommittedSearchFocus()
			m.output.ScrollUp(wheelScrollLines)
		}
	case tea.MouseWheelDown:
		if !m.inputCtl.selectNewerSearch() {
			m.clearCommittedSearchFocus()
			m.output.ScrollDown(wheelScrollLines)
		}
	}
}

// submit offers a submission and its following draft to the session as one
// transition. It rejects invalid command text or a busy engine with a
// visible warning rather than blocking the render loop; false tells the
// controller to retain the current local draft.
func (m *Model) submit(msg ui.InputSubmittedMsg) bool {
	if msg.Submission.Mode == input.ModeCommand && !input.ValidCommandText(msg.Submission.Text) {
		warning := "[WARNING] Command not run - invalid text or terminal controls."
		if key := m.input.Bindings().Hint("toggle_mode"); key != "" {
			warning += " Use " + key + " for verbatim."
		}
		m.output.Write(text.Red(warning))
		return false
	}
	if m.tryPost(msg) {
		return true
	}
	m.showWarning("Input not sent - engine lagging")
	return false
}

func (m *Model) tryPost(event ui.UIEvent) bool {
	select {
	case m.events <- event:
		return true
	default:
		return false
	}
}

func (m *Model) notifySession(event ui.UIEvent) {
	if m.tryPost(event) {
		return
	}
	// Blocking would deadlock the render loop, but a lost event must be
	// visible: it can desync input state or strand a picker callback.
	m.showWarning("UI event dropped - engine lagging")
}

func (m *Model) showWarning(message string) {
	m.output.Write(text.Red("[WARNING] " + message))
}

// reportScrollState posts the output window's scroll state when it differs
// from the last value Session accepted. It is derived state with one reporter:
// nothing else posts it. A full queue is not a dropped event - the value is
// simply still unreported - so it reports false and the caller retries.
func (m *Model) reportScrollState() bool {
	state := ui.ScrollStateChangedMsg{
		Scrolled: m.output.Mode() != widget.ModeLive,
		NewLines: m.output.NewLineCount(),
	}
	if state == m.reportedScroll {
		return true
	}
	if !m.tryPost(state) {
		return false
	}
	m.reportedScroll = state
	return true
}

// handleScrollKey handles output window scrolling keys.
// Returns true if the key was handled.
func (m *Model) handleScrollKey(msg tea.KeyPressMsg) bool {
	var move func()
	switch {
	case matchesKey(msg, tea.KeyPgUp, 0):
		move = m.output.PageUp
	case matchesKey(msg, tea.KeyPgDown, 0):
		move = m.output.PageDown
	case matchesKey(msg, tea.KeyHome, tea.ModCtrl):
		move = m.output.ScrollToTop
	case matchesKey(msg, tea.KeyEnd, tea.ModCtrl):
		move = m.output.ScrollToBottom
	default:
		return false
	}
	m.clearCommittedSearchFocus()
	move()
	return true
}
