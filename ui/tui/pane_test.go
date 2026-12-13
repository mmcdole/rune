package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
		t.Fatal("output registry entry does not preserve pane identity")
	}

	if m.pane(ui.OutputPaneName) != output {
		t.Fatal("looking up output replaced the reserved pane")
	}

	next, _ := m.Update(paneWriteMsg{name: ui.OutputPaneName, text: "visible"})
	m = next.(*model)
	wantScrollback(t, m, "visible")

	// Visibility is placement state: hiding the output pane node in the
	// pushed tree unplaces it, while the buffer keeps accepting writes.
	hidden, found, changed := m.layout.WithPaneVisibility(ui.OutputPaneName, false)
	if !found || !changed {
		t.Fatalf("WithPaneVisibility(output, false) = found %v changed %v", found, changed)
	}
	next, _ = m.Update(normalized(hidden))
	m = next.(*model)
	if !m.layoutPlan.output.Empty() {
		t.Fatalf("hidden output remains placed: rect=%v", m.layoutPlan.output)
	}
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: "hidden"})
	m = next.(*model)
	wantScrollback(t, m, "visible", "hidden")

	shown, _, _ := m.layout.WithPaneVisibility(ui.OutputPaneName, true)
	next, _ = m.Update(normalized(shown))
	m = next.(*model)
	if m.layoutPlan.output.Empty() {
		t.Fatal("shown output is unplaced")
	}

	var rows []string
	for i := 0; i < 40; i++ {
		rows = append(rows, fmt.Sprintf("row %02d", i))
	}
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: strings.Join(rows, "\n")})
	m = next.(*model)
	next, _ = m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop})
	m = next.(*model)
	if m.output.live {
		t.Fatal("output pane did not honor pane scroll-to-top")
	}
	next, _ = m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToBottom})
	m = next.(*model)
	if !m.output.live {
		t.Fatal("output pane did not honor pane scroll-to-bottom")
	}
}

func TestOutputBeforeFirstWindowSizeUsesBoundedStartupWidth(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 16))
	line := strings.Repeat("x", 80+7)

	next, _ := m.Update(printLineMsg(line))
	m = next.(*model)
	if got := m.output.width; got != 80 {
		t.Fatalf("pre-size output width = %d, want startup width 80", got)
	}
	wantScrollback(t, m, line)

	m = resizeModel(t, m, 120, 20)
	wantOutputRows(t, m, line)
}

func TestOutputPaneBuffersWhileHiddenOrUnplaced(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 64)), 20, 8)

	next, _ := m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Cells(12), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "side", Size: ui.Cells(8), Border: ui.PaneBorderNone},
		},
	}}))
	m = next.(*model)
	if got := m.layoutPlan.output.Dx(); got != 12 {
		t.Fatalf("placed output width = %d, want 12", got)
	}
	if got := m.output.width; got != 12 {
		t.Fatalf("append width after placement = %d, want 12", got)
	}

	next, _ = m.Update(paneClearMsg{name: ui.OutputPaneName})
	m = next.(*model)
	hiddenOutput, _, _ := m.layout.WithPaneVisibility(ui.OutputPaneName, false)
	next, _ = m.Update(normalized(hiddenOutput))
	m = next.(*model)
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: strings.Repeat("a", 14)})
	m = next.(*model)
	if got := m.output.width; got != 12 {
		t.Fatalf("hidden output changed retained width to %d", got)
	}
	wantScrollback(t, m, strings.Repeat("a", 14))

	next, _ = m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	}}))
	m = next.(*model)
	if !m.layoutPlan.output.Empty() {
		t.Fatalf("layout without output placed it at %v", m.layoutPlan.output)
	}
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: strings.Repeat("b", 14)})
	m = next.(*model)
	if got := m.output.width; got != 12 {
		t.Fatalf("unplaced output changed retained width to %d", got)
	}
	wantScrollback(t, m, strings.Repeat("a", 14), strings.Repeat("b", 14))

	next, _ = m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone,
	}}))
	m = next.(*model)
	if got := m.output.width; got != 20 {
		t.Fatalf("new output placement retained dirty width %d, want 20", got)
	}
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: strings.Repeat("c", 18)})
	m = next.(*model)
	wantOutputRows(t, m, strings.Repeat("a", 14), strings.Repeat("b", 14), strings.Repeat("c", 18))
}

func TestClearOutputPaneResetsSearchAndScrollingButPreservesPrompt(t *testing.T) {
	m := newBareModel(t)
	normalOutput := m.layoutPlan.output

	next, _ := m.Update(setPromptMsg("HP> "))
	m = next.(*model)
	var rows []string
	for i := 0; i < 40; i++ {
		rows = append(rows, fmt.Sprintf("row %02d", i))
	}
	rows[8] = "hidden thief"
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: strings.Join(rows, "\n")})
	m = next.(*model)
	next, _ = m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop})
	m = next.(*model)
	if m.output.live {
		t.Fatal("test setup did not scroll output")
	}
	next, _ = m.Update(ui.SearchOptions{Query: "thief"})
	m = next.(*model)
	if m.input.mode != modeSearch || m.input.search.view.focus == nil {
		t.Fatal("test setup did not establish an active output search")
	}
	if m.layoutPlan.output == normalOutput {
		t.Fatal("test setup did not resize output for search")
	}

	next, _ = m.Update(paneClearMsg{name: ui.OutputPaneName})
	m = next.(*model)
	if got := m.output.scrollback.len(); got != 0 {
		t.Fatalf("clear left %d scrollback rows", got)
	}
	if m.input.mode == modeSearch || m.input.search.view.focus != nil || m.input.search.view.priorFocus != nil {
		t.Fatalf("clear retained search state: active=%v state=%+v", m.input.mode == modeSearch, m.input.search.view)
	}
	if s := m.input.search; s.query != "thief" || len(s.matches) != 0 {
		t.Fatal("clearing output should keep only the search query")
	}
	if m.layoutPlan.output != normalOutput {
		t.Fatal("clear did not restore output geometry after closing search")
	}
	if !m.output.live {
		t.Fatal("clear left the output window scrolled")
	}
	if got := m.output.newLines; got != 0 {
		t.Fatalf("clear left new-line count %d", got)
	}
	if got := m.output.prompt; got != "HP> " {
		t.Fatalf("clear changed prompt to %q", got)
	}
	if got := runetext.StripANSI(m.output.view()); !strings.Contains(got, "HP> ") {
		t.Fatalf("preserved prompt is absent from output view: %q", got)
	}
}

