package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

func TestOutputPaneImplementsPaneLifecycle(t *testing.T) {
	m := newBareModel(t)

	output, ok := m.panes[ui.OutputPaneName]
	if !ok {
		t.Fatal("output pane was not pre-created")
	}
	if output != m.output {
		t.Fatal("output registry entry does not preserve controller identity")
	}

	if m.pane(ui.OutputPaneName) != output {
		t.Fatal("looking up output replaced the reserved pane")
	}

	next, _ := m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: "visible"})
	m = next.(*Model)
	wantScrollback(t, m, "visible")

	// Visibility is placement state: hiding the output pane node in the
	// pushed tree unplaces it, while the buffer keeps accepting writes.
	hidden, found, changed := m.layout.WithPaneVisibility(ui.OutputPaneName, false)
	if !found || !changed {
		t.Fatalf("WithPaneVisibility(output, false) = found %v changed %v", found, changed)
	}
	next, _ = m.Update(layoutUpdate(hidden))
	m = next.(*Model)
	if !m.layoutPlan.output.Empty() {
		t.Fatalf("hidden output remains placed: rect=%v", m.layoutPlan.output)
	}
	next, _ = m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: "hidden"})
	m = next.(*Model)
	wantScrollback(t, m, "visible", "hidden")

	shown, _, _ := m.layout.WithPaneVisibility(ui.OutputPaneName, true)
	next, _ = m.Update(layoutUpdate(shown))
	m = next.(*Model)
	if m.layoutPlan.output.Empty() {
		t.Fatal("shown output is unplaced")
	}

	var rows []string
	for i := 0; i < 40; i++ {
		rows = append(rows, fmt.Sprintf("row %02d", i))
	}
	next, _ = m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: strings.Join(rows, "\n")})
	m = next.(*Model)
	next, _ = m.Update(paneScrollToTopMsg{Name: ui.OutputPaneName})
	m = next.(*Model)
	if m.output.Mode() != ModeScrolled {
		t.Fatal("output pane did not honor pane scroll-to-top")
	}
	next, _ = m.Update(paneScrollToBottomMsg{Name: ui.OutputPaneName})
	m = next.(*Model)
	if m.output.Mode() != ModeLive {
		t.Fatal("output pane did not honor pane scroll-to-bottom")
	}
}

func TestOutputBeforeFirstWindowSizeUsesBoundedStartupWidth(t *testing.T) {
	m := NewModel(make(chan ui.UIEvent, 16))
	line := strings.Repeat("x", 80+7)

	next, _ := m.Update(printLineMsg(line))
	m = next.(*Model)
	if got := m.output.Width(); got != 80 {
		t.Fatalf("pre-size output width = %d, want startup width 80", got)
	}
	wantScrollback(t, m, line)

	m = resizeModel(t, m, 120, 20)
	wantOutputRows(t, m, line)
}

func TestOutputPaneBuffersWhileHiddenOrUnplaced(t *testing.T) {
	m := resizeModel(t, NewModel(make(chan ui.UIEvent, 64)), 20, 8)

	next, _ := m.Update(layoutUpdate(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Cells(12), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "side", Size: ui.Cells(8), Border: ui.PaneBorderNone},
		},
	}}))
	m = next.(*Model)
	if got := m.layoutPlan.output.Dx(); got != 12 {
		t.Fatalf("placed output width = %d, want 12", got)
	}
	if got := m.output.Width(); got != 12 {
		t.Fatalf("append width after placement = %d, want 12", got)
	}

	next, _ = m.Update(paneClearMsg{Name: ui.OutputPaneName})
	m = next.(*Model)
	hiddenOutput, _, _ := m.layout.WithPaneVisibility(ui.OutputPaneName, false)
	next, _ = m.Update(layoutUpdate(hiddenOutput))
	m = next.(*Model)
	next, _ = m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: strings.Repeat("a", 14)})
	m = next.(*Model)
	if got := m.output.Width(); got != 12 {
		t.Fatalf("hidden output changed retained width to %d", got)
	}
	wantScrollback(t, m, strings.Repeat("a", 14))

	next, _ = m.Update(layoutUpdate(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	}}))
	m = next.(*Model)
	if !m.layoutPlan.output.Empty() {
		t.Fatalf("layout without output placed it at %v", m.layoutPlan.output)
	}
	next, _ = m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: strings.Repeat("b", 14)})
	m = next.(*Model)
	if got := m.output.Width(); got != 12 {
		t.Fatalf("unplaced output changed retained width to %d", got)
	}
	wantScrollback(t, m, strings.Repeat("a", 14), strings.Repeat("b", 14))

	next, _ = m.Update(layoutUpdate(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone,
	}}))
	m = next.(*Model)
	if got := m.output.Width(); got != 20 {
		t.Fatalf("new output placement retained dirty width %d, want 20", got)
	}
	next, _ = m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: strings.Repeat("c", 18)})
	m = next.(*Model)
	wantOutputRows(t, m, strings.Repeat("a", 14), strings.Repeat("b", 14), strings.Repeat("c", 18))
}

