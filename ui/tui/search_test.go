package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

func TestGrowingOutputOutputWindowPublishesLiveState(t *testing.T) {
	events := make(chan ui.UIEvent, 128)
	m := resizeModel(t, newModel(events), 30, 6)
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	})
	for i := 1; i <= 10; i++ {
		next, _ := m.Update(printLineMsg(fmt.Sprintf("line %d", i)))
		m = next.(*model)
	}
	next, _ := m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop})
	m = next.(*model)
	if m.output.Live() {
		t.Fatal("test setup did not scroll the constrained output pane")
	}
	if view := runetext.StripANSI(m.View().Content); strings.Contains(view, "output · scroll") {
		t.Fatalf("scrolled output has an unexpected default title: %q", view)
	}
	for len(events) > 0 {
		<-events
	}

	next, _ = m.Update(tea.WindowSizeMsg{Width: 30, Height: 20})
	m = next.(*model)
	if !m.output.Live() || m.output.NewLineCount() != 0 {
		t.Fatalf("expanded output remained scrolled: live=%v new=%d",
			m.output.Live(), m.output.NewLineCount())
	}
	if view := runetext.StripANSI(m.View().Content); strings.Contains(view, "output · scroll") {
		t.Fatalf("expanded output retained dirty scroll title: %q", view)
	}

	foundLive := false
	for len(events) > 0 {
		if state, ok := (<-events).(ui.ScrollStateChangedMsg); ok && !state.Scrolled && state.NewLines == 0 {
			foundLive = true
		}
	}
	if !foundLive {
		t.Fatal("resize did not publish the geometry-induced return to live mode")
	}
}

func TestClosingTallSearchPublishesGeometryInducedLiveState(t *testing.T) {
	events := make(chan ui.UIEvent, 128)
	m := resizeModel(t, newModel(events), 30, 12)
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderHorizontal},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	})
	for i := 1; i <= 5; i++ {
		next, _ := m.Update(printLineMsg(fmt.Sprintf("line %d", i)))
		m = next.(*model)
	}
	next, _ := m.Update(showSearchMsg{options: ui.SearchOptions{Query: "line"}})
	m = next.(*model)
	if !m.input.SearchActive() || m.layoutPlan.output.Dy() != 1 {
		t.Fatalf("search setup = active %v output height %d, want true and 1 (shared border)",
			m.input.SearchActive(), m.layoutPlan.output.Dy())
	}
	next, _ = m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop})
	m = next.(*model)
	if m.output.Live() {
		t.Fatal("test setup did not scroll the search-constrained output")
	}
	for len(events) > 0 {
		<-events
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(*model)
	if m.input.SearchActive() {
		t.Fatal("Escape did not close search")
	}
	if !m.output.Live() || m.output.NewLineCount() != 0 {
		t.Fatalf("post-search output = live %v new %d, want live zero state",
			m.output.Live(), m.output.NewLineCount())
	}
	if view := runetext.StripANSI(m.View().Content); strings.Contains(view, "output · scroll") {
		t.Fatalf("post-search output retained dirty title: %q", view)
	}

	foundLive := false
	for len(events) > 0 {
		if state, ok := (<-events).(ui.ScrollStateChangedMsg); ok && !state.Scrolled && state.NewLines == 0 {
			foundLive = true
		}
	}
	if !foundLive {
		t.Fatal("closing search did not publish the geometry-induced live state")
	}
}

