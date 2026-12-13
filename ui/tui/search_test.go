package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

func TestGrowingOutputWindowPublishesLiveState(t *testing.T) {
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
	if m.output.live {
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
	if !m.output.live || m.output.newLines != 0 {
		t.Fatalf("expanded output remained scrolled: live=%v new=%d",
			m.output.live, m.output.newLines)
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
	next, _ := m.Update(ui.SearchOptions{Query: "line"})
	m = next.(*model)
	if m.input.mode != modeSearch || m.layoutPlan.output.Dy() != 1 {
		t.Fatalf("search setup = active %v output height %d, want true and 1 (shared border)",
			m.input.mode == modeSearch, m.layoutPlan.output.Dy())
	}
	next, _ = m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop})
	m = next.(*model)
	if m.output.live {
		t.Fatal("test setup did not scroll the search-constrained output")
	}
	for len(events) > 0 {
		<-events
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(*model)
	if m.input.mode == modeSearch {
		t.Fatal("Escape did not close search")
	}
	if !m.output.live || m.output.newLines != 0 {
		t.Fatalf("post-search output = live %v new %d, want live zero state",
			m.output.live, m.output.newLines)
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
	next, _ = m.Update(ui.SearchOptions{})
	m = next.(*model)
	m.View()
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: "thief"})
	m = next.(*model)
	m.View()

	assertOutputWindowRowCentered(t, m.output.view(), "SELECTED thief")

	// Enter removes the overlay and expands the output window. The accepted row
	// must be centered again using that post-close height.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(*model)
	m.View()
	assertOutputWindowRowCentered(t, m.output.view(), "SELECTED thief")
	if m.input.search.view.focus == nil {
		t.Fatal("accepted search should retain its active-result marker")
	}
	committedSeq := m.input.search.view.focus.seq
	assertOutputWindowRowHighlighted(t, m.output.view(), "SELECTED thief")

	// A replacement search may preview another row, but cancelling it restores
	// the previously committed focus from the grouped search lifecycle state.
	next, _ = m.Update(ui.SearchOptions{})
	m = next.(*model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m = next.(*model)
	if m.input.search.view.focus == nil || m.input.search.view.focus.seq == committedSeq {
		t.Fatal("replacement search did not preview an older result")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(*model)
	if m.input.search.view.focus == nil || m.input.search.view.focus.seq != committedSeq {
		t.Fatal("cancelled replacement search did not restore committed focus")
	}
	assertOutputWindowRowHighlighted(t, m.output.view(), "SELECTED thief")

	// Deliberate output window navigation retires the accepted marker.
	next, _ = m.Update(ui.Config{Mouse: true})
	m = next.(*model)
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(*model)
	if m.input.search.view.focus != nil {
		t.Fatal("manual scrolling should clear the accepted search marker")
	}
}

func TestSearchReportsInteractionStateSeparatelyFromScrollState(t *testing.T) {
	events := make(chan ui.UIEvent, 32)
	m := newModel(events)
	m.initialized = true
	m.width = 80
	m.height = 24

	next, _ := m.Update(ui.SearchOptions{})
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
				next, _ := m.Update(ui.Config{Mouse: true})
				m = next.(*model)
			}
			focus := searchMatch{seq: m.output.scrollback.seq(50)}
			m.input.search.view.focus = &focus
			m.output.setHighlight(focus.seq, focus.ranges)

			next, _ := m.Update(tt.msg)
			m = next.(*model)
			if m.input.search.view.focus != nil {
				t.Fatal("manual output window navigation retained committed search focus")
			}
		})
	}
}

func TestMouseWheelNavigatesActiveSearchMatches(t *testing.T) {
	m := newBareModel(t)
	next, _ := m.Update(ui.Config{Mouse: true})
	m = next.(*model)
	for _, line := range []string{"thief oldest", "quiet", "thief middle", "quiet", "thief newest"} {
		m.output.write(line)
	}

	m.input.showSearch(ui.SearchOptions{Query: "thief"})
	newest, ok := m.input.search.selectedMatch()
	if !ok || newest.stripped != "thief newest" {
		t.Fatalf("initial selection = (%q, %v), want newest match", newest.stripped, ok)
	}

	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(*model)
	middle, ok := m.input.search.selectedMatch()
	if !ok || middle.stripped != "thief middle" {
		t.Fatalf("wheel up selection = (%q, %v), want older middle match", middle.stripped, ok)
	}
	if m.input.mode != modeSearch || m.input.search.view.focus == nil || m.input.search.view.focus.seq != middle.seq {
		t.Fatal("wheel navigation must keep search active and preview the selected match")
	}

	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(*model)
	selected, ok := m.input.search.selectedMatch()
	if !ok || selected.seq != newest.seq {
		t.Fatalf("wheel down selection = (%q, %v), want newer match", selected.stripped, ok)
	}
}

