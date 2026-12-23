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
)

// paneCapacity bounds the logical lines a user-created pane retains.
const paneCapacity = 1000

const wheelScrollLines = 3

// model routes Bubble Tea messages between Session and the widgets.
type model struct {
	events       sessionEvents
	loading      chan struct{} // closed when startup settings have reached the model
	mouseEnabled bool
	numpadMode   bool

	styles styleSet
	bars   map[string]*bar
	panes  map[string]*pane
	output *pane
	input  *inputField

	// The first terminal size makes layout possible.
	initialized   bool
	width, height int
	layout        ui.LayoutTree
	layoutPlan    layoutPlan
	layouts       int

	// A zero interval draws every change without scheduling a tick.
	renderInterval time.Duration
	throttled      bool
	dirty          bool // changes waiting to be drawn
	renders        int

	screen      string
	canvas      uv.ScreenBuffer
	needsClear  bool // layout changed, erase uncovered cells on the next render
	borderCells map[string]*uv.Cell
}

// newModel creates a new TUI model.
func newModel(events chan<- ui.UIEvent) *model {
	styles := defaultStyles()
	output := newPane(ui.OutputPaneName, 100000, styles)
	in := newInputField(styles, newSearch(output))

	m := &model{
		output:      output,
		input:       in,
		panes:       map[string]*pane{ui.OutputPaneName: output},
		events:      sessionEvents{out: events},
		bars:        make(map[string]*bar),
		borderCells: make(map[string]*uv.Cell),
		styles:      styles,
		layout:      ui.DefaultLayoutTree(),
	}
	in.host = m

	return m
}

// Init implements tea.Model. No standing tick: renderTicks are scheduled on
// demand when something changes.
func (m *model) Init() tea.Cmd {
	return nil
}

// Update applies a message, resolves changed geometry, and renders when due.
// Ordinary output only appends and marks pixels dirty. View returns the last
// rendered screen and never changes session-visible scroll state.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.loading != nil {
		switch msg := msg.(type) {
		case tea.KeyPressMsg:
			if matchesKey(msg, 'c', tea.ModCtrl) {
				return m, tea.Quit
			}
			return m, nil
		case tea.PasteMsg, tea.MouseWheelMsg:
			return m, nil
		case inputReadyMsg:
			close(m.loading)
			m.loading = nil
			m.render()
			return m, nil
		}
	}

	m.applyMessage(msg)
	return m, m.renderIfDue(msg)
}

// A message can change geometry indirectly. For example, a key can open
// an overlay or append output to an automatically sized pane.
func (m *model) applyMessage(msg tea.Msg) {
	beforeInput := m.input.layoutState()
	beforeSize := m.windowSize()

	render, layout := m.dispatch(msg)
	m.dirty = m.dirty || render

	// Report new state immediately. Only a tick retries unchanged state.
	searching := m.input.mode == modeSearch
	wasSearching := beforeInput.mode == modeSearch
	if m.throttled && (beforeSize != m.windowSize() || wasSearching != searching) {
		m.events.reportState(m.windowSize(), searching)
	}

	previousOutput := m.layoutPlan.output
	if layout || m.input.layoutState() != beforeInput || m.layoutPlan.paneHeightChanged() {
		m.applyLayout()
	}
	m.input.search.applyPosition(searching && previousOutput != m.layoutPlan.output)
}

// View implements tea.Model, returning the prepared screen and terminal options.
func (m *model) View() tea.View {
	view := tea.View{AltScreen: true}
	if m.mouseEnabled {
		view.MouseMode = tea.MouseModeCellMotion
	}
	if m.numpadMode {
		// The default kitty disambiguation flag reports NumLock-on keypad
		// digits as plain text, indistinguishable from the number row.
		view.KeyboardEnhancements.ReportAllKeysAsEscapeCodes = true
		view.KeyboardEnhancements.ReportAssociatedText = true
	}
	if m.loading != nil || !m.initialized {
		view.Content = "Loading..."
		return view
	}
	if m.width <= 0 || m.height <= 0 {
		return view
	}

	view.Content = m.screen
	return view
}