func TestClearOutputPaneResetsSearchAndScrollingButPreservesPrompt(t *testing.T) {
	m := newBareModel(t)
	normalOutput := m.layoutPlan.output

	next, _ := m.Update(setPromptMsg("HP> "))
	m = next.(*Model)
	var rows []string
	for i := 0; i < 40; i++ {
		rows = append(rows, fmt.Sprintf("row %02d", i))
	}
	rows[8] = "hidden thief"
	next, _ = m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: strings.Join(rows, "\n")})
	m = next.(*Model)
	next, _ = m.Update(paneScrollToTopMsg{Name: ui.OutputPaneName})
	m = next.(*Model)
	if m.output.Mode() != ModeScrolled {
		t.Fatal("test setup did not scroll output")
	}
	next, _ = m.Update(showSearchMsg{options: ui.SearchOptions{Query: "thief"}})
	m = next.(*Model)
	if !m.input.SearchActive() || m.searchView.focus == nil {
		t.Fatal("test setup did not establish an active output search")
	}
	if m.layoutPlan.output == normalOutput {
		t.Fatal("test setup did not resize output for search")
	}

	next, _ = m.Update(paneClearMsg{Name: ui.OutputPaneName})
	m = next.(*Model)
	if got := m.output.Scrollback().Count(); got != 0 {
		t.Fatalf("clear left %d scrollback rows", got)
	}
	if m.input.SearchActive() || m.searchView.focus != nil || m.searchView.priorFocus != nil {
		t.Fatalf("clear retained search state: active=%v state=%+v", m.input.SearchActive(), m.searchView)
	}
	if m.layoutPlan.output != normalOutput {
		t.Fatal("clear did not restore output geometry after closing search")
	}
	if mode := m.output.Mode(); mode != ModeLive {
		t.Fatalf("clear left output window mode %v, want live", mode)
	}
	if got := m.output.NewLineCount(); got != 0 {
		t.Fatalf("clear left new-line count %d", got)
	}
	if got := m.output.Prompt(); got != "HP> " {
		t.Fatalf("clear changed prompt to %q", got)
	}
	if got := runetext.StripANSI(m.output.View()); !strings.Contains(got, "HP> ") {
		t.Fatalf("preserved prompt is absent from output view: %q", got)
	}
}

func TestOrdinaryPaneLifecycle(t *testing.T) {
	m := newBareModel(t)
	next, _ := m.Update(layoutUpdate(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "chat", Border: ui.PaneBorderNone},
		},
	}}))
	m = next.(*Model)

	chat, ok := m.panes["chat"]
	if !ok {
		t.Fatal("placing an ordinary pane did not create its buffer")
	}
	findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat")

	// A hidden placement is pruned from the plan while the buffer keeps
	// accepting writes.
	hiddenChat, found, _ := m.layout.WithPaneVisibility("chat", false)
	if !found {
		t.Fatal("chat placement was not found in the installed tree")
	}
	next, _ = m.Update(layoutUpdate(hiddenChat))
	m = next.(*Model)
	next, _ = m.Update(paneWriteMsg{Name: "chat", Text: "oldest\nmiddle\nnewest"})
	m = next.(*Model)
	chat.SetSize(20, 3)
	if got := chat.View(); got != "oldest\nmiddle\nnewest" {
		t.Fatalf("hidden ordinary pane did not buffer writes: %q", got)
	}
	for _, leaf := range m.layoutPlan.leaves {
		if leaf.node.Type == ui.LayoutTypePane && leaf.widget == chat {
			t.Fatal("hidden pane placement still resolved")
		}
	}

	shownChat, _, _ := m.layout.WithPaneVisibility("chat", true)
	next, _ = m.Update(layoutUpdate(shownChat))
	m = next.(*Model)
	findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat")
	// Only history taller than the pane can scroll.
	next, _ = m.Update(paneWriteMsg{Name: "chat", Text: strings.Repeat("more\n", 40)})
	m = next.(*Model)
	next, _ = m.Update(paneScrollToTopMsg{Name: "chat"})
	m = next.(*Model)
	if !strings.Contains(chat.Title(), "scroll") {
		t.Fatalf("ordinary pane title does not expose scrolled state: %q", chat.Title())
	}
	next, _ = m.Update(paneScrollToBottomMsg{Name: "chat"})
	m = next.(*Model)
	if got := chat.Title(); got != "chat" {
		t.Fatalf("ordinary pane did not return to live state: %q", got)
	}

	_, _ = m.Update(paneClearMsg{Name: "chat"})
	chat.SetSize(20, 1)
	if got := chat.View(); got != "" {
		t.Fatalf("ordinary pane clear left content %q", got)
	}
}