func TestScanOlderReturnsChronologicalWindow(t *testing.T) {
	buf := newTestBuffer("a thief", "quiet", "the THIEF again")
	matches, more := scanOlder(buf, substringMatcher("thief"), buf.seq(2), searchPageSize)
	if more {
		t.Error("small scan must not report more matches")
	}
	if len(matches) != 2 {
		t.Fatalf("got %d matches, want 2", len(matches))
	}
	if matches[0].stripped != "a thief" || matches[1].stripped != "the THIEF again" {
		t.Errorf("matches out of order: %q then %q", matches[0].stripped, matches[1].stripped)
	}
	if matches[0].seq != buf.seq(0) || matches[1].seq != buf.seq(2) {
		t.Error("match seq numbers must identify the source rows")
	}
}

func TestScanOlderStripsANSIBeforeMatching(t *testing.T) {
	// The escape sequence splits the word in the raw row; matching must
	// run on stripped text, and columns must index the stripped row.
	buf := newTestBuffer("xx \x1b[31mthi\x1b[1mef\x1b[0m yy")
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1", len(matches))
	}
	m := matches[0]
	if m.stripped != "xx thief yy" {
		t.Errorf("stripped = %q", m.stripped)
	}
	want := []colRange{{start: 3, end: 8}}
	if len(m.ranges) != 1 || m.ranges[0] != want[0] {
		t.Errorf("ranges = %v, want %v", m.ranges, want)
	}
}

func TestSearchKeepsStyledMatchesAcrossScans(t *testing.T) {
	buf := newTestBuffer("first \x1b[31mÉ\x1b[0mcho", "no match", "\x1b[32méch\x1b[0mo last")
	match := substringMatcher("écho")
	older, _ := scanOlder(buf, match, buf.seq(1), searchPageSize)
	newer, _ := scanNewer(buf, match, buf.seq(1), buf.seq(2), searchPageSize)
	if len(older) != 1 || len(newer) != 1 {
		t.Fatalf("matches before/after anchor = %d/%d, want 1/1", len(older), len(newer))
	}
	if older[0].stripped != "first Écho" || newer[0].stripped != "écho last" {
		t.Fatalf("matched rows = %q and %q", older[0].stripped, newer[0].stripped)
	}
}

func TestStyledSearchMissReusesBuffer(t *testing.T) {
	buf := newTestBuffer()
	for range 1000 {
		buf.append("a \x1b[32mgreen\x1b[0m room")
	}
	match := substringMatcher("missing")
	allocs := testing.AllocsPerRun(10, func() {
		scanOlder(buf, match, buf.seq(buf.len()-1), searchPageSize)
	})
	if allocs != 0 {
		t.Fatalf("a search miss allocated %.0f times for 1000 styled lines", allocs)
	}
}

func TestScanOlderWideRuneColumns(t *testing.T) {
	buf := newTestBuffer("日本 thief")
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1", len(matches))
	}
	// Two double-width runes + space = column 5.
	want := colRange{start: 5, end: 10}
	if matches[0].ranges[0] != want {
		t.Errorf("ranges[0] = %v, want %v", matches[0].ranges[0], want)
	}
}

func TestMatchColumnsKeepsGraphemesIntact(t *testing.T) {
	buf := newTestBuffer("1️⃣ 1")
	m, ok := matchBufferRow(buf, 0, substringMatcher("1"))
	if !ok || len(m.ranges) != 2 || m.ranges[0] != (colRange{0, 2}) || m.ranges[1] != (colRange{3, 4}) {
		t.Fatalf("match columns = %v", m.ranges)
	}
}

func TestScanOlderMultipleOccurrencesOneRow(t *testing.T) {
	buf := newTestBuffer("The thief robbed another thief.")
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("one row must yield one match, got %d", len(matches))
	}
	want := []colRange{{start: 4, end: 9}, {start: 25, end: 30}}
	if len(matches[0].ranges) != 2 || matches[0].ranges[0] != want[0] || matches[0].ranges[1] != want[1] {
		t.Errorf("ranges = %v, want %v", matches[0].ranges, want)
	}
}

