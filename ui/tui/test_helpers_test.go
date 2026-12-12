package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// --- Model and layout helpers ---

// normalized returns tree with production's axis-aware size defaults, as
// Session delivers it. Test fixtures are always valid, so an error panics.
func normalized(tree ui.LayoutTree) ui.LayoutTree {
	normal, err := ui.NormalizeLayoutTree(tree)
	if err != nil {
		panic(fmt.Sprintf("test layout is invalid: %v", err))
	}
	return normal
}

// newTestModel builds a model with a sized window and enough
// scrollback to scroll.
func newTestModel(t *testing.T) *model {
	t.Helper()

	events := make(chan ui.UIEvent, 256)
	m := newModel(events)

	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(*model)

	for i := 0; i < 100; i++ {
		next, _ = m.Update(printLineMsg(fmt.Sprintf("line %d", i)))
		m = next.(*model)
	}
	return m
}

// newBareModel builds a sized model with an empty scrollback, for
// tests that assert on exact line counts and ordering.
func newBareModel(t *testing.T) *model {
	t.Helper()

	events := make(chan ui.UIEvent, 64)
	m := newModel(events)

	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return next.(*model)
}

// newThrottledModel builds a sized model with the production render interval,
// then ends the throttle window its setup started so each test starts idle.
func newThrottledModel(t testing.TB) *model {
	t.Helper()
	m := newModel(make(chan ui.UIEvent, 4096))
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(renderTick{})
	if m.throttled || m.dirty {
		t.Fatal("test setup did not settle the render throttle")
	}
	return m
}

func addPane(t *testing.T, m *model, name string, lines ...string) {
	t.Helper()
	pane := m.pane(name)
	for _, line := range lines {
		pane.write(line)
	}
	m.applyLayout()
	m.render()
}

func resizeModel(t *testing.T, m *model, width, height int) *model {
	t.Helper()
	next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return next.(*model)
}

func setLayout(m *model, root ui.LayoutNode) {
	m.layout = normalized(ui.LayoutTree{Root: root})
	m.applyLayout()
	m.render()
}

func findLeaf(t *testing.T, plan layoutPlan, kind string, name string) *resolvedNode {
	t.Helper()
	for _, leaf := range plan.leaves {
		if (leaf.node.Type == ui.LayoutTypePane) != (kind == ui.LayoutTypePane) {
			continue
		}
		if kind == ui.LayoutTypePane {
			if leaf.node.Name == name {
				return leaf
			}
		} else {
			leafName := leaf.node.Type
			if leaf.node.Type == ui.LayoutTypeBar {
				leafName = leaf.node.Name
			}
			if leafName == name {
				return leaf
			}
		}
	}
	t.Fatalf("leaf %q was not placed", name)
	return nil
}

func assertExactBlock(t *testing.T, rendered string, width, height int) []string {
	t.Helper()
	rows := strings.Split(rendered, "\n")
	if len(rows) != height {
		t.Fatalf("rendered height = %d, want %d", len(rows), height)
	}
	for row, content := range rows {
		if got := ansi.StringWidth(content); got != width {
			t.Fatalf("row %d width = %d, want %d: %q", row, got, width, content)
		}
	}
	return rows
}

func wantScrollback(t *testing.T, m *model, want ...string) {
	t.Helper()
	if got := m.output.scrollback.len(); got != len(want) {
		t.Fatalf("scrollback has %d lines, want %d", got, len(want))
	}
	for i, w := range want {
		if got := m.output.scrollback.at(i); got != w {
			t.Fatalf("scrollback[%d] = %q, want %q", i, got, w)
		}
	}
}

// wantOutputRows asserts the rendered output window, ignoring the blank
// rows that pad the top of a short scrollback.
func wantOutputRows(t *testing.T, m *model, want ...string) {
	t.Helper()
	rows := strings.Split(m.output.view(), "\n")
	for len(rows) > 0 && rows[0] == "" {
		rows = rows[1:]
	}
	if len(rows) != len(want) {
		t.Fatalf("output shows %d rows %q, want %q", len(rows), rows, want)
	}
	for i, w := range want {
		if rows[i] != w {
			t.Fatalf("output row %d = %q, want %q (rows %q)", i, rows[i], w, rows)
		}
	}
}