// Search changes the input widget's intrinsic height as its result list
// grows and collapses. The output window must be sized for that final geometry
// before centering, or the selected source row can land just outside the
// visible window even though it is selected in the overlay.
func TestSearchFocusUsesFinalLayoutGeometry(t *testing.T) {
	events := make(chan ui.UIEvent, 64)
	m := newModel(events)

	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(*model)
	next, _ = m.Update(updateBarsMsg{"status": {Left: "status"}})
	m = next.(*model)

	for i := 0; i < 9; i++ {
		next, _ = m.Update(printLineMsg(fmt.Sprintf("match %d thief", i)))
		m = next.(*model)
	}
	next, _ = m.Update(printLineMsg("SELECTED thief"))
	m = next.(*model)
	for i := 0; i < 20; i++ {
		next, _ = m.Update(printLineMsg(fmt.Sprintf("quiet %d", i)))
		m = next.(*model)
	}

	// Establish the normal layout, then the shorter no-match navigator. Typing
	// the query expands it to its five-result maximum in one update.
	m.View()
	next, _ = m.Update(showSearchMsg{options: ui.SearchOptions{}})
	m = next.(*model)
	m.View()
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: "thief"})
	m = next.(*model)
	m.View()

	assertOutputWindowRowCentered(t, m.output.View(), "SELECTED thief")

	// Enter removes the overlay and expands the output window. The accepted row
	// must be centered again using that post-close height.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(*model)
	m.View()
	assertOutputWindowRowCentered(t, m.output.View(), "SELECTED thief")
	if m.searchView.focus == nil {
		t.Fatal("accepted search should retain its active-result marker")
	}
	committedSeq := m.searchView.focus.Seq
	assertOutputWindowRowHighlighted(t, m.output.View(), "SELECTED thief")

	// A replacement search may preview another row, but cancelling it restores
	// the previously committed focus from the grouped search lifecycle state.
	next, _ = m.Update(showSearchMsg{options: ui.SearchOptions{}})
	m = next.(*model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m = next.(*model)
	if m.searchView.focus == nil || m.searchView.focus.Seq == committedSeq {
		t.Fatal("replacement search did not preview an older result")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(*model)
	if m.searchView.focus == nil || m.searchView.focus.Seq != committedSeq {
		t.Fatal("cancelled replacement search did not restore committed focus")
	}
	assertOutputWindowRowHighlighted(t, m.output.View(), "SELECTED thief")

	// Deliberate output window navigation retires the accepted marker.
	next, _ = m.Update(updateConfigMsg{Mouse: true})
	m = next.(*model)
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(*model)
	if m.searchView.focus != nil {
		t.Fatal("manual scrolling should clear the accepted search marker")
	}
}

func TestSearchReportsInteractionStateSeparatelyFromScrollState(t *testing.T) {
	events := make(chan ui.UIEvent, 32)
	m := newModel(events)
	m.initialized = true
	m.width = 80
	m.height = 24

	next, _ := m.Update(showSearchMsg{options: ui.SearchOptions{}})
	m = next.(*model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	_ = next.(*model)

	var states []bool
	for len(events) > 0 {
		if state, ok := (<-events).(ui.SearchStateChangedMsg); ok {
			states = append(states, bool(state))
		}
	}
	if len(states) != 2 || !states[0] || states[1] {
		t.Fatalf("search active states = %v, want [true false]", states)
	}
}

func TestManualOutputWindowEntryPointsClearCommittedSearchFocus(t *testing.T) {
	tests := []struct {
		name  string
		msg   tea.Msg
		mouse bool
	}{
		{
			name: "fallback scroll key",
			msg:  tea.KeyPressMsg{Code: tea.KeyPgUp},
		},
		{
			name:  "mouse wheel",
			msg:   tea.MouseWheelMsg{Button: tea.MouseWheelUp},
			mouse: true,
		},
		{
			name: "Lua output-pane navigation",
			msg:  paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollUp, lines: 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestModel(t)
			if tt.mouse {
				next, _ := m.Update(updateConfigMsg{Mouse: true})
				m = next.(*model)
			}
			focus := searchMatch{Seq: m.output.Scrollback().Seq(50)}
			m.searchView.focus = &focus
			m.output.SetHighlight(focus.Seq, focus.Ranges)

			next, _ := m.Update(tt.msg)
			m = next.(*model)
			if m.searchView.focus != nil {
				t.Fatal("manual output window navigation retained committed search focus")
			}
		})
	}
}

func TestMouseWheelNavigatesActiveSearchMatches(t *testing.T) {
	m := newBareModel(t)
	next, _ := m.Update(updateConfigMsg{Mouse: true})
	m = next.(*model)
	for _, line := range []string{"thief oldest", "quiet", "thief middle", "quiet", "thief newest"} {
		m.output.Write(line)
	}

	m.inputCtl.ShowSearch(ui.SearchOptions{Query: "thief"})
	newest, ok := m.input.Search().Selected()
	if !ok || newest.Stripped != "thief newest" {
		t.Fatalf("initial selection = (%q, %v), want newest match", newest.Stripped, ok)
	}

	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(*model)
	middle, ok := m.input.Search().Selected()
	if !ok || middle.Stripped != "thief middle" {
		t.Fatalf("wheel up selection = (%q, %v), want older middle match", middle.Stripped, ok)
	}
	if !m.input.SearchActive() || m.searchView.focus == nil || m.searchView.focus.Seq != middle.Seq {
		t.Fatal("wheel navigation must keep search active and preview the selected match")
	}

	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(*model)
	selected, ok := m.input.Search().Selected()
	if !ok || selected.Seq != newest.Seq {
		t.Fatalf("wheel down selection = (%q, %v), want newer match", selected.Stripped, ok)
	}
}

func assertOutputWindowRowCentered(t *testing.T, view, want string) {
	t.Helper()
	rows := strings.Split(view, "\n")
	for i, row := range rows {
		if runetext.StripANSI(row) != want {
			continue
		}
		center := (len(rows) - 1) / 2
		if i < center-1 || i > center+1 {
			t.Fatalf("row %q rendered at output window row %d of %d, want it centered near %d\n%s",
				want, i, len(rows), center, runetext.StripANSI(view))
		}
		return
	}
	t.Fatalf("row %q is outside the output window:\n%s", want, runetext.StripANSI(view))
}

func assertOutputWindowRowHighlighted(t *testing.T, view, want string) {
	t.Helper()
	for _, row := range strings.Split(view, "\n") {
		if runetext.StripANSI(row) != want {
			continue
		}
		if !strings.Contains(row, "\x1b[") {
			t.Fatalf("row %q is visible but not highlighted:\n%s", want, runetext.StripANSI(view))
		}
		return
	}
	t.Fatalf("row %q is outside the output window:\n%s", want, runetext.StripANSI(view))
}

func newTestBuffer(lines ...string) *scrollback {
	buf := newScrollback(1000)
	for _, l := range lines {
		buf.Append(l)
	}
	return buf
}

func TestScanOlderReturnsChronologicalWindow(t *testing.T) {
	buf := newTestBuffer("a thief", "quiet", "the THIEF again")
	matches, more := scanOlder(buf, substringMatcher("thief"), buf.Seq(2), searchPageSize)
	if more {
		t.Error("small scan must not report more matches")
	}
	if len(matches) != 2 {
		t.Fatalf("got %d matches, want 2", len(matches))
	}
	if matches[0].Stripped != "a thief" || matches[1].Stripped != "the THIEF again" {
		t.Errorf("matches out of order: %q then %q", matches[0].Stripped, matches[1].Stripped)
	}
	if matches[0].Seq != buf.Seq(0) || matches[1].Seq != buf.Seq(2) {
		t.Error("match seq numbers must identify the source rows")
	}
}

func TestScanBackwardStripsANSIBeforeMatching(t *testing.T) {
	// The escape sequence splits the word in the raw row; matching must
	// run on stripped text, and columns must index the stripped row.
	buf := newTestBuffer("xx \x1b[31mthi\x1b[1mef\x1b[0m yy")
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.Seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1", len(matches))
	}
	m := matches[0]
	if m.Stripped != "xx thief yy" {
		t.Errorf("Stripped = %q", m.Stripped)
	}
	want := []colRange{{Start: 3, End: 8}}
	if len(m.Ranges) != 1 || m.Ranges[0] != want[0] {
		t.Errorf("Ranges = %v, want %v", m.Ranges, want)
	}
}