// TestReplaceOutputPaneIsOneClearAndWrite: a replace behaves like clear
// (search dropped, output window live, prompt kept) and
// then holds only the new rows, all within one Update.
func TestReplaceOutputPaneIsOneClearAndWrite(t *testing.T) {
	m := newBareModel(t)
	normalOutput := m.layoutPlan.output

	next, _ := m.Update(setPromptMsg("HP> "))
	m = next.(*Model)
	var rows []string
	for i := 0; i < 40; i++ {
		rows = append(rows, fmt.Sprintf("row %02d", i))
	}
	rows[8] = "hidden thief"
	next, _ = m.Update(paneWriteMsg{Name: ui.OutputPaneName, Text: strings.Join(rows, "\n")})
	m = next.(*Model)
	next, _ = m.Update(paneScrollToTopMsg{Name: ui.OutputPaneName})
	m = next.(*Model)
	next, _ = m.Update(showSearchMsg{options: ui.SearchOptions{Query: "thief"}})
	m = next.(*Model)
	if !m.input.SearchActive() || m.output.Mode() != ModeScrolled {
		t.Fatal("test setup did not scroll and search output")
	}
	if m.layoutPlan.output == normalOutput {
		t.Fatal("test setup did not resize output for search")
	}
	next, _ = m.Update(paneReplaceMsg{Name: ui.OutputPaneName, Text: "first\nsecond"})
	m = next.(*Model)
	if got := m.output.Scrollback().Count(); got != 2 {
		t.Fatalf("replace left %d scrollback rows, want the two new rows", got)
	}
	if got := m.output.Scrollback().At(0) + "|" + m.output.Scrollback().At(1); got != "first|second" {
		t.Fatalf("replace rows = %q", got)
	}
	if m.input.SearchActive() || m.searchView.focus != nil {
		t.Fatal("replace retained search state")
	}
	if m.layoutPlan.output != normalOutput {
		t.Fatal("replace did not restore output geometry after closing search")
	}
	if mode := m.output.Mode(); mode != ModeLive {
		t.Fatalf("replace left output window mode %v, want live", mode)
	}
	if got := m.output.Prompt(); got != "HP> " {
		t.Fatalf("replace dropped the live prompt: %q", got)
	}
}

// TestReplaceOrdinaryPaneCreatesAndSnapsToLive covers the non-output pane
// contract: replace creates a missing buffer like write and returns a
// scrolled pane to live tailing with only the new content.
func TestReplaceOrdinaryPaneCreatesAndSnapsToLive(t *testing.T) {
	m := newBareModel(t)
	next, _ := m.Update(paneReplaceMsg{Name: "status", Text: "HP 10"})
	m = next.(*Model)
	status, ok := m.panes["status"]
	if !ok {
		t.Fatal("replace did not create the pane")
	}
	status.SetSize(20, 1)
	if got := status.View(); got != "HP 10" {
		t.Fatalf("created pane content = %q", got)
	}

	next, _ = m.Update(paneWriteMsg{Name: "status", Text: "a\nb\nc"})
	m = next.(*Model)
	next, _ = m.Update(paneScrollToTopMsg{Name: "status"})
	m = next.(*Model)
	if !strings.Contains(status.Title(), "scroll") {
		t.Fatal("test setup did not scroll the pane")
	}
	m.Update(paneReplaceMsg{Name: "status", Text: "HP 11\nMP 5"})
	if got := status.Title(); got != "status" {
		t.Fatalf("replace left the pane scrolled: %q", got)
	}
	status.SetSize(20, 2)
	if got := status.View(); got != "HP 11\nMP 5" {
		t.Fatalf("replaced pane content = %q", got)
	}
}

func newTestPane(width, height int, lines ...string) (*Pane, *Scrollback) {
	v := NewPane(ui.OutputPaneName, 1000, DefaultStyles())
	buf := v.Scrollback()
	v.SetSize(width, height)
	for _, l := range lines {
		buf.Append(l)
		v.onNewLines(1)
	}
	return v, buf
}

func viewRows(v *Pane) []string {
	return strings.Split(v.View(), "\n")
}

func TestPanePromptFitsSingleRow(t *testing.T) {
	v, _ := newTestPane(20, 1, "history")
	v.SetPrompt("HP>")
	if got := v.View(); got != "HP>" {
		t.Fatalf("one-row output = %q, want prompt without an extra row", got)
	}
}

func TestPaneResizeClampsScrolledWindowToVisibleHistory(t *testing.T) {
	lines := make([]string, 10)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	v, buffer := newTestPane(40, 2, lines...)
	v.ScrollToTop()
	if rows := viewRows(v); rows[0] != "line 1" || rows[1] != "line 2" {
		t.Fatalf("top window = %q, want lines 1-2", rows)
	}

	v.SetSize(40, 5)
	rows := viewRows(v)
	for i := 0; i < 5; i++ {
		if rows[i] != lines[i] {
			t.Fatalf("grown output window row %d = %q, want %q (all rows %q)", i, rows[i], lines[i], rows)
		}
	}

	buffer.Append("line 11")
	v.onNewLines(1)
	if v.NewLineCount() != 1 {
		t.Fatalf("new line count = %d, want 1 while scrolled", v.NewLineCount())
	}
	v.SetSize(40, 20)
	if v.Mode() != ModeLive || v.NewLineCount() != 0 {
		t.Fatalf("fully expanded output window = mode %v new %d, want live zero state",
			v.Mode(), v.NewLineCount())
	}
}