func TestSearchSingleByteQueries(t *testing.T) {
	buf := newTestBuffer("A@a")
	for query, count := range map[string]int{"a": 2, "A": 2, "@": 1, "`": 0, "": 0} {
		m, _ := matchBufferRow(buf, 0, substringMatcher(query))
		if len(m.ranges) != count {
			t.Errorf("query %q matched %v, want %d occurrences", query, m.ranges, count)
		}
	}
}

func TestScanOlderNonOverlapping(t *testing.T) {
	buf := newTestBuffer("aaa")
	matches, _ := scanOlder(buf, substringMatcher("aa"), buf.seq(0), searchPageSize)
	if len(matches) != 1 || len(matches[0].ranges) != 1 {
		t.Fatalf("overlapping occurrences must not double-count: %+v", matches)
	}
}

func TestScanOlderNonASCIIQuery(t *testing.T) {
	buf := newTestBuffer("der STRASSE entlang", "die straße")
	matches, _ := scanOlder(buf, substringMatcher("straße"), buf.seq(1), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1 (simple fold does not equate ß/SS)", len(matches))
	}
	if matches[0].stripped != "die straße" {
		t.Errorf("matched %q", matches[0].stripped)
	}

	matches, _ = scanOlder(buf, substringMatcher("STRAßE"), buf.seq(1), searchPageSize)
	if len(matches) != 1 {
		t.Errorf("case-folded non-ASCII query should match, got %d", len(matches))
	}
}

func TestScanOlderPagesNearestMatches(t *testing.T) {
	buf := newScrollback(1000)
	for i := 0; i < 300; i++ {
		buf.append(fmt.Sprintf("thief %d", i))
	}
	matches, more := scanOlder(buf, substringMatcher("thief"), buf.seq(299), searchPageSize)
	if len(matches) != searchPageSize {
		t.Fatalf("got %d matches, want page %d", len(matches), searchPageSize)
	}
	if !more {
		t.Error("page with older matches remaining must report more")
	}
	if matches[0].stripped != "thief 50" || matches[len(matches)-1].stripped != "thief 299" {
		t.Errorf("page = %q ... %q, want chronological nearest window",
			matches[0].stripped, matches[len(matches)-1].stripped)
	}

	// Exactly one page, all scanned: no older matches remain.
	buf2 := newScrollback(1000)
	for i := 0; i < searchPageSize; i++ {
		buf2.append("thief")
	}
	_, more = scanOlder(buf2, substringMatcher("thief"), buf2.seq(searchPageSize-1), searchPageSize)
	if more {
		t.Error("scan that reached the oldest row must not report more")
	}
}

func TestSearchOpenPreservesQueryAndTypingReplaces(t *testing.T) {
	s := newTestSearch("a thief", "a guard")

	s.open("thief")
	if len(s.matches) != 1 {
		t.Fatalf("open with query should scan: %d matches", len(s.matches))
	}

	// Reopen without a query: last query kept.
	s.open("")
	if s.query != "thief" {
		t.Errorf("query = %q, want preserved %q", s.query, "thief")
	}

	// First rune typed after open replaces the preserved query.
	s.typeText("g")
	if s.query != "g" {
		t.Errorf("query = %q, want %q (pristine replace)", s.query, "g")
	}
	s.typeText("uard")
	if s.query != "guard" {
		t.Errorf("query = %q, want %q", s.query, "guard")
	}
	if len(s.matches) != 1 || s.matches[0].stripped != "a guard" {
		t.Errorf("typing must rescan: %+v", s.matches)
	}

	s.backspace()
	if s.query != "guar" {
		t.Errorf("backspace: query = %q, want %q", s.query, "guar")
	}
}

func TestSearchSelectionUsesChronologicalOlderNewerWithoutWrapping(t *testing.T) {
	s := newTestSearch("thief 1", "thief 2", "thief 3")
	s.open("thief")

	if m, ok := s.selectedMatch(); !ok || m.stripped != "thief 3" {
		t.Fatalf("initial selection should be the newest match, got %+v", m)
	}
	s.selectOlder()
	if m, _ := s.selectedMatch(); m.stripped != "thief 2" {
		t.Errorf("selectOlder should step backward, got %q", m.stripped)
	}
	s.selectOlder()
	s.selectOlder() // stops at oldest
	if m, _ := s.selectedMatch(); m.stripped != "thief 1" {
		t.Errorf("selection should stop at oldest, got %q", m.stripped)
	}
	s.selectNewer()
	if m, _ := s.selectedMatch(); m.stripped != "thief 2" {
		t.Errorf("selectNewer should step forward, got %q", m.stripped)
	}
}

