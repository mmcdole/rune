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

// wheelScrollLines is how far one mouse-wheel tick scrolls the output window.
// Matches the common terminal-emulator default.
const wheelScrollLines = 3

// searchViewState tracks output position and highlighting during a search.
// The search widget owns query/results; the controller owns interaction mode.
type searchViewState struct {
	snapshot   scrollPos
	focus      *searchMatch
	priorFocus *searchMatch
	// Navigation waits until Update has applied the final output window size.
	positionPending bool
	restore         *scrollPos
}

// model is the main Bubble Tea model for the TUI. It routes messages
// between the session and the widgets; input-mode policy lives in the
// inputController; layout planning and canvas rendering are separate.
type model struct {
	// Layout
	bars   map[string]*bar // bar namespace
	styles styleSet

	// Widgets
	output *pane
	input  *inputField
	panes  map[string]*pane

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
	layouts        int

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

// newModel creates a new TUI model.
func newModel(events chan<- ui.UIEvent) *model {
	styles := defaultStyles()
	output := newPane(ui.OutputPaneName, 100000, styles)
	s := newSearch(output.scrollback, styles)
	in := newInputField(styles, s)

	m := &model{
		output:      output,
		input:       in,
		panes:       map[string]*pane{ui.OutputPaneName: output},
		events:      events,
		bars:        make(map[string]*bar),
		borderCells: make(map[string]*uv.Cell),
		styles:      styles,
		layout:      ui.DefaultLayoutTree(),
	}
	m.inputCtl = &inputController{input: in, host: m}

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
//
// A key press renders at once even inside a throttle window: echo of the
// user's own typing is where latency is felt, and keys arrive at human rate,
// so the window still bounds rendering under a server flood.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
func (m *model) dispatch(msg tea.Msg) (render, layout bool) {
	switch msg := msg.(type) {
	// System
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.initialized = true
		m.notifySession(ui.WindowSizeChangedMsg{Width: msg.Width, Height: msg.Height})
		return true, true
	case renderTick:
		// Allow pending pixels and scroll reports through. The scheduler
		// ends the tick chain when neither needs more work.
		m.throttled = false
		return false, false
	case tea.KeyPressMsg:
		before := m.input.layoutState()
		m.inputCtl.handleKey(msg)
		// A rejected event or submission can append a warning to output.
		return true, before != m.input.layoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]
	case tea.PasteMsg:
		before := m.input.layoutState()
		m.inputCtl.handlePaste(msg.Content)
		return true, before != m.input.layoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]
	case tea.MouseWheelMsg:
		m.handleMouseWheel(msg)
		return true, false

	// Session config updates
	case updateBindsMsg:
		m.input.setBindings(input.Bindings(msg))
		return true, false
	case updateBarsMsg:
		return m.syncBars(msg)
	case updateLayoutMsg:
		m.layout = ui.LayoutTree(msg)
		return true, true
	case updateConfigMsg:
		m.inputCtl.setKeepOnSubmit(msg.KeepInput)
		m.mouseEnabled = msg.Mouse
		m.numpadMode = msg.Numpad
		return true, false

	// Scrollback appends and the prompt overlay.
	case printLineMsg:
		m.output.write(string(msg))
		return true, m.layoutPlan.autoPanes[ui.OutputPaneName]
	case setPromptMsg:
		changed := m.output.setPrompt(string(msg))
		return changed, changed && m.layoutPlan.autoPanes[ui.OutputPaneName]
	case commitPromptMsg:
		changed := m.output.commitPrompt(string(msg))
		return changed, changed && m.layoutPlan.autoPanes[ui.OutputPaneName]

	// Pane buffer content. Placement and visibility are layout-tree state
	// and arrive as updateLayoutMsg instead.
	case paneWriteMsg:
		m.pane(msg.name).write(msg.text)
		return true, m.layoutPlan.autoPanes[msg.name]
	case paneReplaceMsg:
		m.dropOutputSearch(msg.name)
		p := m.pane(msg.name)
		p.clear()
		p.write(msg.text)
		// Clearing output can also close search and resize the input area.
		return true, msg.name == ui.OutputPaneName || m.layoutPlan.autoPanes[msg.name]
	case paneClearMsg:
		m.dropOutputSearch(msg.name)
		if p, ok := m.panes[msg.name]; ok {
			p.clear()
		}
		return true, msg.name == ui.OutputPaneName || m.layoutPlan.autoPanes[msg.name]

	// Input control
	case showPickerMsg:
		before := m.input.layoutState()
		m.inputCtl.showPicker(ui.PickerOptions(msg))
		return true, before != m.input.layoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]
	case showSearchMsg:
		before := m.input.layoutState()
		m.inputCtl.showSearch(ui.SearchOptions(msg))
		return true, before != m.input.layoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]
	case setInputMsg:
		before := m.input.layoutState()
		m.inputCtl.rev = msg.rev
		m.inputCtl.setText(msg.text)
		return true, before != m.input.layoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]
	case setInputSubmissionMsg:
		before := m.input.layoutState()
		m.inputCtl.rev = msg.rev
		m.inputCtl.setSubmission(msg.submission)
		return true, before != m.input.layoutState() || m.layoutPlan.autoPanes[ui.OutputPaneName]

	// Input primitives (from Lua)
	case inputSetCursorMsg:
		m.inputCtl.rev = msg.rev
		m.input.setCursor(msg.pos)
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
		m.scrollPane(msg.name, msg.op, msg.lines)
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
	if name != ui.OutputPaneName {
		return
	}
	if m.input.overlay == overlaySearch {
		m.inputCtl.closeSearch(false)
	}
	m.searchView = searchViewState{}
}