func TestPaneScrollDistancesCannotInvertOrOverflow(t *testing.T) {
	v, _ := newTestPane(40, 2, "one", "two", "three", "four", "five")
	v.ScrollUp(1)
	before := v.SaveScroll()
	v.ScrollUp(-1)
	v.ScrollDown(-1)
	if v.SaveScroll() != before {
		t.Fatalf("negative distance moved the window from %+v to %+v", before, v.SaveScroll())
	}
	v.ScrollUp(int(^uint(0) >> 1))
	if rows := viewRows(v); rows[0] != "one" || rows[1] != "two" {
		t.Fatalf("huge distance window = %q, want the oldest full window", rows)
	}
}

func TestPaneLiveShowsNewestLines(t *testing.T) {
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	v, _ := newTestPane(40, 3, lines...)

	rows := viewRows(v)
	want := []string{"line 8", "line 9", "line 10"}
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d: %q", len(rows), rows)
	}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("row %d = %q, want %q", i, rows[i], w)
		}
	}
}

func TestPanePadsTopWhenContentShort(t *testing.T) {
	v, _ := newTestPane(40, 4, "only line")

	rows := viewRows(v)
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows, got %d: %q", len(rows), rows)
	}
	for i := 0; i < 3; i++ {
		if rows[i] != "" {
			t.Errorf("row %d should be blank padding, got %q", i, rows[i])
		}
	}
	if rows[3] != "only line" {
		t.Errorf("bottom row = %q, want %q", rows[3], "only line")
	}
}

func TestPanePromptTakesBottomRowInLiveMode(t *testing.T) {
	v, _ := newTestPane(40, 3, "one", "two", "three", "four")
	v.SetPrompt("HP:100> ")

	rows := viewRows(v)
	if rows[len(rows)-1] != "HP:100> " {
		t.Errorf("bottom row = %q, want the prompt", rows[len(rows)-1])
	}
	// Prompt displaces one content row: only the two newest lines fit.
	if rows[0] != "three" || rows[1] != "four" {
		t.Errorf("content rows = %q, want [three four]", rows[:2])
	}

	// Scrolled mode hides the prompt overlay.
	v.ScrollUp(2)
	for _, row := range viewRows(v) {
		if strings.Contains(row, "HP:100>") {
			t.Errorf("prompt should not render while scrolled, got %q", row)
		}
	}
}

func TestPaneScrollAnchorsWhileNewLinesArrive(t *testing.T) {
	v, buf := newTestPane(40, 2, "one", "two", "three", "four", "five", "six")

	v.ScrollUp(3)
	if v.Mode() != ModeScrolled {
		t.Fatal("expected scrolled mode")
	}
	before := viewRows(v)

	buf.Append("seven")
	v.onNewLines(1)
	buf.Append("eight")
	v.onNewLines(1)

	after := viewRows(v)
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("scrolled view moved: %q -> %q", before, after)
		}
	}
	if v.NewLineCount() != 2 {
		t.Errorf("NewLineCount = %d, want 2", v.NewLineCount())
	}

	v.ScrollToBottom()
	rows := viewRows(v)
	if rows[len(rows)-1] != "eight" {
		t.Errorf("ScrollToBottom should land on the newest line, got %q", rows)
	}
	if v.Mode() != ModeLive || v.NewLineCount() != 0 {
		t.Error("ScrollToBottom must restore live mode and clear the counter")
	}
}

func TestPanePagingClampsAndRestoresLive(t *testing.T) {
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	v, _ := newTestPane(40, 4, lines...)

	// Page up far past the top: clamps to the oldest full window.
	for i := 0; i < 10; i++ {
		v.PageUp()
	}
	rows := viewRows(v)
	if rows[0] != "line 1" {
		t.Errorf("over-paging should clamp to the top, got %q", rows)
	}

	// One page down at a time eventually returns to live mode.
	for i := 0; i < 10; i++ {
		v.PageDown()
	}
	if v.Mode() != ModeLive {
		t.Error("paging to the bottom must restore live mode")
	}
	rows = viewRows(v)
	if rows[len(rows)-1] != "line 10" {
		t.Errorf("live view should end at the newest line, got %q", rows)
	}
}

func TestPaneScrollToTop(t *testing.T) {
	v, _ := newTestPane(40, 2, "one", "two", "three", "four")
	v.ScrollToTop()
	rows := viewRows(v)
	if rows[0] != "one" || rows[1] != "two" {
		t.Errorf("ScrollToTop view = %q, want the two oldest lines", rows)
	}
	if v.Mode() != ModeScrolled {
		t.Error("ScrollToTop with history should enter scrolled mode")
	}
}