func newTestBuffer(lines ...string) *scrollback {
	buf := newScrollback(1000)
	for _, l := range lines {
		buf.append(l)
	}
	return buf
}

func containedInputLayout(border ui.PaneBorder, inputSize ui.LayoutSize, gap int) ui.LayoutNode {
	none := ""
	return ui.LayoutNode{Type: ui.LayoutTypeRow, Dividers: true, Gap: gap, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: "left", Border: ui.PaneBorderNone, Size: ui.Cells(5)},
		{Type: ui.LayoutTypeColumn, Gap: gap, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: border, Title: &none},
			{Type: ui.LayoutTypeInput, Size: inputSize},
		}},
		{Type: ui.LayoutTypePane, Name: "right", Border: ui.PaneBorderNone, Size: ui.Cells(5)},
	}}
}

// The upper and lower splits intentionally differ, as in the reported layout.
func staggeredLayout() ui.LayoutNode {
	pane := func(name string, size ui.LayoutSize) ui.LayoutNode {
		return ui.LayoutNode{Type: ui.LayoutTypePane, Name: name, Border: ui.PaneBorderNone, Size: size}
	}
	return ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypeRow, Size: ui.Cells(6), Dividers: true, Children: []ui.LayoutNode{
			pane("map", ui.Cells(12)), pane("chat", ui.Fraction(1)), pane("targets", ui.Cells(22)),
		}},
		{Type: ui.LayoutTypeSeparator, Size: ui.AutoSize()},
		{Type: ui.LayoutTypeRow, Dividers: true, Children: []ui.LayoutNode{
			pane("stats", ui.Cells(16)),
			{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
				pane(ui.OutputPaneName, ui.Fraction(1)),
				{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
			}},
			pane("group", ui.Cells(18)),
		}},
	}}
}

// --- Input harness and key helpers ---

// recordingSearchEffects records search calls so tests can
// assert the settle-exactly-once invariant.
type recordingSearchEffects struct {
	opens    int
	scope    searchScope
	previews []bool // ok flag of each previewSearch call
	commits  int
	cancels  int
}

func (r *recordingSearchEffects) openSearch() searchScope {
	r.opens++
	return r.scope
}
func (r *recordingSearchEffects) previewSearch(_ searchMatch, ok bool) {
	r.previews = append(r.previews, ok)
}
func (r *recordingSearchEffects) commitSearch() { r.commits++ }
func (r *recordingSearchEffects) cancelSearch() { r.cancels++ }

// inputHarness drives an inputField directly, recording UI events
// and submitted lines.
type inputHarness struct {
	recordingSearchEffects
	in         *inputField
	events     []ui.UIEvent
	submitted  []input.Submission
	nextDrafts []string
	accept     bool
	buf        *scrollback
}

func newInputHarness() *inputHarness {
	h := &inputHarness{
		accept: true,
		buf:    newScrollback(100),
	}
	styles := defaultStyles()
	h.in = newInputField(styles, newSearch(h.buf, styles))
	h.in.host = h
	return h
}

func (h *inputHarness) cancelPicker(id int)             { h.notifySession(ui.PickerSelectMsg{CallbackID: id}) }
func (h *inputHarness) draftChanged(change draftChange) { h.notifySession(h.in.draftEvent(change)) }
func (h *inputHarness) notifySession(ev ui.UIEvent)     { h.events = append(h.events, ev) }
func (h *inputHarness) postInput(events ...ui.UIEvent) bool {
	for _, e := range events {
		if msg, ok := e.(ui.InputSubmittedMsg); ok {
			// Rejection tests inspect the attempted submission too.
			h.submitted = append(h.submitted, msg.Submission)
			h.nextDrafts = append(h.nextDrafts, msg.NextDraft)
		} else if h.accept {
			h.notifySession(e)
		}
	}
	return h.accept
}
func (h *inputHarness) handleScrollKey(tea.KeyPressMsg) bool { return false }