// dispatch applies one message to state. Nothing here renders, reports
// scroll state, or schedules work: Update does that once, afterwards.
// The return values describe changed pixels and changed geometry. Text arriving
// in ordinary panes needs rendering, but does not resize unrelated widgets.
func (m *model) dispatch(msg tea.Msg) (render, layout bool) {
	switch msg := msg.(type) {
	// System
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.initialized = true
		return true, true
	case renderTick:
		// Allow pending pixels and state reports through. The scheduler
		// ends the tick chain when neither needs more work.
		m.throttled = false
		return false, false
	case tea.KeyPressMsg:
		m.input.handleKey(msg)
		return true, false
	case tea.PasteMsg:
		m.input.handlePaste(msg.Content)
		return true, false
	case tea.MouseWheelMsg:
		m.handleMouseWheel(msg)
		return true, false

	// Session config updates
	case input.Bindings:
		m.input.setBindings(msg)
		return true, false
	case updateBarsMsg:
		return m.syncBars(msg)
	case ui.LayoutTree:
		m.layout = msg
		return true, true
	case ui.Config:
		m.input.setKeepOnSubmit(msg.KeepInput)
		m.mouseEnabled = msg.Mouse
		m.numpadMode = msg.Numpad
		return true, false

	// Scrollback appends and the prompt overlay.
	case printLineMsg:
		m.output.write(string(msg))
		return true, false
	case setPromptMsg:
		return m.output.setPrompt(string(msg)), false
	case commitPromptMsg:
		return m.output.commitPrompt(string(msg)), false

	// Pane buffer content. Placement and visibility are layout-tree state
	// and arrive as ui.LayoutTree instead.
	case paneWriteMsg:
		m.pane(msg.name).write(msg.text)
		return true, false
	case paneReplaceMsg:
		m.dropOutputSearch(msg.name)
		p := m.pane(msg.name)
		p.clear()
		p.write(msg.text)
		return true, false
	case paneClearMsg:
		m.dropOutputSearch(msg.name)
		if p, ok := m.panes[msg.name]; ok {
			p.clear()
		}
		return true, false

	// Input control
	case ui.PickerOptions:
		m.input.showPicker(msg)
		return true, false
	case ui.SearchOptions:
		m.input.showSearch(msg)
		return true, false
	case setInputMsg:
		m.events.supersede(draftTextChanged)
		m.input.setText(msg.text, msg.rev)
		return true, false
	case setInputSubmissionMsg:
		m.events.supersede(draftTextChanged)
		m.input.setSubmission(msg.submission, msg.rev)
		return true, false

	// Input primitives (from Lua)
	case setInputCursorMsg:
		m.input.setCursor(msg.pos, msg.rev)
		m.events.supersede(draftCursorChanged)
		return true, false

	// Clipboard (from Lua). OSC 52 asks the terminal emulator to set
	// the system clipboard; it renders nothing, so it bypasses the
	// renderer and goes to the terminal on stderr.
	case setClipboardMsg:
		osc52.New(string(msg)).WriteTo(os.Stderr) //nolint:errcheck // best-effort: no way to report terminal-side failure
		return false, false

	// Pane scrolling (from Lua). Every named pane follows the same pane
	// contract.
	case paneScrollMsg:
		m.scrollPane(m.panes[msg.name], msg.op, msg.lines)
		return true, false

	default:
		return false, false
	}
}

// pane creates a named pane on first use. The output pane is installed in
// newModel, so looking it up always returns the same widget.
func (m *model) pane(name string) *pane {
	if p, ok := m.panes[name]; ok {
		return p
	}
	p := newPane(name, paneCapacity, m.styles)
	m.panes[name] = p
	return p
}

// syncBars reconciles the bar registry with the latest successful Lua snapshot.
// Panes and built-in widgets have separate owners and namespaces.
func (m *model) syncBars(content map[string]ui.BarContent) (changed, layout bool) {
	for name, b := range m.bars {
		if _, exists := content[name]; !exists {
			delete(m.bars, name)
			changed = true
			layout = layout || b.measureHeight(0, 1) != 0
		}
	}

	for name, barContent := range content {
		b, exists := m.bars[name]
		if !exists {
			b = new(bar)
			m.bars[name] = b
			changed = true
		}
		contentChanged, visibilityChanged := b.setContent(barContent)
		changed = changed || contentChanged
		layout = layout || visibilityChanged
	}
	return changed, layout
}

// dropOutputSearch abandons an active scrollback search before the output
// buffer it anchors to is emptied.
func (m *model) dropOutputSearch(name string) {
	if name == ui.OutputPaneName {
		m.input.resetSearch()
	}
}