func TestOrdinaryPaneLifecycle(t *testing.T) {
	m := newBareModel(t)
	next, _ := m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "chat", Border: ui.PaneBorderNone},
		},
	}}))
	m = next.(*model)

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
	next, _ = m.Update(normalized(hiddenChat))
	m = next.(*model)
	next, _ = m.Update(paneWriteMsg{name: "chat", text: "oldest\nmiddle\nnewest"})
	m = next.(*model)
	chat.setSize(20, 3)
	if got := chat.view(); got != "oldest\nmiddle\nnewest" {
		t.Fatalf("hidden ordinary pane did not buffer writes: %q", got)
	}
	for _, leaf := range m.layoutPlan.leaves {
		if leaf.node.Type == ui.LayoutTypePane && leaf.widget == chat {
			t.Fatal("hidden pane placement still resolved")
		}
	}

	shownChat, _, _ := m.layout.WithPaneVisibility("chat", true)
	next, _ = m.Update(normalized(shownChat))
	m = next.(*model)
	findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat")
	// Only history taller than the pane can scroll.
	next, _ = m.Update(paneWriteMsg{name: "chat", text: strings.Repeat("more\n", 40)})
	m = next.(*model)
	next, _ = m.Update(paneScrollMsg{name: "chat", op: ui.PaneScrollToTop})
	m = next.(*model)
	if !strings.Contains(chat.title(), "scroll") {
		t.Fatalf("ordinary pane title does not expose scrolled state: %q", chat.title())
	}
	next, _ = m.Update(paneScrollMsg{name: "chat", op: ui.PaneScrollToBottom})
	m = next.(*model)
	if got := chat.title(); got != "chat" {
		t.Fatalf("ordinary pane did not return to live state: %q", got)
	}

	_, _ = m.Update(paneClearMsg{name: "chat"})
	chat.setSize(20, 1)
	if got := chat.view(); got != "" {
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
	m = next.(*model)
	var rows []string
	for i := 0; i < 40; i++ {
		rows = append(rows, fmt.Sprintf("row %02d", i))
	}
	rows[8] = "hidden thief"
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: strings.Join(rows, "\n")})
	m = next.(*model)
	next, _ = m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop})
	m = next.(*model)
	next, _ = m.Update(ui.SearchOptions{Query: "thief"})
	m = next.(*model)
	if m.input.mode != modeSearch || m.output.live {
		t.Fatal("test setup did not scroll and search output")
	}
	if m.layoutPlan.output == normalOutput {
		t.Fatal("test setup did not resize output for search")
	}
	next, _ = m.Update(paneReplaceMsg{name: ui.OutputPaneName, text: "first\nsecond"})
	m = next.(*model)
	if got := m.output.scrollback.len(); got != 2 {
		t.Fatalf("replace left %d scrollback rows, want the two new rows", got)
	}
	if got := m.output.scrollback.at(0) + "|" + m.output.scrollback.at(1); got != "first|second" {
		t.Fatalf("replace rows = %q", got)
	}
	if m.input.mode == modeSearch || m.input.search.view.focus != nil {
		t.Fatal("replace retained search state")
	}
	if m.layoutPlan.output != normalOutput {
		t.Fatal("replace did not restore output geometry after closing search")
	}
	if !m.output.live {
		t.Fatal("replace left the output window scrolled")
	}
	if got := m.output.prompt; got != "HP> " {
		t.Fatalf("replace dropped the live prompt: %q", got)
	}
}

// TestReplaceOrdinaryPaneCreatesAndSnapsToLive covers the non-output pane
// contract: replace creates a missing buffer like write and returns a
// scrolled pane to live tailing with only the new content.
func TestReplaceOrdinaryPaneCreatesAndSnapsToLive(t *testing.T) {
	m := newBareModel(t)
	next, _ := m.Update(paneReplaceMsg{name: "status", text: "HP 10"})
	m = next.(*model)
	status, ok := m.panes["status"]
	if !ok {
		t.Fatal("replace did not create the pane")
	}
	status.setSize(20, 1)
	if got := status.view(); got != "HP 10" {
		t.Fatalf("created pane content = %q", got)
	}

	next, _ = m.Update(paneWriteMsg{name: "status", text: "a\nb\nc"})
	m = next.(*model)
	next, _ = m.Update(paneScrollMsg{name: "status", op: ui.PaneScrollToTop})
	m = next.(*model)
	if !strings.Contains(status.title(), "scroll") {
		t.Fatal("test setup did not scroll the pane")
	}
	m.Update(paneReplaceMsg{name: "status", text: "HP 11\nMP 5"})
	if got := status.title(); got != "status" {
		t.Fatalf("replace left the pane scrolled: %q", got)
	}
	status.setSize(20, 2)
	if got := status.view(); got != "HP 11\nMP 5" {
		t.Fatalf("replaced pane content = %q", got)
	}
}