func TestSearchStartsAtScrolledOriginRatherThanNewestPage(t *testing.T) {
	s := newTestSearch()
	buf := s.output.scrollback
	for i := 0; i < 10; i++ {
		text := "quiet"
		if i == 5 {
			text = "nearby thief"
		}
		buf.append(text)
	}
	origin := buf.seq(9)
	for i := 0; i < searchPageSize+20; i++ {
		buf.append(fmt.Sprintf("newer thief %d", i))
	}

	s.output.scrollUp(searchPageSize + 20)
	s.open("thief")
	if s.view.snapshot.bottomSeq != origin {
		t.Fatal("search lost scrolled origin")
	}
	m, ok := s.selectedMatch()
	if !ok || m.stripped != "nearby thief" {
		t.Fatalf("selected %+v, want closest older match at the output window origin", m)
	}
}

func TestSearchLoadsAnotherOlderPageWithoutWrapping(t *testing.T) {
	s := newTestSearch()
	buf := s.output.scrollback
	for i := 0; i < 300; i++ {
		buf.append(fmt.Sprintf("thief %d", i))
	}
	s.open("thief")

	// The initial page covers 50..299 with 299 selected. The 250th older
	// step crosses that loaded edge and selects 49 from the next page.
	for i := 0; i < searchPageSize; i++ {
		s.selectOlder()
	}
	m, ok := s.selectedMatch()
	if !ok || m.stripped != "thief 49" {
		t.Fatalf("selected %+v, want first selection from the next older page", m)
	}
	if len(s.matches) != 300 || s.olderMore {
		t.Fatalf("loaded matches/more = %d/%v, want complete 300/false", len(s.matches), s.olderMore)
	}
}

func TestSearchFreezesCorpusUntilReopen(t *testing.T) {
	s := newTestSearch("thief before open")
	buf := s.output.scrollback
	s.open("thief")
	buf.append("thief after open")

	// First typing replaces the preserved query and forces a rescan. The row
	// appended after open must remain outside this search session.
	s.typeText("thief")
	if len(s.matches) != 1 || s.matches[0].stripped != "thief before open" {
		t.Fatalf("frozen search included later output: %+v", s.matches)
	}
}

func TestSearchCloseReleasesPages(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		t.Run(fmt.Sprintf("accepted=%t", accepted), func(t *testing.T) {
			s := newTestSearch()
			for range 2 * searchPageSize {
				s.output.scrollback.append("thief")
			}
			s.open("thief")
			for range searchPageSize {
				s.selectOlder()
			}
			if len(s.matches) <= searchPageSize {
				t.Fatal("expected to load another page")
			}

			s.close(accepted)
			s.applyPosition(false)
			if s.matches != nil {
				t.Fatalf("closed search retained %d matches", len(s.matches))
			}
			if s.query != "thief" || (s.output.highlight != nil) != accepted {
				t.Fatal("closing search lost the query or left the wrong highlight")
			}
		})
	}
}

func TestSearchReopenResumesCommittedSequence(t *testing.T) {
	s := newTestSearch("thief 1", "quiet", "thief 2", "thief 3")
	s.open("thief")
	s.selectOlder()
	committed, _ := s.selectedMatch()

	s.close(true)
	s.open("")
	resumed, ok := s.selectedMatch()
	if !ok || resumed.seq != committed.seq {
		t.Fatalf("resumed %+v, want committed sequence %d", resumed, committed.seq)
	}
}

func TestSearchViewHeaderAndRows(t *testing.T) {
	s := newTestSearch("one thief", "two", "THIEF two")
	s.open("thief")

	view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).view())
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
	s.selectOlder()
	if view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).view()); !strings.Contains(view, "1/2") {
		t.Errorf("count should follow selection, view:\n%s", view)
	}
}

func TestSearchViewNoMatches(t *testing.T) {
	s := newTestSearch("nothing here")
	s.open("zzz")

	view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).view())
	if !strings.Contains(view, "0/0") || !strings.Contains(view, "No matches") {
		t.Errorf("empty result view wrong:\n%s", view)
	}
	if _, ok := s.selectedMatch(); ok {
		t.Error("selectedMatch must report none for an empty result")
	}
}

