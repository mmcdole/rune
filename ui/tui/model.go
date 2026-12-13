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
// The search widget owns query/results; inputField owns interaction mode.
type searchViewState struct {
	snapshot   scrollPos
	focus      *searchMatch
	priorFocus *searchMatch
	// Navigation waits until Update has applied the final output window size.
	positionPending bool
	restore         bool
}

// Text reports include the cursor, so they supersede cursor-only reports.
type draftChange uint8

const (
	draftUnchanged draftChange = iota
	draftCursorChanged
	draftTextChanged
)

// model is the main Bubble Tea model for the TUI. It routes messages
// between the session and the widgets; input-mode policy lives in
// inputField; layout planning and canvas rendering are separate.
type model struct {
	// Layout
	bars   map[string]*bar // bar namespace
	styles styleSet

	// Widgets
	output *pane
	input  *inputField
	panes  map[string]*pane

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

	// Last values accepted by Session. A full queue leaves them unchanged
	// so the next tick retries with the latest state.
	reportedSize     ui.WindowSizeChangedMsg
	reportedSearch   bool
	reportedScroll   ui.ScrollStateChangedMsg
	pendingDraft     draftChange
	cancelledPickers []int

	// State
	width        int
	height       int
	events       chan<- ui.UIEvent
	mouseEnabled bool
	numpadMode   bool
	initialized  bool
	loading      chan struct{} // closed once startup settings have reached the model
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
//
// A key press renders at once even inside a throttle window: echo of the
// user's own typing is where latency is felt, and keys arrive at human rate,
// so the window still bounds rendering under a server flood.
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
			m.dirty = false
			return m, nil
		}
	}
	beforeInput := m.input.layoutState()
	beforeSize := m.windowSize()
	wasSearching := beforeInput.mode == modeSearch
	beforeOutput := m.output.scrollback.appended
	render, layout := m.dispatch(msg)

	// New state goes out immediately even between frames. Only the render
	// tick retries unchanged state during a flood of unrelated messages.
	searching := m.input.mode == modeSearch
	if m.throttled && (beforeSize != m.windowSize() || wasSearching != searching) {
		m.reportState()
	}
	if !layout && (m.input.layoutState() != beforeInput ||
		(m.output.scrollback.appended != beforeOutput && m.layoutPlan.autoPanes[ui.OutputPaneName])) {
		layout = true
	}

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
		return true, m.layoutPlan.autoPanes[ui.OutputPaneName]
	case setPromptMsg:
		changed := m.output.setPrompt(string(msg))
		return changed, changed && m.layoutPlan.autoPanes[ui.OutputPaneName]
	case commitPromptMsg:
		changed := m.output.commitPrompt(string(msg))
		return changed, changed && m.layoutPlan.autoPanes[ui.OutputPaneName]

	// Pane buffer content. Placement and visibility are layout-tree state
	// and arrive as ui.LayoutTree instead.
	case paneWriteMsg:
		m.pane(msg.name).write(msg.text)
		return true, m.layoutPlan.autoPanes[msg.name]
	case paneReplaceMsg:
		m.dropOutputSearch(msg.name)
		p := m.pane(msg.name)
		p.clear()
		p.write(msg.text)
		return true, m.layoutPlan.autoPanes[msg.name]
	case paneClearMsg:
		m.dropOutputSearch(msg.name)
		if p, ok := m.panes[msg.name]; ok {
			p.clear()
		}
		return true, m.layoutPlan.autoPanes[msg.name]

	// Input control
	case ui.PickerOptions:
		m.input.showPicker(msg)
		return true, false
	case ui.SearchOptions:
		m.input.showSearch(msg)
		return true, false
	case setInputMsg:
		m.pendingDraft = draftUnchanged
		m.input.setText(msg.text, msg.rev)
		return true, false
	case setInputSubmissionMsg:
		m.pendingDraft = draftUnchanged
		m.input.setSubmission(msg.submission, msg.rev)
		return true, false

	// Input primitives (from Lua)
	case setInputCursorMsg:
		// A cursor push supersedes only a pending move. Unsent text still
		// needs to reach Session with this new cursor and revision.
		m.input.setCursor(msg.pos, msg.rev)
		if m.pendingDraft == draftCursorChanged {
			m.pendingDraft = draftUnchanged
		}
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
	if m.input.mode == modeSearch {
		m.input.hideSearch()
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
		if !m.input.selectOlderSearch() {
			m.clearCommittedSearchFocus()
			m.output.scrollUp(wheelScrollLines)
		}
	case tea.MouseWheelDown:
		if !m.input.selectNewerSearch() {
			m.clearCommittedSearchFocus()
			m.output.scrollDown(wheelScrollLines)
		}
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

func (m *model) tryPost(event ui.UIEvent) bool {
	select {
	case m.events <- event:
		return true
	default:
		return false
	}
}

func (m *model) showWarning(message string) {
	m.output.write(text.Red("[WARNING] " + message))
}

func (m *model) windowSize() ui.WindowSizeChangedMsg {
	return ui.WindowSizeChangedMsg{Width: m.width, Height: m.height}
}

// The editor already owns the latest text, cursor and revision. Only build a
// replacement message when there's room, especially for large pasted drafts.
func (m *model) reportDraft() bool {
	if m.pendingDraft == draftUnchanged {
		return true
	}
	if cap(m.events) > 0 && len(m.events) == cap(m.events) {
		return false
	}
	if !m.tryPost(m.input.draftEvent(m.pendingDraft)) {
		return false
	}
	m.pendingDraft = draftUnchanged
	return true
}

func (m *model) reportState() bool {
	size := m.windowSize()
	if size != m.reportedSize {
		if !m.tryPost(size) {
			return false
		}
		m.reportedSize = size
	}
	searching := m.input.mode == modeSearch
	if searching != m.reportedSearch {
		if !m.tryPost(ui.SearchStateChangedMsg(searching)) {
			return false
		}
		m.reportedSearch = searching
	}
	return true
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

// Escape and forced replacements can always dismiss a picker. Retain only
// the IDs whose cancellation could not reach Session.
func (m *model) reportCancellations() bool {
	for len(m.cancelledPickers) > 0 {
		if !m.tryPost(ui.PickerSelectMsg{CallbackID: m.cancelledPickers[0]}) {
			return false
		}
		m.cancelledPickers = m.cancelledPickers[1:]
	}
	m.cancelledPickers = nil
	return true
}

// postInput accepts the whole action or leaves it to the user to retry.
// The model is the only sender. Once the events fit, Session can only
// free more space, so the sends below cannot block.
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
	if !m.reportState() || !m.reportDraft() || cap(m.events)-len(m.events) < len(events) {
		m.showWarning("Input not sent - engine lagging")
		return false
	}
	for _, e := range events {
		m.events <- e
	}
	return true
}

func (m *model) draftChanged(change draftChange) {
	if m.pendingDraft != draftTextChanged {
		m.pendingDraft = change
	}
	if m.reportState() {
		m.reportDraft()
	}
}

func (m *model) cancelPicker(id int) {
	if len(m.cancelledPickers) == 0 && m.tryPost(ui.PickerSelectMsg{CallbackID: id}) {
		return
	}
	m.cancelledPickers = append(m.cancelledPickers, id)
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
// inputField drives the mode; these methods move the output window. They
// never report scroll state themselves: renderIfDue reports whatever position
// the update settles on.

// openSearch snapshots the output window and committed highlight for cancel, then
// returns the temporal origin the search widget should scan around.
func (m *model) openSearch() searchScope {
	m.searchView.snapshot = m.output.saveScroll()
	m.searchView.priorFocus = m.searchView.focus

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

// previewSearch centers and highlights the selected match; with no
// match it returns the output window to the pre-search position.
func (m *model) previewSearch(match searchMatch, ok bool) {
	m.searchView.positionPending = true
	m.searchView.restore = !ok
	if ok {
		m.setSearchFocus(&match)
	} else {
		m.setSearchFocus(nil)
	}
}

// commitSearch keeps the accepted match centered and highlighted after the
// navigator closes. Manual output window navigation clears the marker.
func (m *model) commitSearch() { m.endSearch(m.searchView.focus) }

// cancelSearch restores both the position and any committed highlight that
// existed when the navigator opened.
func (m *model) cancelSearch() {
	m.searchView.restore = true
	m.endSearch(m.searchView.priorFocus)
}

// endSearch closes the navigator with focus as the highlighted match, if any.
func (m *model) endSearch(focus *searchMatch) {
	m.searchView.positionPending = true
	m.setSearchFocus(focus)
	m.searchView.priorFocus = nil
}

// --- Search view helpers ---

// clearCommittedSearchFocus retires the accepted marker before deliberate
// output window navigation. An active search still owns its preview marker.
func (m *model) clearCommittedSearchFocus() {
	if m.input.mode == modeSearch || m.searchView.focus == nil {
		return
	}
	m.setSearchFocus(nil)
}

// applySearchPosition runs after layout, keeping active previews centered and
// settling a close against the final output window rather than an intermediate one.
func (m *model) applySearchPosition(geometryChanged bool) {
	state := &m.searchView
	if !state.positionPending && !(m.input.mode == modeSearch && geometryChanged) {
		return
	}
	if state.restore {
		m.output.restoreScroll(state.snapshot)
	} else if state.focus != nil {
		m.output.centerOn(state.focus.seq, state.focus.col())
	}
	state.positionPending, state.restore = false, false
}

// setSearchFocus updates the highlighted search match in the output pane.
func (m *model) setSearchFocus(focus *searchMatch) {
	m.searchView.focus = focus
	if focus != nil {
		m.output.setHighlight(focus.seq, focus.ranges)
	} else {
		m.output.clearHighlight()
	}
}