func TestPanePromptFitsSingleRow(t *testing.T) {
	v, _ := newTestPane(20, 1, "history")
	v.setPrompt("HP>")
	if got := v.view(); got != "HP>" {
		t.Fatalf("one-row output = %q, want prompt without an extra row", got)
	}
}

func TestPaneResizeClampsScrolledWindowToVisibleHistory(t *testing.T) {
	lines := make([]string, 10)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	v, buffer := newTestPane(40, 2, lines...)
	v.scrollToTop()
	if rows := viewRows(v); rows[0] != "line 1" || rows[1] != "line 2" {
		t.Fatalf("top window = %q, want lines 1-2", rows)
	}

	v.setSize(40, 5)
	rows := viewRows(v)
	for i := 0; i < 5; i++ {
		if rows[i] != lines[i] {
			t.Fatalf("grown output window row %d = %q, want %q (all rows %q)", i, rows[i], lines[i], rows)
		}
	}

	buffer.append("line 11")
	v.onNewLines(1)
	if v.newLines != 1 {
		t.Fatalf("new line count = %d, want 1 while scrolled", v.newLines)
	}
	v.setSize(40, 20)
	if !v.live || v.newLines != 0 {
		t.Fatalf("fully expanded output window = live %v new %d, want live zero state",
			v.live, v.newLines)
	}
}

func TestPaneScrollDistancesCannotInvertOrOverflow(t *testing.T) {
	v, _ := newTestPane(40, 2, "one", "two", "three", "four", "five")
	v.scrollUp(1)
	before := v.saveScroll()
	v.scrollUp(-1)
	v.scrollDown(-1)
	if v.saveScroll() != before {
		t.Fatalf("negative distance moved the window from %+v to %+v", before, v.saveScroll())
	}
	v.scrollUp(int(^uint(0) >> 1))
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

func TestUserPaneStartsAtTopWhenContentShort(t *testing.T) {
	p := newPane("status", 1000, defaultStyles())
	p.setSize(40, 5)
	p.write("line 1\nline 2")

	rows := viewRows(p)
	want := []string{"line 1", "line 2", "", "", ""}
	if len(rows) != len(want) {
		t.Fatalf("expected %d rows, got %d: %q", len(want), len(rows), rows)
	}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("row %d = %q, want %q", i, rows[i], w)
		}
	}

	// Replacing with a short block (status/notes redraw) also starts at the top.
	p.clear()
	p.write("refreshed")
	rows = viewRows(p)
	want = []string{"refreshed", "", "", "", ""}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("after replace row %d = %q, want %q", i, rows[i], w)
		}
	}

	// Once content fills and exceeds the pane height, live tailing still shows the newest rows.
	p.clear()
	p.write("a\nb\nc\nd\ne\nf")
	rows = viewRows(p)
	want = []string{"b", "c", "d", "e", "f"}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("overflow row %d = %q, want %q", i, rows[i], w)
		}
	}
}

func TestPaneAlignLayoutOverrides(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 64)), 40, 6)

	// Override defaults: output aligned top, chat aligned bottom.
	next, _ := m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(1), Border: ui.PaneBorderNone, Align: ui.PaneAlignTop},
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Fraction(1), Border: ui.PaneBorderNone, Align: ui.PaneAlignBottom},
		},
	}}))
	m = next.(*model)
	next, _ = m.Update(paneWriteMsg{name: ui.OutputPaneName, text: "welcome"})
	m = next.(*model)
	next, _ = m.Update(paneWriteMsg{name: "chat", text: "hi"})
	m = next.(*model)

	outRows := viewRows(m.output)
	if outRows[0] != "welcome" || outRows[len(outRows)-1] != "" {
		t.Fatalf("output with align=top rows = %q, want content at row 0", outRows)
	}
	chatRows := viewRows(m.pane("chat"))
	if chatRows[0] != "" || chatRows[len(chatRows)-1] != "hi" {
		t.Fatalf("chat with align=bottom rows = %q, want content at bottom row", chatRows)
	}

	// Replacing the layout without explicit align resets both panes to their defaults
	// and invalidates their cached views.
	next, _ = m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(1), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Fraction(1), Border: ui.PaneBorderNone},
		},
	}}))
	m = next.(*model)

	outRows = viewRows(m.output)
	if outRows[0] != "" || outRows[len(outRows)-1] != "welcome" {
		t.Fatalf("output after reset rows = %q, want default bottom alignment", outRows)
	}
	chatRows = viewRows(m.pane("chat"))
	if chatRows[0] != "hi" || chatRows[len(chatRows)-1] != "" {
		t.Fatalf("chat after reset rows = %q, want default top alignment", chatRows)
	}
}

func TestPanePromptTakesBottomRowInLiveMode(t *testing.T) {
	v, _ := newTestPane(40, 3, "one", "two", "three", "four")
	v.setPrompt("HP:100> ")

	rows := viewRows(v)
	if rows[len(rows)-1] != "HP:100> " {
		t.Errorf("bottom row = %q, want the prompt", rows[len(rows)-1])
	}
	// Prompt displaces one content row: only the two newest lines fit.
	if rows[0] != "three" || rows[1] != "four" {
		t.Errorf("content rows = %q, want [three four]", rows[:2])
	}

	// Scrolled mode hides the prompt overlay.
	v.scrollUp(2)
	for _, row := range viewRows(v) {
		if strings.Contains(row, "HP:100>") {
			t.Errorf("prompt should not render while scrolled, got %q", row)
		}
	}
}