func TestScanBackwardWideRuneColumns(t *testing.T) {
	buf := newTestBuffer("日本 thief")
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.Seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1", len(matches))
	}
	// Two double-width runes + space = column 5.
	want := colRange{Start: 5, End: 10}
	if matches[0].Ranges[0] != want {
		t.Errorf("Ranges[0] = %v, want %v", matches[0].Ranges[0], want)
	}
}

func TestScanBackwardMultipleOccurrencesOneRow(t *testing.T) {
	buf := newTestBuffer("The thief robbed another thief.")
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.Seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("one row must yield one match, got %d", len(matches))
	}
	want := []colRange{{Start: 4, End: 9}, {Start: 25, End: 30}}
	if len(matches[0].Ranges) != 2 || matches[0].Ranges[0] != want[0] || matches[0].Ranges[1] != want[1] {
		t.Errorf("Ranges = %v, want %v", matches[0].Ranges, want)
	}
}

func TestScanBackwardNonOverlapping(t *testing.T) {
	buf := newTestBuffer("aaa")
	matches, _ := scanOlder(buf, substringMatcher("aa"), buf.Seq(0), searchPageSize)
	if len(matches) != 1 || len(matches[0].Ranges) != 1 {
		t.Fatalf("overlapping occurrences must not double-count: %+v", matches)
	}
}