// scrollPane applies one navigation operation to an existing pane.
func (m *model) scrollPane(p *pane, op ui.PaneScrollOp, lines int) {
	if p == nil {
		return
	}
	if p == m.output {
		m.clearCommittedSearchFocus()
	}
	switch op {
	case ui.PanePageUp:
		p.pageUp()
	case ui.PanePageDown:
		p.pageDown()
	case ui.PaneScrollUp:
		p.scrollUp(lines)
	case ui.PaneScrollDown:
		p.scrollDown(lines)
	case ui.PaneScrollToTop:
		p.scrollToTop()
	case ui.PaneScrollToBottom:
		p.scrollToBottom()
	}
}

// handleScrollKey handles output window scrolling keys.
// Returns true if the key was handled.
func (m *model) handleScrollKey(msg tea.KeyPressMsg) bool {
	var op ui.PaneScrollOp
	switch {
	case matchesKey(msg, tea.KeyPgUp, 0):
		op = ui.PanePageUp
	case matchesKey(msg, tea.KeyPgDown, 0):
		op = ui.PanePageDown
	case matchesKey(msg, tea.KeyHome, tea.ModCtrl):
		op = ui.PaneScrollToTop
	case matchesKey(msg, tea.KeyEnd, tea.ModCtrl):
		op = ui.PaneScrollToBottom
	default:
		return false
	}
	m.scrollPane(m.output, op, 0)
	return true
}

func (m *model) clearCommittedSearchFocus() {
	if m.input.mode != modeSearch && m.input.search.view.focus != nil {
		m.input.search.setFocus(nil)
	}
}

// The wheel navigates search results unless it points at another pane.
func (m *model) handleMouseWheel(msg tea.MouseWheelMsg) {
	target := m.wheelPane(msg.X, msg.Y)
	if target == m.output && m.input.mode == modeSearch {
		switch msg.Button {
		case tea.MouseWheelUp:
			m.input.search.selectOlder()
		case tea.MouseWheelDown:
			m.input.search.selectNewer()
		}
		return
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		m.scrollPane(target, ui.PaneScrollUp, wheelScrollLines)
	case tea.MouseWheelDown:
		m.scrollPane(target, ui.PaneScrollDown, wheelScrollLines)
	}
}

func (m *model) wheelPane(x, y int) *pane {
	pt := image.Pt(x, y)
	for _, leaf := range m.layoutPlan.leaves {
		if pt.In(leaf.outer) {
			if p, ok := leaf.widget.(*pane); ok {
				return p
			}
			break
		}
	}
	return m.output
}

func (m *model) showWarning(message string) {
	m.output.write(text.Red("[WARNING] " + message))
}

func (m *model) windowSize() ui.WindowSizeChangedMsg {
	return ui.WindowSizeChangedMsg{Width: m.width, Height: m.height}
}

// outputSize keeps the last reported size while the output has no room.
func (m *model) outputSize() ui.OutputSizeChangedMsg {
	if m.output.width <= 0 || m.output.height <= 0 {
		return m.events.outputSize
	}
	return ui.OutputSizeChangedMsg{Width: m.output.width, Height: m.output.height}
}

func (m *model) postInput(events ...ui.UIEvent) bool {
	for _, event := range events {
		msg, ok := event.(ui.InputSubmittedMsg)
		if !ok || msg.Submission.Mode != input.ModeCommand {
			continue
		}
		if !input.ValidCommandText(msg.Submission.Text) {
			warning := "Command not run - invalid text or terminal controls."
			if key := m.input.keys.Hint("toggle_mode"); key != "" {
				warning += " Use " + key + " for verbatim."
			}
			m.showWarning(warning)
			return false
		}
	}
	if !m.events.postInput(m.windowSize(), m.input, events...) {
		m.showWarning("Input not sent - engine lagging")
		return false
	}
	return true
}

func (m *model) draftChanged(change draftChange) {
	m.events.draftChanged(m.windowSize(), m.input, change)
}

func (m *model) cancelPicker(id int) {
	m.events.cancelPicker(id)
}

func (m *model) flushEvents() bool {
	scroll := ui.ScrollStateChangedMsg{Scrolled: !m.output.live, NewLines: m.output.newLines}
	return m.events.flush(m.windowSize(), m.input, m.outputSize(), scroll)
}