func TestPaneScrollAnchorsWhileNewLinesArrive(t *testing.T) {
	v, buf := newTestPane(40, 2, "one", "two", "three", "four", "five", "six")

	v.scrollUp(3)
	if v.live {
		t.Fatal("expected scrolled mode")
	}
	before := viewRows(v)

	buf.append("seven")
	v.onNewLines(1)
	buf.append("eight")
	v.onNewLines(1)

	after := viewRows(v)
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("scrolled view moved: %q -> %q", before, after)
		}
	}
	if v.newLines != 2 {
		t.Errorf("NewLineCount = %d, want 2", v.newLines)
	}

	v.scrollToBottom()
	rows := viewRows(v)
	if rows[len(rows)-1] != "eight" {
		t.Errorf("ScrollToBottom should land on the newest line, got %q", rows)
	}
	if !v.live || v.newLines != 0 {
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
		v.pageUp()
	}
	rows := viewRows(v)
	if rows[0] != "line 1" {
		t.Errorf("over-paging should clamp to the top, got %q", rows)
	}

	// One page down at a time eventually returns to live mode.
	for i := 0; i < 10; i++ {
		v.pageDown()
	}
	if !v.live {
		t.Error("paging to the bottom must restore live mode")
	}
	rows = viewRows(v)
	if rows[len(rows)-1] != "line 10" {
		t.Errorf("live view should end at the newest line, got %q", rows)
	}
}

func TestPaneScrollToTop(t *testing.T) {
	v, _ := newTestPane(40, 2, "one", "two", "three", "four")
	v.scrollToTop()
	rows := viewRows(v)
	if rows[0] != "one" || rows[1] != "two" {
		t.Errorf("ScrollToTop view = %q, want the two oldest lines", rows)
	}
	if v.live {
		t.Error("ScrollToTop with history should enter scrolled mode")
	}
}