func TestPaneClipsOverlongRows(t *testing.T) {
	long := strings.Repeat("x", 100)
	styledLong := "\x1b[1;31m" + strings.Repeat("y", 100) + "\x1b[m"
	v, _ := newTestPane(20, 2, long, styledLong)
	v.SetPrompt("")

	for i, row := range viewRows(v) {
		if got := ansi.StringWidth(row); got > 20 {
			t.Errorf("row %d is %d cols wide, must be <= 20", i, got)
		}
	}
}

func TestPaneEmptyBufferRendersBlankRows(t *testing.T) {
	v, _ := newTestPane(40, 3)
	rows := viewRows(v)
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d: %q", len(rows), rows)
	}
	for i, r := range rows {
		if r != "" {
			t.Errorf("row %d should be blank, got %q", i, r)
		}
	}
}

// An output window left scrolled while the full ring buffer evicts its anchor
// rows must pin to the oldest surviving window and keep its exact
// geometry. The offset used to grow past the buffer unclamped, and View
// then emitted more rows than its assigned height, corrupting the frame
// (issue #60).
func TestPaneScrolledSurvivesRingBufferEviction(t *testing.T) {
	v := NewPane(ui.OutputPaneName, 8, DefaultStyles())
	buf := v.Scrollback()
	v.SetSize(40, 3)
	for i := 1; i <= 8; i++ {
		buf.Append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.ScrollToTop() // anchored on lines 1-3
	if v.Mode() != ModeScrolled {
		t.Fatal("expected scrolled mode after ScrollToTop")
	}

	// Push far past the anchor: lines 1-32 are evicted, 33-40 survive.
	for i := 9; i <= 40; i++ {
		buf.Append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	rows := viewRows(v)
	if len(rows) != 3 {
		t.Fatalf("View emitted %d rows, want exactly the assigned 3: %q", len(rows), rows)
	}
	want := []string{"line 33", "line 34", "line 35"}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("row %d = %q, want %q (view should pin to the oldest surviving rows)", i, rows[i], w)
		}
	}
	if v.Mode() != ModeScrolled {
		t.Error("eviction must not silently return the output window to live mode")
	}

	v.ScrollToBottom()
	rows = viewRows(v)
	if rows[len(rows)-1] != "line 40" {
		t.Errorf("ScrollToBottom after eviction should land on the newest line, got %q", rows)
	}
}

// View must never emit more rows than its height, whatever state the
// anchor is in - the output-height backstop behind the anchor clamp.
func TestPaneViewNeverExceedsHeight(t *testing.T) {
	v, _ := newTestPane(40, 3, "a", "b", "c", "d", "e")
	v.live, v.anchorSeq, v.anchorCol = false, 999, 999
	before := v.SaveScroll()

	rows := viewRows(v)
	if len(rows) != 3 {
		t.Fatalf("View emitted %d rows with a corrupt anchor, want 3: %q", len(rows), rows)
	}
	v.View() // The cached path must preserve the same navigation state.
	if v.anchorSeq != 999 || v.SaveScroll() != before {
		t.Fatal("rendering changed scroll state")
	}
}

func TestScrollbackBufferWrapsAtCapacity(t *testing.T) {
	buf := NewScrollback(3)
	for i := 1; i <= 5; i++ {
		buf.Append(fmt.Sprintf("line %d", i))
	}
	if buf.Count() != 3 {
		t.Fatalf("Count = %d, want 3", buf.Count())
	}
	want := []string{"line 3", "line 4", "line 5"}
	for i, w := range want {
		if buf.At(i) != w {
			t.Errorf("At(%d) = %q, want %q", i, buf.At(i), w)
		}
	}
	if buf.At(-1) != "" || buf.At(3) != "" {
		t.Error("out-of-range At should return empty string")
	}
}

func TestScrollbackBufferSeqSurvivesEviction(t *testing.T) {
	buf := NewScrollback(5)
	for i := 1; i <= 8; i++ {
		buf.Append(fmt.Sprintf("line %d", i))
	}
	// Lines 4-8 survive; seq numbers are 3-7 (0-based from first append).
	if got := buf.Seq(0); got != 3 {
		t.Errorf("Seq(0) = %d, want 3", got)
	}
	for i := 0; i < buf.Count(); i++ {
		idx, ok := buf.IndexOf(buf.Seq(i))
		if !ok || idx != i {
			t.Errorf("IndexOf(Seq(%d)) = %d,%v, want %d,true", i, idx, ok, i)
		}
	}
	if _, ok := buf.IndexOf(2); ok {
		t.Error("IndexOf of an evicted seq must report ok=false")
	}
	if _, ok := buf.IndexOf(8); ok {
		t.Error("IndexOf of a not-yet-appended seq must report ok=false")
	}
}