func TestScanBackwardNonASCIIQuery(t *testing.T) {
	buf := newTestBuffer("der STRASSE entlang", "die straße")
	matches, _ := scanOlder(buf, substringMatcher("straße"), buf.Seq(1), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1 (simple fold does not equate ß/SS)", len(matches))
	}
	if matches[0].Stripped != "die straße" {
		t.Errorf("matched %q", matches[0].Stripped)
	}

	matches, _ = scanOlder(buf, substringMatcher("STRAßE"), buf.Seq(1), searchPageSize)
	if len(matches) != 1 {
		t.Errorf("case-folded non-ASCII query should match, got %d", len(matches))
	}
}

func TestScanOlderPagesNearestMatches(t *testing.T) {
	buf := newScrollback(1000)
	for i := 0; i < 300; i++ {
		buf.Append(fmt.Sprintf("thief %d", i))
	}
	matches, more := scanOlder(buf, substringMatcher("thief"), buf.Seq(299), searchPageSize)
	if len(matches) != searchPageSize {
		t.Fatalf("got %d matches, want page %d", len(matches), searchPageSize)
	}
	if !more {
		t.Error("page with older matches remaining must report more")
	}
	if matches[0].Stripped != "thief 50" || matches[len(matches)-1].Stripped != "thief 299" {
		t.Errorf("page = %q ... %q, want chronological nearest window",
			matches[0].Stripped, matches[len(matches)-1].Stripped)
	}

	// Exactly one page, all scanned: no older matches remain.
	buf2 := newScrollback(1000)
	for i := 0; i < searchPageSize; i++ {
		buf2.Append("thief")
	}
	_, more = scanOlder(buf2, substringMatcher("thief"), buf2.Seq(searchPageSize-1), searchPageSize)
	if more {
		t.Error("scan that reached the oldest row must not report more")
	}
}

func newTestSearch(lines ...string) *search {
	return newSearch(newTestBuffer(lines...), defaultStyles())
}

// Preserve search state and allocate its Input renderer within the limit.
func searchInput(s *search, width, limit int) *inputField {
	in := newInputField(s.styles, s)
	in.overlay = overlaySearch
	in.SetSize(width, in.MeasureHeight(width, limit))
	return in
}

func TestSearchOpenPreservesQueryAndTypingReplaces(t *testing.T) {
	s := newTestSearch("a thief", "a guard")

	s.Open("thief", searchScope{})
	if len(s.matches) != 1 {
		t.Fatalf("open with query should scan: %d matches", len(s.matches))
	}

	// Reopen without a query: last query kept.
	s.Open("", searchScope{})
	if s.Query() != "thief" {
		t.Errorf("Query = %q, want preserved %q", s.Query(), "thief")
	}

	// First rune typed after open replaces the preserved query.
	s.TypeRunes([]rune("g"))
	if s.Query() != "g" {
		t.Errorf("Query = %q, want %q (pristine replace)", s.Query(), "g")
	}
	s.TypeRunes([]rune("uard"))
	if s.Query() != "guard" {
		t.Errorf("Query = %q, want %q", s.Query(), "guard")
	}
	if len(s.matches) != 1 || s.matches[0].Stripped != "a guard" {
		t.Errorf("typing must rescan: %+v", s.matches)
	}

	s.Backspace()
	if s.Query() != "guar" {
		t.Errorf("Backspace: Query = %q, want %q", s.Query(), "guar")
	}
}

func TestSearchSelectionUsesChronologicalOlderNewerWithoutWrapping(t *testing.T) {
	s := newTestSearch("thief 1", "thief 2", "thief 3")
	s.Open("thief", searchScope{})

	if m, ok := s.Selected(); !ok || m.Stripped != "thief 3" {
		t.Fatalf("initial selection should be the newest match, got %+v", m)
	}
	s.SelectOlder()
	if m, _ := s.Selected(); m.Stripped != "thief 2" {
		t.Errorf("SelectOlder should step backward, got %q", m.Stripped)
	}
	s.SelectOlder()
	s.SelectOlder() // stops at oldest
	if m, _ := s.Selected(); m.Stripped != "thief 1" {
		t.Errorf("selection should stop at oldest, got %q", m.Stripped)
	}
	s.SelectNewer()
	if m, _ := s.Selected(); m.Stripped != "thief 2" {
		t.Errorf("SelectNewer should step forward, got %q", m.Stripped)
	}
}