func TestPaneClipsOverlongRows(t *testing.T) {
	long := strings.Repeat("x", 100)
	styledLong := "\x1b[1;31m" + strings.Repeat("y", 100) + "\x1b[m"
	v, _ := newTestPane(20, 2, long, styledLong)
	v.setPrompt("")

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
	v := newPane(ui.OutputPaneName, 8, defaultStyles())
	buf := v.scrollback
	v.setSize(40, 3)
	for i := 1; i <= 8; i++ {
		buf.append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.scrollToTop() // anchored on lines 1-3
	if v.live {
		t.Fatal("expected scrolled mode after ScrollToTop")
	}

	// Push far past the anchor: lines 1-32 are evicted, 33-40 survive.
	for i := 9; i <= 40; i++ {
		buf.append(fmt.Sprintf("line %d", i))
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
	if v.live {
		t.Error("eviction must not silently return the output window to live mode")
	}

	v.scrollToBottom()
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
	before := v.saveScroll()

	rows := viewRows(v)
	if len(rows) != 3 {
		t.Fatalf("View emitted %d rows with a corrupt anchor, want 3: %q", len(rows), rows)
	}
	v.view() // The cached path must preserve the same navigation state.
	if v.anchorSeq != 999 || v.saveScroll() != before {
		t.Fatal("rendering changed scroll state")
	}
}

func TestScrollbackBufferWrapsAtCapacity(t *testing.T) {
	buf := newScrollback(3)
	for i := 1; i <= 5; i++ {
		buf.append(fmt.Sprintf("line %d", i))
	}
	if buf.len() != 3 {
		t.Fatalf("Count = %d, want 3", buf.len())
	}
	want := []string{"line 3", "line 4", "line 5"}
	for i, w := range want {
		if buf.at(i) != w {
			t.Errorf("At(%d) = %q, want %q", i, buf.at(i), w)
		}
	}
	if buf.at(-1) != "" || buf.at(3) != "" {
		t.Error("out-of-range At should return empty string")
	}
}

func TestScrollbackBufferSeqSurvivesEviction(t *testing.T) {
	buf := newScrollback(5)
	for i := 1; i <= 8; i++ {
		buf.append(fmt.Sprintf("line %d", i))
	}
	// Lines 4-8 survive; seq numbers are 3-7 (0-based from first append).
	if got := buf.seq(0); got != 3 {
		t.Errorf("Seq(0) = %d, want 3", got)
	}
	for i := 0; i < buf.len(); i++ {
		idx, ok := buf.indexOf(buf.seq(i))
		if !ok || idx != i {
			t.Errorf("IndexOf(Seq(%d)) = %d,%v, want %d,true", i, idx, ok, i)
		}
	}
	if _, ok := buf.indexOf(2); ok {
		t.Error("IndexOf of an evicted seq must report ok=false")
	}
	if _, ok := buf.indexOf(8); ok {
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
	v.centerOn(buf.seq(9), 0)
	rows := viewRows(v)
	if rows[2] != "line 10" {
		t.Errorf("center row = %q, want %q (rows %q)", rows[2], "line 10", rows)
	}
	if v.live {
		t.Error("centering into history should enter scrolled mode")
	}

	// Near the top: clamps so the output window stays full.
	v.centerOn(buf.seq(0), 0)
	rows = viewRows(v)
	if rows[0] != "line 1" {
		t.Errorf("top clamp: rows = %q, want line 1 first", rows)
	}

	// Near the live edge: clamps to offset 0 and returns to live.
	v.centerOn(buf.seq(19), 0)
	if !v.live {
		t.Error("centering on the newest row should land live")
	}

	// Buffer smaller than the output window: always live, never negative.
	small, sbuf := newTestPane(40, 10, "a", "b")
	small.centerOn(sbuf.seq(0), 0)
	if !small.live {
		t.Error("centering within a short buffer should stay live")
	}
}

func TestPaneHighlightRendersOnRightLineOnly(t *testing.T) {
	v, buf := newTestPane(40, 3, "one thief", "two", "three", "four")
	v.scrollUp(1) // showing "one thief", "two", "three"
	v.setHighlight(buf.seq(0), []colRange{{start: 4, end: 9}})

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
	buf.append("five")
	v.onNewLines(1)
	rows = viewRows(v)
	if !strings.Contains(rows[0], "\x1b[") || !strings.Contains(rows[0], "thief") {
		t.Errorf("after append the highlight must stay on its row; rows = %q", rows)
	}

	v.clearHighlight()
	for i, row := range viewRows(v) {
		if strings.Contains(row, "\x1b[") {
			t.Errorf("row %d still styled after ClearHighlight: %q", i, row)
		}
	}
}

func TestPaneSetHighlightInvalidatesCache(t *testing.T) {
	v, buf := newTestPane(40, 2, "alpha", "beta")
	before := v.view()
	v.setHighlight(buf.seq(1), []colRange{{start: 0, end: 4}})
	if v.view() == before {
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

	v.scrollUp(5) // showing lines 4,5
	before := viewRows(v)
	saved := v.saveScroll()

	v.centerOn(buf.seq(0), 0) // search preview moves the output window
	for i := 11; i <= 15; i++ {
		buf.append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.restoreScroll(saved)
	after := viewRows(v)
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("restore changed the visible text: %q -> %q", before, after)
		}
	}
	if v.live {
		t.Error("restore of a scrolled snapshot should stay scrolled")
	}
	if v.newLines != 5 {
		t.Errorf("NewLineCount = %d, want 5 (lines appended during search)", v.newLines)
	}
}

func TestPaneRestoreScrollFromLiveReturnsToLive(t *testing.T) {
	v, buf := newTestPane(40, 2, "one", "two", "three")
	saved := v.saveScroll()

	v.centerOn(buf.seq(0), 0)
	buf.append("four")
	v.onNewLines(1)

	v.restoreScroll(saved)
	if !v.live || v.newLines != 0 {
		t.Error("live snapshot must restore to live/tailing")
	}
	rows := viewRows(v)
	if rows[len(rows)-1] != "four" {
		t.Errorf("restored live view should show the newest line, got %q", rows)
	}
}

func TestPaneRestoreScrollClampsAfterResize(t *testing.T) {
	v, _ := newTestPane(40, 2, "one", "two", "three")
	v.scrollToTop()
	v.write("four")
	saved := v.saveScroll()

	v.setSize(40, 10) // The larger window now fits the entire buffer.
	v.restoreScroll(saved)
	if !v.live || v.newLines != 0 {
		t.Fatal("restoring into a larger window must return to live with no unseen rows")
	}
}

func TestPaneRestoreScrollClampsAfterEviction(t *testing.T) {
	v := newPane(ui.OutputPaneName, 6, defaultStyles())
	buf := v.scrollback
	v.setSize(40, 2)
	for i := 1; i <= 6; i++ {
		buf.append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.scrollToTop() // anchored on lines 1,2
	saved := v.saveScroll()

	// Evict the anchor entirely.
	for i := 7; i <= 20; i++ {
		buf.append(fmt.Sprintf("line %d", i))
		v.onNewLines(1)
	}

	v.restoreScroll(saved)
	rows := viewRows(v)
	if len(rows) != 2 {
		t.Fatalf("View emitted %d rows, want 2: %q", len(rows), rows)
	}
	if rows[0] != "line 15" {
		t.Errorf("evicted anchor should pin to the oldest surviving view, got %q", rows)
	}
	if v.live {
		t.Error("clamped restore should remain scrolled")
	}
}

func TestScrollbackAndPaneClearResetHistoryButKeepLivePrompt(t *testing.T) {
	v, buf := newTestPane(20, 3, "one", "two", "three", "four")
	lastSeq := buf.seq(buf.len() - 1)
	v.scrollUp(1)
	v.setHighlight(lastSeq, []colRange{{start: 0, end: 3}})
	v.setPrompt("HP> ")

	buf.clear()
	v.clear()
	if buf.len() != 0 {
		t.Fatalf("buffer count after clear = %d, want 0", buf.len())
	}
	if !v.live || v.newLines != 0 {
		t.Fatalf("output window after clear = live %v new %d, want live with no unseen rows", v.live, v.newLines)
	}
	if got := v.view(); !strings.HasSuffix(got, "HP> ") {
		t.Fatalf("clear removed prompt: %q", got)
	}

	buf.append("new")
	v.onNewLines(1)
	if seq := buf.seq(0); seq <= lastSeq {
		t.Fatalf("sequence after clear = %d, want greater than old sequence %d", seq, lastSeq)
	}
	if _, ok := buf.indexOf(lastSeq); ok {
		t.Fatalf("old sequence %d resolved after clear", lastSeq)
	}
}

func TestPaneReflowsHistoryOnResize(t *testing.T) {
	v, buf := newTestPane(10, 3, "alpha beta gamma")
	if got := viewRows(v); got[1] != "alpha beta" || got[2] != "gamma" {
		t.Fatalf("10-wide rows = %q", got)
	}
	if buf.len() != 1 {
		t.Fatalf("scrollback holds %d lines, want 1 logical line", buf.len())
	}
	v.setSize(20, 3)
	if got := viewRows(v); got[2] != "alpha beta gamma" {
		t.Fatalf("20-wide rows = %q, want the line unwrapped", got)
	}
}

func TestPaneScrollStepsRowsWithinWrappedLines(t *testing.T) {
	v, _ := newTestPane(5, 2, "aaaaabbbbbccccc", "ddddd")
	v.scrollUp(1)
	if got := viewRows(v); got[0] != "bbbbb" || got[1] != "ccccc" {
		t.Fatalf("one row up = %q, want the wrapped line's last two rows", got)
	}
	v.scrollUp(1)
	if got := viewRows(v); got[0] != "aaaaa" || got[1] != "bbbbb" {
		t.Fatalf("two rows up = %q, want the wrapped line's first two rows", got)
	}
	v.scrollDown(2)
	if !v.live {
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
	v.scrollUp(2) // bottom row is line4
	if got := viewRows(v); got[2] != lines[3] {
		t.Fatalf("bottom row = %q, want %q", got[2], lines[3])
	}

	v.setSize(10, 3)
	if rows := viewRows(v); rows[2] != "line4 one" {
		t.Fatalf("narrowed rows = %q, want line4's first row still at the bottom", rows)
	}
	if v.live {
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
	v.centerOn(buf.seq(10), strings.Index(long, "ggggg"))
	if got := viewRows(v); got[1] != "ggggg" {
		t.Fatalf("centered rows = %q, want the matching row in the middle", got)
	}
}

func TestPaneHighlightSurvivesReflow(t *testing.T) {
	v, buf := newTestPane(10, 2, "first line thief here")
	v.setHighlight(buf.seq(0), []colRange{{start: 11, end: 16}})
	for _, width := range []int{10, 30} {
		v.setSize(width, 2)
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
	v.scrollUp(1)
	v.write(strings.Repeat("x", 23)) // five rows at width 5, one line
	if v.newLines != 1 {
		t.Fatalf("NewLineCount = %d, want 1 logical line", v.newLines)
	}
}

func TestPaneMeasureHeightWrapsAtRequestedWidth(t *testing.T) {
	v, _ := newTestPane(40, 10, strings.Repeat("x", 30), "y")
	if got := v.measureHeight(40, 10); got != 2 {
		t.Errorf("MeasureHeight(40) = %d, want 2", got)
	}
	if got := v.measureHeight(10, 10); got != 4 {
		t.Errorf("MeasureHeight(10) = %d, want 4", got)
	}
	if got := v.measureHeight(10, 3); got != 3 {
		t.Errorf("MeasureHeight(10, limit 3) = %d, want 3", got)
	}
}

func TestNamedPaneTitleShowsScrollState(t *testing.T) {
	p := newPane("chat", 100, defaultStyles())
	p.setSize(40, 2)
	for i := 1; i <= 6; i++ {
		p.write(fmt.Sprintf("line %d", i))
	}
	if got := p.title(); got != "chat" {
		t.Fatalf("live title = %q, want the name", got)
	}
	p.scrollUp(2)
	if got := p.title(); got != "chat · scroll" {
		t.Fatalf("scrolled title = %q, want the scroll indicator", got)
	}
	p.write("line 7\nline 8")
	if got := p.title(); got != "chat · scroll +2" {
		t.Fatalf("title after writes = %q, want the new-line count", got)
	}
	p.scrollToBottom()
	if got := p.title(); got != "chat" {
		t.Fatalf("title at bottom = %q, want the indicator cleared", got)
	}
}

func TestOutputPaneHasNoDefaultTitleAndKeepsOneRow(t *testing.T) {
	output := newPane(ui.OutputPaneName, 100, defaultStyles())
	output.setSize(40, 2)
	for i := 1; i <= 6; i++ {
		output.write(fmt.Sprintf("line %d", i))
	}
	output.scrollUp(2)
	if got := output.title(); got != "" {
		t.Fatalf("output title = %q, want none", got)
	}
	if got := output.minimumSize().Y; got != 1 {
		t.Fatalf("output minimum height = %d, want 1", got)
	}
	if got := newPane("chat", 100, defaultStyles()).minimumSize().Y; got != 0 {
		t.Fatalf("named pane minimum height = %d, want 0", got)
	}
}

func TestPaneLazySpansAndSelectiveHighlightEviction(t *testing.T) {
	v, buf := newTestPane(10, 6, "first wrapped line here", "second wrapped line here")
	v.view()

	seq0, seq1 := buf.seq(0), buf.seq(1)
	w0, ok0 := v.wrapCache[seq0]
	w1, ok1 := v.wrapCache[seq1]
	if !ok0 || !ok1 {
		t.Fatalf("multi-row lines were not cached on draw: ok0=%v ok1=%v", ok0, ok1)
	}
	if w0.spans != nil || w1.spans != nil {
		t.Fatal("view() computed wrapSpans eagerly without scrolling/anchoring")
	}
	if m0 := v.rowMemo[seq0%uint64(len(v.rowMemo))]; m0.seq != seq0 || int(m0.rows) != len(w0.rows) {
		t.Fatalf("rowMemo not populated by wrapped(): %+v", m0)
	}

	// Highlighting seq0 evicts only seq0, leaving seq1 cached.
	v.setHighlight(seq0, []colRange{{start: 0, end: 5}})
	if _, ok := v.wrapCache[seq0]; ok {
		t.Fatal("setHighlight did not evict target seq")
	}
	if _, ok := v.wrapCache[seq1]; !ok {
		t.Fatal("setHighlight evicted unrelated cached line")
	}
	v.view()
	if _, ok := v.wrapCache[seq0]; !ok {
		t.Fatal("highlighted multi-row line was not recached on draw")
	}

	// Moving highlight to seq1 evicts both old seq0 and new seq1; clearHighlight evicts only seq1.
	v.setHighlight(seq1, []colRange{{start: 0, end: 6}})
	if _, ok := v.wrapCache[seq0]; ok {
		t.Fatal("setHighlight did not evict previously highlighted seq")
	}
	if _, ok := v.wrapCache[seq1]; ok {
		t.Fatal("setHighlight did not evict newly highlighted seq")
	}
	v.view()
	v.clearHighlight()
	if _, ok := v.wrapCache[seq0]; !ok {
		t.Fatal("clearHighlight evicted unrelated cached line")
	}
	if _, ok := v.wrapCache[seq1]; ok {
		t.Fatal("clearHighlight did not evict highlighted seq")
	}

	// Spans compute lazily on demand and persist in wrapCache.
	if got := v.rowAt(0, 11); got == 0 {
		t.Fatalf("rowAt(0, 11) = 0, want continuation row")
	}
	if v.wrapCache[seq0].spans == nil {
		t.Fatal("rowAt did not cache computed spans")
	}
}

func TestPaneLookupPreservesOutputAndContent(t *testing.T) {
	m := newModel(nil)
	output := m.output

	reserved, ok := m.panes[ui.OutputPaneName]
	if !ok || reserved != output {
		t.Fatalf("reserved output = (%v, %v), want original output pane", reserved, ok)
	}
	if created := m.pane(ui.OutputPaneName); created != output {
		t.Fatal("creating output replaced the output pane")
	}

	chat := m.pane("chat")
	if again := m.pane("chat"); again != chat {
		t.Fatal("re-creating a pane replaced the existing buffer")
	}
	if _, ok := m.panes["missing"]; ok {
		t.Fatal("unknown pane exists without create or write")
	}

	written := m.pane("log")
	written.write("one\ntwo")
	written.setSize(20, 2)
	if got := written.view(); got != "one\ntwo" {
		t.Fatalf("written pane view = %q, want two stored rows", got)
	}
}

func TestOutputRetainsLastPlacementGeometryWhileHidden(t *testing.T) {
	output := newPane(ui.OutputPaneName, 100000, defaultStyles())
	output.setFallbackSize(80, 24)
	output.setFallbackSize(100, 30)
	if output.width != 100 {
		t.Fatalf("unplaced fallback width = %d, want latest terminal width 100", output.width)
	}

	output.setSize(24, 6)
	output.setFallbackSize(120, 40)
	if output.width != 24 {
		t.Fatalf("hidden output width = %d, want retained placement width 24", output.width)
	}
	output.write(strings.Repeat("x", 30))
	if got := output.measureHeight(output.width, 10); got != 2 {
		t.Fatalf("hidden write measures %d rows at retained width, want 2", got)
	}
}

func TestMouseWheelScrollsPaneUnderPointer(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 1024))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(ui.Config{Mouse: true})
	m.Update(ui.LayoutTree{Root: ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypeRow, Size: ui.Fraction(1), Dividers: true, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(1), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(30), Border: ui.PaneBorderNone},
		}},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}}})
	for i := range 100 {
		m.Update(printLineMsg(fmt.Sprintf("line %d", i)))
		m.Update(paneWriteMsg{name: "chat", text: fmt.Sprintf("chat %d", i)})
	}
	m.View()

	chat := m.panes["chat"]
	before := chat.view()
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 70, Y: 5})
	if chat.view() == before {
		t.Fatal("a wheel tick over the chat pane should scroll it")
	}
	if !m.output.live {
		t.Fatal("a wheel tick over the chat pane should leave the output live")
	}

	scrolled := chat.view()
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 5, Y: 5})
	if m.output.live {
		t.Fatal("a wheel tick over the output should scroll the output")
	}
	if chat.view() != scrolled {
		t.Fatal("a wheel tick over the output should leave the chat pane alone")
	}

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 70, Y: 5})
	if chat.view() == scrolled {
		t.Fatal("wheel down over the chat pane should scroll it forward")
	}

	m.Update(ui.SearchOptions{Query: "line"})
	selection := m.input.search.selected
	before = chat.view()
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 70, Y: 5})
	if chat.view() == before || m.input.search.selected != selection {
		t.Fatal("wheel over chat should scroll chat and leave the search selection alone")
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 5, Y: 5})
	if m.input.search.selected != selection-1 {
		t.Fatal("wheel over output should select the previous match")
	}
}