func TestPaneCenterOn(t *testing.T) {
	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	v, buf := newTestPane(40, 5, lines...)

	// Center on line 10 (seq 9): it should sit on the middle row.
	v.CenterOn(buf.Seq(9), 0)
	rows := viewRows(v)
	if rows[2] != "line 10" {
		t.Errorf("center row = %q, want %q (rows %q)", rows[2], "line 10", rows)
	}
	if v.Mode() != ModeScrolled {
		t.Error("centering into history should enter scrolled mode")
	}

	// Near the top: clamps so the output window stays full.
	v.CenterOn(buf.Seq(0), 0)
	rows = viewRows(v)
	if rows[0] != "line 1" {
		t.Errorf("top clamp: rows = %q, want line 1 first", rows)
	}

	// Near the live edge: clamps to offset 0 and returns to live.
	v.CenterOn(buf.Seq(19), 0)
	if v.Mode() != ModeLive {
		t.Error("centering on the newest row should land live")
	}

	// Buffer smaller than the output window: always live, never negative.
	small, sbuf := newTestPane(40, 10, "a", "b")
	small.CenterOn(sbuf.Seq(0), 0)
	if small.Mode() != ModeLive {
		t.Error("centering within a short buffer should stay live")
	}
}

func TestPaneHighlightRendersOnRightLineOnly(t *testing.T) {
	v, buf := newTestPane(40, 3, "one thief", "two", "three", "four")
	v.ScrollUp(1) // showing "one thief", "two", "three"
	v.SetHighlight(buf.Seq(0), []ColRange{{Start: 4, End: 9}})

	rows := viewRows(v)
	if !strings.Contains(rows[0], "\x1b[") || !strings.Contains(rows[0], "thief") {
		t.Errorf("highlighted row should carry escape codes: %q", rows[0])
	}
	for i := 1; i < len(rows); i++ {
		if strings.Contains(rows[i], "\x1b[") {
			t.Errorf("row %d should be unstyled, got %q", i, rows[i])
		}
	}

	// The highlight follows its line: while scrolled, appends leave the
	// view anchored and the highlight must stay on the same text.
	buf.Append("five")
	v.onNewLines(1)
	rows = viewRows(v)
	if !strings.Contains(rows[0], "\x1b[") || !strings.Contains(rows[0], "thief") {
		t.Errorf("after append the highlight must stay on its row; rows = %q", rows)
	}

	v.ClearHighlight()
	for i, row := range viewRows(v) {
		if strings.Contains(row, "\x1b[") {
			t.Errorf("row %d still styled after ClearHighlight: %q", i, row)
		}
	}
}

func TestPaneSetHighlightInvalidatesCache(t *testing.T) {
	v, buf := newTestPane(40, 2, "alpha", "beta")
	before := v.View()
	v.SetHighlight(buf.Seq(1), []ColRange{{Start: 0, End: 4}})
	if v.View() == before {
		t.Error("SetHighlight must invalidate the cached view")
	}
}

// Esc-restore must return to the same text, not the same distance from
// live: a saved distance from the bottom would land newer by the lines
// that arrived during the search.
func TestPaneRestoreScrollSameTextAfterAppends(t *testing.T) {
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	v, buf := newTestPane(40, 2, lines...)

	v.ScrollUp(5) // showing lines 4,5
	before := viewRows(v)
	saved := v.SaveScroll()

	v.CenterOn(buf.Seq(0), 0) // search preview moves the output window
	for i := 11; i <= 15; i++ {
		buf.Append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.RestoreScroll(saved)
	after := viewRows(v)
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("restore changed the visible text: %q -> %q", before, after)
		}
	}
	if v.Mode() != ModeScrolled {
		t.Error("restore of a scrolled snapshot should stay scrolled")
	}
	if v.NewLineCount() != 5 {
		t.Errorf("NewLineCount = %d, want 5 (lines appended during search)", v.NewLineCount())
	}
}

func TestPaneRestoreScrollFromLiveReturnsToLive(t *testing.T) {
	v, buf := newTestPane(40, 2, "one", "two", "three")
	saved := v.SaveScroll()

	v.CenterOn(buf.Seq(0), 0)
	buf.Append("four")
	v.onNewLines(1)

	v.RestoreScroll(saved)
	if v.Mode() != ModeLive || v.NewLineCount() != 0 {
		t.Error("live snapshot must restore to live/tailing")
	}
	rows := viewRows(v)
	if rows[len(rows)-1] != "four" {
		t.Errorf("restored live view should show the newest line, got %q", rows)
	}
}

func TestPaneRestoreScrollClampsAfterResize(t *testing.T) {
	v, _ := newTestPane(40, 2, "one", "two", "three")
	v.ScrollToTop()
	v.Write("four")
	saved := v.SaveScroll()

	v.SetSize(40, 10) // The larger window now fits the entire buffer.
	v.RestoreScroll(saved)
	if v.Mode() != ModeLive || v.NewLineCount() != 0 {
		t.Fatal("restoring into a larger window must return to live with no unseen rows")
	}
}