func TestSearchStartsAtScrolledOriginRatherThanNewestPage(t *testing.T) {
	buf := newScrollback(1000)
	for i := 0; i < 10; i++ {
		text := "quiet"
		if i == 5 {
			text = "nearby thief"
		}
		buf.Append(text)
	}
	origin := buf.Seq(9)
	for i := 0; i < searchPageSize+20; i++ {
		buf.Append(fmt.Sprintf("newer thief %d", i))
	}

	s := newSearch(buf, defaultStyles())
	s.Open("thief", searchScope{OriginSeq: origin, OriginSet: true})
	m, ok := s.Selected()
	if !ok || m.Stripped != "nearby thief" {
		t.Fatalf("selected %+v, want closest older match at the output window origin", m)
	}
}

func TestSearchLoadsAnotherOlderPageWithoutWrapping(t *testing.T) {
	buf := newScrollback(1000)
	for i := 0; i < 300; i++ {
		buf.Append(fmt.Sprintf("thief %d", i))
	}
	s := newSearch(buf, defaultStyles())
	s.Open("thief", searchScope{})

	// The initial page covers 50..299 with 299 selected. The 250th older
	// step crosses that loaded edge and selects 49 from the next page.
	for i := 0; i < searchPageSize; i++ {
		s.SelectOlder()
	}
	m, ok := s.Selected()
	if !ok || m.Stripped != "thief 49" {
		t.Fatalf("selected %+v, want first selection from the next older page", m)
	}
	if len(s.matches) != 300 || s.olderMore {
		t.Fatalf("loaded matches/more = %d/%v, want complete 300/false", len(s.matches), s.olderMore)
	}
}

func TestSearchFreezesCorpusUntilReopen(t *testing.T) {
	buf := newTestBuffer("thief before open")
	s := newSearch(buf, defaultStyles())
	s.Open("thief", searchScope{})
	buf.Append("thief after open")

	// First typing replaces the preserved query and forces a rescan. The row
	// appended after Open must remain outside this search session.
	s.TypeRunes([]rune("thief"))
	if len(s.matches) != 1 || s.matches[0].Stripped != "thief before open" {
		t.Fatalf("frozen search included later output: %+v", s.matches)
	}
}

func TestSearchReopenResumesCommittedSequence(t *testing.T) {
	buf := newTestBuffer("thief 1", "quiet", "thief 2", "thief 3")
	s := newSearch(buf, defaultStyles())
	s.Open("thief", searchScope{})
	s.SelectOlder()
	committed, _ := s.Selected()

	s.Open("", searchScope{OriginSeq: buf.Seq(3), OriginSet: true, ResumeSeq: committed.Seq, ResumeSet: true})
	resumed, ok := s.Selected()
	if !ok || resumed.Seq != committed.Seq {
		t.Fatalf("resumed %+v, want committed sequence %d", resumed, committed.Seq)
	}
}

func TestSearchViewHeaderAndRows(t *testing.T) {
	s := newTestSearch("one thief", "two", "THIEF two")
	s.Open("thief", searchScope{})

	view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).View())
	if !strings.Contains(view, "2/2") {
		t.Errorf("header should show newest as the final chronological match, view:\n%s", view)
	}
	if !strings.Contains(view, "Search:") || !strings.Contains(view, "thief█") {
		t.Errorf("header should show the query with cursor, view:\n%s", view)
	}
	if !strings.Contains(view, "THIEF two") {
		t.Errorf("view should list the newest match, view:\n%s", view)
	}

	if !strings.Contains(view, "↑ older") || !strings.Contains(view, "↓ newer") {
		t.Errorf("footer should explain temporal navigation, view:\n%s", view)
	}
	s.SelectOlder()
	if view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).View()); !strings.Contains(view, "1/2") {
		t.Errorf("count should follow selection, view:\n%s", view)
	}
}