func TestOrderedPromptCommitThenLocalSubmissionOutput(t *testing.T) {
	m := newBareModel(t)

	next, _ := m.Update(setPromptMsg("HP>"))
	m = next.(*model)
	next, _ = m.Update(commitPromptMsg("HP>"))
	m = next.(*model)
	next, _ = m.Update(printLineMsg("> /help"))
	m = next.(*model)
	next, _ = m.Update(printLineMsg("local help"))
	m = next.(*model)

	wantScrollback(t, m, "HP>", "> /help", "local help")
	if got := m.output.prompt; got != "" {
		t.Fatalf("prompt overlay = %q after commit, want empty", got)
	}
}

func TestPromptClearClearsOverlay(t *testing.T) {
	m := newBareModel(t)

	next, _ := m.Update(setPromptMsg("User"))
	m = next.(*model)
	next, _ = m.Update(setPromptMsg("Username:"))
	m = next.(*model)

	wantScrollback(t, m)
	if got := m.output.prompt; got != "Username:" {
		t.Fatalf("prompt overlay = %q, want %q", got, "Username:")
	}

	next, _ = m.Update(setPromptMsg(""))
	m = next.(*model)

	wantScrollback(t, m)
	if m.output.prompt != "" {
		t.Fatalf("prompt overlay = %q after clear, want empty", m.output.prompt)
	}
}