// scrollPane applies one navigation operation to an existing pane.
func (m *model) scrollPane(name string, op ui.PaneScrollOp, lines int) {
	p, ok := m.panes[name]
	if !ok {
		return
	}
	if p == m.output {
		m.clearCommittedSearchFocus()
	}
	switch op {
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

// wheelPane returns the name of the pane under the pointer, or "" when the
// pointer is over the output window or a leaf that is not a pane.
func (m *model) wheelPane(x, y int) string {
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
func (m *model) handleMouseWheel(msg tea.MouseWheelMsg) {
	if name := m.wheelPane(msg.X, msg.Y); name != "" {
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scrollPane(name, ui.PaneScrollUp, wheelScrollLines)
		case tea.MouseWheelDown:
			m.scrollPane(name, ui.PaneScrollDown, wheelScrollLines)
		}
		return
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		if !m.inputCtl.selectOlderSearch() {
			m.clearCommittedSearchFocus()
			m.output.scrollUp(wheelScrollLines)
		}
	case tea.MouseWheelDown:
		if !m.inputCtl.selectNewerSearch() {
			m.clearCommittedSearchFocus()
			m.output.scrollDown(wheelScrollLines)
		}
	}
}

// --- inputHost implementation ---

// submit offers a submission and its following draft to the session as one
// transition. It rejects invalid command text or a busy engine with a
// visible warning rather than blocking the render loop; false tells the
// controller to retain the current local draft.
func (m *model) submit(msg ui.InputSubmittedMsg) bool {
	if msg.Submission.Mode == input.ModeCommand && !input.ValidCommandText(msg.Submission.Text) {
		warning := "Command not run - invalid text or terminal controls."
		if key := m.input.keys.Hint("toggle_mode"); key != "" {
			warning += " Use " + key + " for verbatim."
		}
		m.showWarning(warning)
		return false
	}
	if m.tryPost(msg) {
		return true
	}
	m.showWarning("Input not sent - engine lagging")
	return false
}

func (m *model) tryPost(event ui.UIEvent) bool {
	select {
	case m.events <- event:
		return true
	default:
		return false
	}
}

func (m *model) notifySession(event ui.UIEvent) {
	if m.tryPost(event) {
		return
	}
	// Blocking would deadlock the render loop, but a lost event must be
	// visible: it can desync input state or strand a picker callback.
	m.showWarning("UI event dropped - engine lagging")
}

func (m *model) showWarning(message string) {
	m.output.write(text.Red("[WARNING] " + message))
}

// reportScrollState posts the output window's scroll state when it differs
// from the last value Session accepted. It is derived state with one reporter:
// nothing else posts it. A full queue is not a dropped event - the value is
// simply still unreported - so it reports false and the caller retries.
func (m *model) reportScrollState() bool {
	state := ui.ScrollStateChangedMsg{
		Scrolled: !m.output.live,
		NewLines: m.output.newLines,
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
func (m *model) handleScrollKey(msg tea.KeyPressMsg) bool {
	var move func()
	switch {
	case matchesKey(msg, tea.KeyPgUp, 0):
		move = m.output.pageUp
	case matchesKey(msg, tea.KeyPgDown, 0):
		move = m.output.pageDown
	case matchesKey(msg, tea.KeyHome, tea.ModCtrl):
		move = m.output.scrollToTop
	case matchesKey(msg, tea.KeyEnd, tea.ModCtrl):
		move = m.output.scrollToBottom
	default:
		return false
	}
	m.clearCommittedSearchFocus()
	move()
	return true
}

// Search-host effects: the output window half of scrollback search.
// The controller drives the mode; these methods move the output window. They
// never report scroll state themselves: renderIfDue reports whatever position
// the update settles on.

// openSearch snapshots the output window and committed highlight for cancel, then
// returns the temporal origin the search widget should scan around.
func (m *model) openSearch() searchScope {
	m.searchView.snapshot = m.output.saveScroll()
	m.searchView.priorFocus = m.searchView.focus
	m.notifySession(ui.SearchStateChangedMsg(true))

	scope := searchScope{}
	if m.output.scrollback.len() > 0 {
		scope.originSeq = m.searchView.snapshot.bottomSeq
		scope.originSet = true
	}
	if m.searchView.focus != nil {
		scope.resumeSeq = m.searchView.focus.seq
		scope.resumeSet = true
	}
	return scope
}

// applySearchPosition runs after layout, keeping active previews centered and
// settling a close against the final output window rather than an intermediate one.
func (m *model) applySearchPosition(geometryChanged bool) {
	state := &m.searchView
	if !state.positionPending && !(m.input.overlay == overlaySearch && geometryChanged) {
		return
	}
	if state.restore != nil {
		m.output.restoreScroll(*state.restore)
	} else if state.focus != nil {
		m.output.centerOn(state.focus.seq, state.focus.col())
	}
	state.positionPending, state.restore = false, nil
}

// previewSearch centers and highlights the selected match; with no
// match it returns the output window to the pre-search position.
func (m *model) previewSearch(match searchMatch, ok bool) {
	m.searchView.positionPending = true
	m.searchView.restore = nil
	if ok {
		m.searchView.focus = &match
		m.output.setHighlight(match.seq, match.ranges)
	} else {
		m.searchView.focus = nil
		m.output.clearHighlight()
		snapshot := m.searchView.snapshot
		m.searchView.restore = &snapshot
	}
}

// commitSearch keeps the accepted match centered and highlighted after the
// navigator closes. Manual output window navigation clears the marker.
func (m *model) commitSearch() {
	m.searchView.positionPending = true
	if m.searchView.focus != nil {
		m.output.setHighlight(m.searchView.focus.seq, m.searchView.focus.ranges)
	} else {
		m.output.clearHighlight()
	}
	m.searchView.priorFocus = nil
	m.notifySession(ui.SearchStateChangedMsg(false))
}

// cancelSearch restores both the position and any committed highlight that
// existed when the navigator opened.
func (m *model) cancelSearch() {
	m.searchView.positionPending = true
	snapshot := m.searchView.snapshot
	m.searchView.restore = &snapshot
	if m.searchView.priorFocus != nil {
		m.searchView.focus = m.searchView.priorFocus
		m.output.setHighlight(m.searchView.focus.seq, m.searchView.focus.ranges)
	} else {
		m.searchView.focus = nil
		m.output.clearHighlight()
	}
	m.searchView.priorFocus = nil
	m.notifySession(ui.SearchStateChangedMsg(false))
}

// clearCommittedSearchFocus retires the accepted marker before deliberate
// output window navigation. An active search still owns its preview marker.
func (m *model) clearCommittedSearchFocus() {
	if m.input.overlay == overlaySearch || m.searchView.focus == nil {
		return
	}
	m.searchView.focus = nil
	m.output.clearHighlight()
}