func (h *inputHarness) inputChanges() []ui.InputChangedMsg {
	var out []ui.InputChangedMsg
	for _, ev := range h.events {
		if changed, ok := ev.(ui.InputChangedMsg); ok {
			out = append(out, changed)
		}
	}
	return out
}

func (h *inputHarness) executeBinds() []ui.ExecuteBindMsg {
	var out []ui.ExecuteBindMsg
	for _, ev := range h.events {
		if bind, ok := ev.(ui.ExecuteBindMsg); ok {
			out = append(out, bind)
		}
	}
	return out
}

func (h *inputHarness) pickerSelects() []ui.PickerSelectMsg {
	var out []ui.PickerSelectMsg
	for _, ev := range h.events {
		if sel, ok := ev.(ui.PickerSelectMsg); ok {
			out = append(out, sel)
		}
	}
	return out
}

func keyPress(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code}
}

func ctrlPress(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Mod: tea.ModCtrl}
}

func textPress(text string) tea.KeyPressMsg {
	code := tea.KeyExtended
	if runes := []rune(text); len(runes) == 1 {
		code = runes[0]
		if code == ' ' {
			code = tea.KeySpace
		}
	}
	return tea.KeyPressMsg{Code: code, Text: text}
}

func altGrPress(code rune, text string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Text: text, Mod: tea.ModCtrl | tea.ModAlt}
}

var pickerTestItems = []ui.PickerItem{
	{Text: "/connect", Value: "/connect"},
	{Text: "/disconnect", Value: "/disconnect"},
}

func newTestInput(width int) *inputField {
	styles := defaultStyles()
	in := newInputField(styles, newSearch(newScrollback(100), styles))
	in.setSize(width, in.measureHeight(width, ui.MaxLayoutCells))
	return in
}

func inputLabels(in *inputField) string {
	var labels []string
	for _, lbl := range in.labels() {
		labels = append(labels, text.StripANSI(lbl.text))
	}
	return strings.Join(labels, "\n")
}

// --- Render fixtures ---

// Fixtures have fixed history, dimensions, and content; setup is never timed.
// No benchmark waits for a wall-clock frame timer. Explicit ticks make the
// amount of work per operation independent of the machine's speed.
func renderFixture(width, height int, sidebar bool) *model {
	m := newModel(make(chan ui.UIEvent, 4096))
	m.width, m.height, m.initialized = width, height, true
	if sidebar {
		m.layout = normalized(ui.LayoutTree{Root: ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeRow, Dividers: true, Children: []ui.LayoutNode{
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
				{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(width / 3)},
			}},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		}}})
	}
	m.applyLayout()
	for n := range 200 {
		line := fmt.Sprintf("\x1b[32mRoom %03d\x1b[0m: a \x1b[1;31mdragon\x1b[0m watches the northern gate.", n)
		m.output.write(line)
		if sidebar {
			m.pane("chat").write(line)
		}
	}
	m.output.setPrompt("HP:100 >")
	m.applyLayout()
	m.render()
	return m
}

func autoLayoutFixture(kind string, draft int) *model {
	m := renderFixture(270, 66, false)
	output := ui.LayoutNode{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone}
	input := ui.LayoutNode{Type: ui.LayoutTypeInput, Size: ui.AutoSize()}
	chat := ui.LayoutNode{Type: ui.LayoutTypePane, Name: "chat", Size: ui.AutoSize()}
	if kind == "auto_side" {
		m.layout.Root = ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{chat, output, input}}
	} else if kind == "input_beside_pane" {
		chat.Size = ui.Cells(90)
		input.Size = ui.Fraction(1)
		m.layout.Root = ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{output,
			{Type: ui.LayoutTypeRow, Size: ui.AutoSize(), Children: []ui.LayoutNode{input, chat}},
		}}
	}
	if _, err := ui.NormalizeLayoutTree(m.layout); err != nil {
		panic(err)
	}
	m.pane("chat").write("chat line")
	if draft > 0 {
		m.input.setValue(strings.Repeat("say This is an unchanged draft line.\n", draft))
	}
	m.applyLayout()
	m.render()
	m.renderInterval, m.throttled = defaultRenderInterval, true
	return m
}