// TestMultiLinePrintSplitsIntoRows pins issue #49: a Print carrying
// embedded newlines must become one scrollback row per line, with
// lone CR and CRLF treated as line breaks.
func TestMultiLinePrintSplitsIntoRows(t *testing.T) {
	m := newBareModel(t)

	next, _ := m.Update(printLineMsg("row 1\rrow 2\r\nrow 3"))
	m = next.(*model)

	wantScrollback(t, m, "row 1", "row 2", "row 3")
}

// TestOverlongPrintWordWrapsToWidth pins issue #49: a line wider than
// the terminal word-wraps into multiple rows at the last space rather
// than being clipped. The model is 80 columns wide (newBareModel).
func TestOverlongPrintWordWrapsToWidth(t *testing.T) {
	m := newBareModel(t)

	head := strings.Repeat("x", 60)
	tail := strings.Repeat("y", 30)
	next, _ := m.Update(printLineMsg(head + " " + tail))
	m = next.(*model)

	wantScrollback(t, m, head+" "+tail)
	wantOutputRows(t, m, head, tail)
}

// TestOverlongUnbreakableWordHardWraps verifies a single word wider
// than the terminal is broken at the width rather than clipped.
func TestOverlongUnbreakableWordHardWraps(t *testing.T) {
	m := newBareModel(t)

	next, _ := m.Update(printLineMsg(strings.Repeat("z", 100)))
	m = next.(*model)

	wantScrollback(t, m, strings.Repeat("z", 100))
	wantOutputRows(t, m, strings.Repeat("z", 80), strings.Repeat("z", 20))
}