func TestConstrainedSearchAlwaysRendersSelectedMatch(t *testing.T) {
	lines := make([]string, 8)
	for i := range lines {
		lines[i] = fmt.Sprintf("thief %d", i+1)
	}
	s := newTestSearch(lines...)
	s.open("thief")
	if selected, ok := s.selectedMatch(); !ok || selected.stripped != "thief 8" {
		t.Fatalf("test setup selected %+v, want newest match", selected)
	}

	for _, height := range []int{2, 3, 4} {
		view := runetext.StripANSI(searchInput(s, 40, height).view())
		if !strings.Contains(view, "thief 8") {
			t.Fatalf("height %d hid selected match:\n%s", height, view)
		}
	}
}

func TestSearchViewPartialCount(t *testing.T) {
	s := newTestSearch()
	buf := s.output.scrollback
	for i := 0; i < 300; i++ {
		buf.append("thief")
	}
	s.open("thief")

	if view := runetext.StripANSI(searchInput(s, 60, ui.MaxLayoutCells).view()); !strings.Contains(view, "250+ matches") {
		t.Errorf("partial scan should avoid a false ordinal, view:\n%s", view)
	}
}

func TestSearchInputMeasuredHeight(t *testing.T) {
	s := newTestSearch("thief 1", "thief 2")
	s.open("thief")
	// 2 results + help + query field + one internal separator
	if got := searchInput(s, 60, ui.MaxLayoutCells).measureHeight(60, 100); got != 5 {
		t.Errorf("input height = %d, want 5", got)
	}
	s.open("")
	s.typeText("zzz")
	// Placeholder + help + query field + one internal separator
	if got := searchInput(s, 60, ui.MaxLayoutCells).measureHeight(60, 100); got != 4 {
		t.Errorf("input height = %d, want 4", got)
	}
}

func TestSearchInputMeasuredHeightCapsAtFiveResults(t *testing.T) {
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("thief %d", i)
	}
	s := newTestSearch(lines...)
	s.open("thief")
	// Five results + help + query field + one internal separator
	if got := searchInput(s, 60, ui.MaxLayoutCells).measureHeight(60, 100); got != 8 {
		t.Errorf("input height = %d, want 8", got)
	}
}

func TestSearchSeqStableAcrossEviction(t *testing.T) {
	s := newSearch(newPane(ui.OutputPaneName, 5, defaultStyles()))
	buf := s.output.scrollback
	buf.append("the thief")
	for i := 0; i < 4; i++ {
		buf.append("filler")
	}
	s.open("thief")
	m, ok := s.selectedMatch()
	if !ok {
		t.Fatal("expected a match")
	}
	// Evict the matched row: its seq no longer resolves, matches are a
	// snapshot and simply point at a gone row.
	buf.append("evictor")
	if _, ok := buf.indexOf(m.seq); ok {
		t.Error("matched row should be evicted in this scenario")
	}
}

// Scrollback holds logical lines, so a phrase the output window wraps
// across rows still matches.
func TestSearchMatchesAcrossOutputSoftWrap(t *testing.T) {
	v := newPane(ui.OutputPaneName, 100, defaultStyles())
	v.setSize(10, 3)
	v.write("you see a goblin warrior here")
	matches, _ := scanOlder(v.scrollback, substringMatcher("goblin warrior"), v.scrollback.seq(0), searchPageSize)
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want the wrapped phrase to match once", len(matches))
	}
}

func TestSearchListShowsMatchPastRowWidth(t *testing.T) {
	s := newTestSearch(strings.Repeat("x", 60) + " thief")
	buf := s.output.scrollback
	matches, _ := scanOlder(buf, substringMatcher("thief"), buf.seq(0), searchPageSize)
	row := runetext.StripANSI(s.renderMatch(matches[0], 30, false))
	if !strings.Contains(row, "thief") || !strings.Contains(row, "…") {
		t.Fatalf("list row = %q, want the match visible behind an ellipsis", row)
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

func newTestSearch(lines ...string) *search {
	output := newPane(ui.OutputPaneName, 1000, defaultStyles())
	output.setSize(80, 1)
	for _, line := range lines {
		output.scrollback.append(line)
	}
	return newSearch(output)
}

// Preserve search state and allocate its inputField renderer within the limit.
func searchInput(s *search, width, limit int) *inputField {
	in := newInputField(s.output.styles, s)
	in.mode = modeSearch
	in.setSize(width, in.measureHeight(width, limit))
	return in
}

func TestEmptySearchBackspaceRestoresPositionAfterExternalScroll(t *testing.T) {
	m := newTestModel(t)
	m.Update(ui.SearchOptions{})
	m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop})
	if m.output.live {
		t.Fatal("external scroll did not move output")
	}
	m.Update(keyPress(tea.KeyBackspace))
	if !m.output.live {
		t.Fatal("empty query did not restore the original live position")
	}
}