func TestPaneRestoreScrollClampsAfterEviction(t *testing.T) {
	v := NewPane(ui.OutputPaneName, 6, DefaultStyles())
	buf := v.Scrollback()
	v.SetSize(40, 2)
	for i := 1; i <= 6; i++ {
		buf.Append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.ScrollToTop() // anchored on lines 1,2
	saved := v.SaveScroll()

	// Evict the anchor entirely.
	for i := 7; i <= 20; i++ {
		buf.Append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.RestoreScroll(saved)
	rows := viewRows(v)
	if len(rows) != 2 {
		t.Fatalf("View emitted %d rows, want 2: %q", len(rows), rows)
	}
	if rows[0] != "line 15" {
		t.Errorf("evicted anchor should pin to the oldest surviving view, got %q", rows)
	}
	if v.Mode() != ModeScrolled {
		t.Error("clamped restore should remain scrolled")
	}
}

func TestScrollbackAndPaneClearResetHistoryButKeepLivePrompt(t *testing.T) {
	v, buf := newTestPane(20, 3, "one", "two", "three", "four")
	lastSeq := buf.Seq(buf.Count() - 1)
	v.ScrollUp(1)
	v.SetHighlight(lastSeq, []ColRange{{Start: 0, End: 3}})
	v.SetPrompt("HP> ")

	buf.Clear()
	v.Clear()
	if buf.Count() != 0 {
		t.Fatalf("buffer count after clear = %d, want 0", buf.Count())
	}
	if v.Mode() != ModeLive || v.NewLineCount() != 0 {
		t.Fatalf("output window after clear = (%v, %d), want live with no unseen rows", v.Mode(), v.NewLineCount())
	}
	if got := v.View(); !strings.HasSuffix(got, "HP> ") {
		t.Fatalf("clear removed prompt: %q", got)
	}

	buf.Append("new")
	v.onNewLines(1)
	if seq := buf.Seq(0); seq <= lastSeq {
		t.Fatalf("sequence after clear = %d, want greater than old sequence %d", seq, lastSeq)
	}
	if _, ok := buf.IndexOf(lastSeq); ok {
		t.Fatalf("old sequence %d resolved after clear", lastSeq)
	}
}

func TestPaneReflowsHistoryOnResize(t *testing.T) {
	v, buf := newTestPane(10, 3, "alpha beta gamma")
	if got := viewRows(v); got[1] != "alpha beta" || got[2] != "gamma" {
		t.Fatalf("10-wide rows = %q", got)
	}
	if buf.Count() != 1 {
		t.Fatalf("scrollback holds %d lines, want 1 logical line", buf.Count())
	}
	v.SetSize(20, 3)
	if got := viewRows(v); got[2] != "alpha beta gamma" {
		t.Fatalf("20-wide rows = %q, want the line unwrapped", got)
	}
}

func TestPaneScrollStepsRowsWithinWrappedLines(t *testing.T) {
	v, _ := newTestPane(5, 2, "aaaaabbbbbccccc", "ddddd")
	v.ScrollUp(1)
	if got := viewRows(v); got[0] != "bbbbb" || got[1] != "ccccc" {
		t.Fatalf("one row up = %q, want the wrapped line's last two rows", got)
	}
	v.ScrollUp(1)
	if got := viewRows(v); got[0] != "aaaaa" || got[1] != "bbbbb" {
		t.Fatalf("two rows up = %q, want the wrapped line's first two rows", got)
	}
	v.ScrollDown(2)
	if v.Mode() != ModeLive {
		t.Fatal("scrolling back to the newest row must return to live")
	}
}

// A resize while scrolled keeps the same text at the bottom of the
// window: the anchor is a line and column, not a row count.
func TestPaneResizeWhileScrolledKeepsBottomText(t *testing.T) {
	var lines []string
	for i := 1; i <= 6; i++ {
		lines = append(lines, fmt.Sprintf("line%d one two three four", i))
	}
	v, _ := newTestPane(40, 3, lines...)
	v.ScrollUp(2) // bottom row is line4
	if got := viewRows(v); got[2] != lines[3] {
		t.Fatalf("bottom row = %q, want %q", got[2], lines[3])
	}

	v.SetSize(10, 3)
	if rows := viewRows(v); rows[2] != "line4 one" {
		t.Fatalf("narrowed rows = %q, want line4's first row still at the bottom", rows)
	}
	if v.Mode() != ModeScrolled {
		t.Fatal("resize while scrolled must stay scrolled")
	}
}

func TestPaneContinuationRowAtTopKeepsStyle(t *testing.T) {
	v, _ := newTestPane(5, 1, "\x1b[31maaaaabbbbb\x1b[0m")
	row := viewRows(v)[0]
	if !strings.HasPrefix(row, "\x1b[31m") || ansi.Strip(row) != "bbbbb" {
		t.Fatalf("continuation row = %q, want it to re-emit the red SGR", row)
	}
}

func TestPaneCenterOnTargetsMatchRowOfWrappedLine(t *testing.T) {
	var lines []string
	for i := 0; i < 10; i++ {
		lines = append(lines, fmt.Sprintf("pad%d", i))
	}
	long := "aaaaa bbbbb ccccc ddddd eeeee fffff ggggg"
	lines = append(lines, long)
	for i := 0; i < 10; i++ {
		lines = append(lines, fmt.Sprintf("tail%d", i))
	}
	v, buf := newTestPane(5, 3, lines...)
	v.CenterOn(buf.Seq(10), strings.Index(long, "ggggg"))
	if got := viewRows(v); got[1] != "ggggg" {
		t.Fatalf("centered rows = %q, want the matching row in the middle", got)
	}
}

func TestPaneHighlightSurvivesReflow(t *testing.T) {
	v, buf := newTestPane(10, 2, "first line thief here")
	v.SetHighlight(buf.Seq(0), []ColRange{{Start: 11, End: 16}})
	for _, width := range []int{10, 30} {
		v.SetSize(width, 2)
		found := false
		for _, row := range viewRows(v) {
			if strings.Contains(row, "\x1b[") && strings.Contains(ansi.Strip(row), "thief") {
				found = true
			}
		}
		if !found {
			t.Errorf("width %d: highlighted thief missing from %q", width, viewRows(v))
		}
	}
}

func TestPaneNewLineCountCountsLogicalLines(t *testing.T) {
	v, _ := newTestPane(5, 2, "one", "two", "three")
	v.ScrollUp(1)
	v.Write(strings.Repeat("x", 23)) // five rows at width 5, one line
	if v.NewLineCount() != 1 {
		t.Fatalf("NewLineCount = %d, want 1 logical line", v.NewLineCount())
	}
}

func TestPaneMeasureHeightWrapsAtRequestedWidth(t *testing.T) {
	v, _ := newTestPane(40, 10, strings.Repeat("x", 30), "y")
	if got := v.MeasureHeight(40, 10); got != 2 {
		t.Errorf("MeasureHeight(40) = %d, want 2", got)
	}
	if got := v.MeasureHeight(10, 10); got != 4 {
		t.Errorf("MeasureHeight(10) = %d, want 4", got)
	}
	if got := v.MeasureHeight(10, 3); got != 3 {
		t.Errorf("MeasureHeight(10, limit 3) = %d, want 3", got)
	}
}

func TestClipRowTruncatesOverlongRows(t *testing.T) {
	long := strings.Repeat("x", 50)
	clipped := ClipRow(long, 20)
	if ansi.StringWidth(clipped) != 20 {
		t.Errorf("clipped to %d cols, want 20", ansi.StringWidth(clipped))
	}
	if ClipRow("short", 20) != "short" {
		t.Error("short rows must pass through untouched")
	}
	styled := "\x1b[1;32m" + strings.Repeat("y", 50) + "\x1b[m"
	if got := ansi.StringWidth(ClipRow(styled, 20)); got != 20 {
		t.Errorf("ANSI row clipped to %d cols, want 20", got)
	}
}

func TestNamedPaneTitleShowsScrollState(t *testing.T) {
	p := NewPane("chat", 100, DefaultStyles())
	p.SetSize(40, 2)
	for i := 1; i <= 6; i++ {
		p.Write(fmt.Sprintf("line %d", i))
	}
	if got := p.Title(); got != "chat" {
		t.Fatalf("live title = %q, want the name", got)
	}
	p.ScrollUp(2)
	if got := p.Title(); got != "chat · scroll" {
		t.Fatalf("scrolled title = %q, want the scroll indicator", got)
	}
	p.Write("line 7\nline 8")
	if got := p.Title(); got != "chat · scroll +2" {
		t.Fatalf("title after writes = %q, want the new-line count", got)
	}
	p.ScrollToBottom()
	if got := p.Title(); got != "chat" {
		t.Fatalf("title at bottom = %q, want the indicator cleared", got)
	}
}

func TestOutputPaneHasNoDefaultTitleAndKeepsOneRow(t *testing.T) {
	output := NewPane(ui.OutputPaneName, 100, DefaultStyles())
	output.SetSize(40, 2)
	for i := 1; i <= 6; i++ {
		output.Write(fmt.Sprintf("line %d", i))
	}
	output.ScrollUp(2)
	if got := output.Title(); got != "" {
		t.Fatalf("output title = %q, want none", got)
	}
	if got := output.MinimumSize().Y; got != 1 {
		t.Fatalf("output minimum height = %d, want 1", got)
	}
	if got := NewPane("chat", 100, DefaultStyles()).MinimumSize().Y; got != 0 {
		t.Fatalf("named pane minimum height = %d, want 0", got)
	}
}