// TestMultiLineEchoSplitsIntoRows verifies the echo path splits like
// Print, and that tab columns restart on each row rather than carrying
// across the whole message.
func TestMultiLineEchoSplitsIntoRows(t *testing.T) {
	m := newBareModel(t)

	next, _ := m.Update(printLineMsg("> dump\na\tb"))
	m = next.(*model)

	wantScrollback(t, m, "> dump", "a       b")
}

func TestEchoExpandsPreservedTabsBeforeScrollback(t *testing.T) {
	m := newBareModel(t)

	next, _ := m.Update(printLineMsg("> a\tb"))
	m = next.(*model)

	got := m.output.scrollback.at(0)
	if strings.ContainsRune(got, '\t') {
		t.Fatalf("raw tab reached scrollback: %q", got)
	}
	if !strings.Contains(got, "b") || len(got) <= len("> a b") {
		t.Fatalf("tab was not expanded for display: %q", got)
	}
}

// Regression #16: raw tabs must never reach the renderer. Bubbletea
// rerenders only changed rows; a row starting with \t makes the terminal
// skip cells without erasing them, resurrecting the previous frame
// (ghost columns). True render verification is the manual tmux route -
// this pins the model-layer guarantee that scrollback rows are tab-free.
func TestPrintedTabsAreExpanded(t *testing.T) {
	m := newTestModel(t)
	next, _ := m.Update(printLineMsg("\tDead-file cleanup"))
	m = next.(*model)
	found := false
	for i := 0; i < m.output.scrollback.len(); i++ {
		row := m.output.scrollback.at(i)
		if row == "        Dead-file cleanup" {
			found = true
		}
		if strings.Contains(row, "\t") {
			t.Errorf("raw tab reached scrollback row %d: %q", i, row)
		}
	}
	if !found {
		t.Errorf("expanded row not found in scrollback")
	}
	next, _ = m.Update(setPromptMsg("HP\t> "))
	m = next.(*model)
	if got := m.output.prompt; got != "HP      > " {
		t.Errorf("prompt = %q, want tab expanded", got)
	}
}

func newTestPane(width, height int, lines ...string) (*pane, *scrollback) {
	v := newPane(ui.OutputPaneName, 1000, defaultStyles())
	buf := v.scrollback
	v.setSize(width, height)
	for _, l := range lines {
		buf.append(l)
		v.onNewLines(1)
	}
	return v, buf
}

func viewRows(v *pane) []string {
	return strings.Split(v.view(), "\n")
}

func TestDenseSearchHighlight(t *testing.T) {
	for _, separator := range []string{"", " "} {
		line := strings.Repeat("x"+separator, 12)
		p := newPane("output", 1, defaultStyles())
		p.setSize(80, 1)
		p.write(line)
		match, ok := matchBufferRow(p.scrollback, 0, substringMatcher("x"))
		if !ok {
			t.Fatal("no match")
		}
		p.setHighlight(match.seq, match.ranges)
		got := p.view()
		if ansi.Strip(got) != line || len(got) > len(line)+64*len(match.ranges) {
			t.Errorf("highlighting %q produced %d bytes", line, len(got))
		}
	}
}

func TestWrappedSearchHighlightKeepsOnlyActiveStyle(t *testing.T) {
	p := newPane("output", 1, defaultStyles())
	p.setSize(8, 32)
	p.write("\x1b[31m" + strings.Repeat("xy", 128) + "\x1b[m")
	match, ok := matchBufferRow(p.scrollback, 0, substringMatcher("x"))
	if !ok {
		t.Fatal("no match")
	}
	p.setHighlight(match.seq, match.ranges)
	highlight := styledCell(p.styles.overlayMatch.Render("x"))
	plain := styledCell("\x1b[31my")
	for i, row := range strings.Split(p.view(), "\n") {
		if len(row) > 512 {
			t.Fatalf("row %d carried excess style history (%d bytes)", i, len(row))
		}
		if ansi.Strip(row) != "xyxyxyxy" {
			t.Fatalf("row %d lost content: %q", i, row)
		}
		canvas := newCanvas(8, 1)
		drawStyled(canvas, row, canvas.Bounds())
		for x := range 8 {
			want := plain
			if x%2 == 0 {
				want = highlight
			}
			if !canvas.CellAt(x, 0).Equal(want) {
				t.Fatalf("row %d column %d lost style: %q", i, x, row)
			}
		}
	}
}

func TestSearchHighlightPreservesWrapPoints(t *testing.T) {
	p, buf := newTestPane(3, 5, "abc  d")
	before := p.wrapped(0).rows
	p.setHighlight(buf.seq(0), []colRange{{2, 4}, {5, 6}})
	after := p.wrapped(0).rows
	if len(before) != len(after) {
		t.Fatalf("highlight moved a line break: %q -> %q", before, after)
	}
	for i, row := range after {
		if ansi.Strip(row) != before[i] || !strings.Contains(row, "\x1b[") {
			t.Fatalf("highlighted row %d = %q, want styled %q", i, row, before[i])
		}
	}
}