func TestSearchViewNoMatches(t *testing.T) {
	s := newTestSearch("nothing here")
	s.Open("zzz", searchScope{})

	view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).View())
	if !strings.Contains(view, "0/0") || !strings.Contains(view, "No matches") {
		t.Errorf("empty result view wrong:\n%s", view)
	}
	if _, ok := s.Selected(); ok {
		t.Error("Selected must report none for an empty result")
	}
}

func TestConstrainedSearchAlwaysRendersSelectedMatch(t *testing.T) {
	lines := make([]string, 8)
	for i := range lines {
		lines[i] = fmt.Sprintf("thief %d", i+1)
	}
	s := newTestSearch(lines...)
	s.Open("thief", searchScope{})
	if selected, ok := s.Selected(); !ok || selected.Stripped != "thief 8" {
		t.Fatalf("test setup selected %+v, want newest match", selected)
	}

	for _, height := range []int{2, 3, 4} {
		view := runetext.StripANSI(searchInput(s, 40, height).View())
		if !strings.Contains(view, "thief 8") {
			t.Fatalf("height %d hid selected match:\n%s", height, view)
		}
	}
}

func TestSearchViewPartialCount(t *testing.T) {
	buf := newScrollback(1000)
	for i := 0; i < 300; i++ {
		buf.Append("thief")
	}
	s := newSearch(buf, defaultStyles())
	s.Open("thief", searchScope{})

	if view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).View()); !strings.Contains(view, "250+ matches") {
		t.Errorf("partial scan should avoid a false ordinal, view:\n%s", view)
	}
}

func TestSearchInputMeasuredHeight(t *testing.T) {
	s := newTestSearch("thief 1", "thief 2")
	s.Open("thief", searchScope{})
	// 2 results + help + query field + one internal separator
	if got := searchInput(s, 60, ui.MaxLayoutCells).MeasureHeight(60, 100); got != 5 {
		t.Errorf("input height = %d, want 5", got)
	}
	s.Open("", searchScope{})
	s.TypeRunes([]rune("zzz"))
	// Placeholder + help + query field + one internal separator
	if got := searchInput(s, 60, ui.MaxLayoutCells).MeasureHeight(60, 100); got != 4 {
		t.Errorf("input height = %d, want 4", got)
	}
}

func TestSearchInputMeasuredHeightCapsAtFiveResults(t *testing.T) {
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("thief %d", i)
	}
	s := newTestSearch(lines...)
	s.Open("thief", searchScope{})
	// Five results + help + query field + one internal separator
	if got := searchInput(s, 60, ui.MaxLayoutCells).MeasureHeight(60, 100); got != 8 {
		t.Errorf("input height = %d, want 8", got)
	}
}

func TestSearchSeqStableAcrossEviction(t *testing.T) {
	buf := newScrollback(5)
	buf.Append("the thief")
	for i := 0; i < 4; i++ {
		buf.Append("filler")
	}
	s := newSearch(buf, defaultStyles())
	s.Open("thief", searchScope{})
	m, ok := s.Selected()
	if !ok {
		t.Fatal("expected a match")
	}
	// Evict the matched row: its seq no longer resolves, matches are a
	// snapshot and simply point at a gone row.
	buf.Append("evictor")
	if _, ok := buf.IndexOf(m.Seq); ok {
		t.Error("matched row should be evicted in this scenario")
	}
}

// Scrollback holds logical lines, so a phrase the output window wraps
// across rows still matches.
func TestSearchMatchesAcrossOutputSoftWrap(t *testing.T) {
	v := newPane(ui.OutputPaneName, 100, defaultStyles())
	v.SetSize(10, 3)
	v.Write("you see a goblin warrior here")
	matches, _ := scanOlder(v.Scrollback(), substringMatcher("goblin warrior"), v.Scrollback().Seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want the wrapped phrase to match once", len(matches))
	}
}

func TestSearchListShowsMatchPastRowWidth(t *testing.T) {
	buf := newTestBuffer(strings.Repeat("x", 60) + " thief")
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.Seq(0), searchPageSize)
	s := newSearch(buf, defaultStyles())
	row := runetext.StripANSI(s.renderMatch(matches[0], 30, false))
	if !strings.Contains(row, "thief") || !strings.Contains(row, "…") {
		t.Fatalf("list row = %q, want the match visible behind an ellipsis", row)
	}
}
