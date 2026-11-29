package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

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

// Model supplies inputHost search effects: the output window half of scrollback
// search. The controller drives the mode; these methods move the
// output window. They never report scroll state themselves: renderIfDue
// reports whatever position the update settles on.

// openSearch snapshots the output window and committed highlight for cancel, then
// returns the temporal origin the Search widget should scan around.
func (m *Model) openSearch() searchScope {
	m.searchView.snapshot = m.output.SaveScroll()
	m.searchView.priorFocus = m.searchView.focus
	m.notifySession(ui.SearchStateChangedMsg(true))

	scope := searchScope{}
	if m.output.Scrollback().Count() > 0 {
		scope.OriginSeq = m.searchView.snapshot.BottomSeq
		scope.OriginSet = true
	}
	if m.searchView.focus != nil {
		scope.ResumeSeq = m.searchView.focus.Seq
		scope.ResumeSet = true
	}
	return scope
}

// applySearchPosition runs after layout, keeping active previews centered and
// settling a close against the final output window rather than an intermediate one.
func (m *Model) applySearchPosition(geometryChanged bool) {
	state := &m.searchView
	if !state.positionPending && !(m.input.SearchActive() && geometryChanged) {
		return
	}
	if state.restore != nil {
		m.output.RestoreScroll(*state.restore)
	} else if state.focus != nil {
		m.output.CenterOn(state.focus.Seq, state.focus.Col())
	}
	state.positionPending, state.restore = false, nil
}

// previewSearch centers and highlights the selected match; with no
// match it returns the output window to the pre-search position.
func (m *Model) previewSearch(match searchMatch, ok bool) {
	m.searchView.positionPending = true
	m.searchView.restore = nil
	if ok {
		m.searchView.focus = &match
		m.output.SetHighlight(match.Seq, match.Ranges)
	} else {
		m.searchView.focus = nil
		m.output.ClearHighlight()
		snapshot := m.searchView.snapshot
		m.searchView.restore = &snapshot
	}
}

// commitSearch keeps the accepted match centered and highlighted after the
// navigator closes. Manual output window navigation clears the marker.
func (m *Model) commitSearch() {
	m.searchView.positionPending = true
	if m.searchView.focus != nil {
		m.output.SetHighlight(m.searchView.focus.Seq, m.searchView.focus.Ranges)
	} else {
		m.output.ClearHighlight()
	}
	m.searchView.priorFocus = nil
	m.notifySession(ui.SearchStateChangedMsg(false))
}

// cancelSearch restores both the position and any committed highlight that
// existed when the navigator opened.
func (m *Model) cancelSearch() {
	m.searchView.positionPending = true
	snapshot := m.searchView.snapshot
	m.searchView.restore = &snapshot
	if m.searchView.priorFocus != nil {
		m.searchView.focus = m.searchView.priorFocus
		m.output.SetHighlight(m.searchView.focus.Seq, m.searchView.focus.Ranges)
	} else {
		m.searchView.focus = nil
		m.output.ClearHighlight()
	}
	m.searchView.priorFocus = nil
	m.notifySession(ui.SearchStateChangedMsg(false))
}

// clearCommittedSearchFocus retires the accepted marker before deliberate
// output window navigation. An active search still owns its preview marker.
func (m *Model) clearCommittedSearchFocus() {
	if m.input.SearchActive() || m.searchView.focus == nil {
		return
	}
	m.searchView.focus = nil
	m.output.ClearHighlight()
}

// searchPageSize bounds the matches materialized on either side of the
// active search anchor. Reaching a loaded edge scans another page, so a
// common query cannot make typing allocate matches for the full 100k-row
// buffer and the cap never makes older history unreachable.
const searchPageSize = 250

// searchMaxVisible is the maximum number of match rows shown at once.
const searchMaxVisible = 5

// searchScope anchors one search session. OriginSeq is
// the output window position from which a new query starts; ResumeSeq optionally
// identifies the previously committed result when reopening a preserved
// query.
type searchScope struct {
	OriginSeq uint64
	OriginSet bool
	ResumeSeq uint64
	ResumeSet bool
}

// search is the scrollback-search navigator: a query line plus a small
// chronological window of matching rows. It owns query, match paging, and
// selection state; Model owns the resulting output window position.
type search struct {
	scrollback *scrollback
	styles     styleSet
	query      string
	pristine   bool // reopened with a preserved query: first typed rune replaces it
	matches    []searchMatch
	selected   int // index into chronological matches
	scrollOff  int
	olderMore  bool
	newerMore  bool
	originSeq  uint64
	originSet  bool
	frozenTail uint64
	frozenSet  bool
	notice     string
}

// newSearch creates a search overlay over the retained scrollback.
func newSearch(scrollback *scrollback, styles styleSet) *search {
	return &search{scrollback: scrollback, styles: styles}
}

// Open (re)opens the overlay over a frozen scrollback snapshot. An empty
// query keeps the previous one; either way the first typed rune starts a
// fresh query.
func (s *search) Open(query string, scope searchScope) {
	preservingQuery := query == ""
	if query != "" {
		s.query = query
	}
	if s.scrollback.Count() > 0 {
		s.frozenTail = s.scrollback.Seq(s.scrollback.Count() - 1)
		s.frozenSet = true
	} else {
		s.frozenSet = false
	}
	if scope.OriginSet {
		s.originSeq = scope.OriginSeq
		s.originSet = true
	} else if s.frozenSet {
		s.originSeq = s.frozenTail
		s.originSet = true
	} else {
		s.originSet = false
	}
	s.pristine = true
	anchor, anchorSet := s.originSeq, s.originSet
	if preservingQuery && scope.ResumeSet {
		anchor, anchorSet = scope.ResumeSeq, true
	}
	s.rescan(anchor, anchorSet)
}

// Reopen updates an already-visible navigator without replacing its cancel
// snapshot or admitting rows appended after the session opened.
func (s *search) Reopen(query string) {
	preservingQuery := query == ""
	if query != "" {
		s.query = query
	}
	s.pristine = true
	anchor, anchorSet := s.originSeq, s.originSet
	if preservingQuery {
		if selected, ok := s.Selected(); ok {
			anchor, anchorSet = selected.Seq, true
		}
	}
	s.rescan(anchor, anchorSet)
}

// Query returns the current query.
func (s *search) Query() string {
	return s.query
}

// TypeRunes appends typed runes to the query, replacing a preserved
// query on the first edit after Open.
func (s *search) TypeRunes(rs []rune) {
	selected, selectedSet := s.Selected()
	if s.pristine {
		s.query = ""
		s.pristine = false
		selectedSet = false
	}
	s.query += string(rs)
	if selectedSet {
		s.rescan(selected.Seq, true)
	} else {
		s.rescan(s.originSeq, s.originSet)
	}
}

// Backspace deletes the last rune of the query.
func (s *search) Backspace() {
	selected, selectedSet := s.Selected()
	s.pristine = false
	if s.query == "" {
		return
	}
	_, sz := utf8.DecodeLastRuneInString(s.query)
	s.query = s.query[:len(s.query)-sz]
	if selectedSet {
		s.rescan(selected.Seq, true)
	} else {
		s.rescan(s.originSeq, s.originSet)
	}
}

func (s *search) rescan(anchor uint64, anchorSet bool) {
	s.matches = nil
	s.olderMore = false
	s.newerMore = false
	s.selected = 0
	s.scrollOff = 0
	s.notice = ""
	if s.query == "" || !anchorSet || !s.frozenSet {
		return
	}

	match := substringMatcher(s.query)
	older, olderMore := scanOlder(s.scrollback, match, anchor, searchPageSize)
	newer, newerMore := scanNewer(s.scrollback, match, anchor, s.frozenTail, searchPageSize)
	s.matches = append(older, newer...)
	s.olderMore = olderMore
	s.newerMore = newerMore

	// Prefer the exact anchor when it still matches. Otherwise start at the
	// closest older match, falling forward only when none exists.
	for i := range s.matches {
		if s.matches[i].Seq == anchor {
			s.selected = i
			s.adjustScroll()
			return
		}
	}
	if len(older) > 0 {
		s.selected = len(older) - 1
	}
	s.adjustScroll()
}

// SelectOlder moves toward earlier scrollback, loading another result page
// on demand. It stops rather than wrapping at the oldest match.
func (s *search) SelectOlder() {
	if len(s.matches) == 0 {
		return
	}
	s.notice = ""
	if s.selected > 0 {
		s.selected--
		s.adjustScroll()
		return
	}
	if !s.olderMore || s.matches[0].Seq == 0 {
		s.notice = "Oldest match"
		return
	}
	page, more := scanOlder(s.scrollback, substringMatcher(s.query), s.matches[0].Seq-1, searchPageSize)
	if len(page) == 0 {
		s.olderMore = false
		s.notice = "Oldest match"
		return
	}
	s.matches = append(page, s.matches...)
	s.selected = len(page) - 1
	s.olderMore = more
	s.adjustScroll()
}

// SelectNewer moves toward the live tail, loading another result page on
// demand. It stops rather than wrapping at the newest match.
func (s *search) SelectNewer() {
	if len(s.matches) == 0 {
		return
	}
	s.notice = ""
	if s.selected < len(s.matches)-1 {
		s.selected++
		s.adjustScroll()
		return
	}
	if !s.newerMore {
		s.notice = "Newest match"
		return
	}
	page, more := scanNewer(s.scrollback, substringMatcher(s.query), s.matches[len(s.matches)-1].Seq, s.frozenTail, searchPageSize)
	if len(page) == 0 {
		s.newerMore = false
		s.notice = "Newest match"
		return
	}
	s.matches = append(s.matches, page...)
	s.selected++
	s.newerMore = more
	s.adjustScroll()
}

func (s *search) adjustScroll() {
	visible := min(searchMaxVisible, len(s.matches))
	if visible == 0 {
		s.scrollOff = 0
		return
	}
	s.scrollOff = s.selected - visible/2
	if s.scrollOff < 0 {
		s.scrollOff = 0
	}
	if maxOffset := len(s.matches) - visible; s.scrollOff > maxOffset {
		s.scrollOff = maxOffset
	}
}

// Selected returns the currently selected match.
func (s *search) Selected() (searchMatch, bool) {
	if len(s.matches) == 0 || s.selected < 0 || s.selected >= len(s.matches) {
		return searchMatch{}, false
	}
	return s.matches[s.selected], true
}

// resultHeight measures matching rows only; Input owns query, help, and separators.
func (s *search) resultHeight() int {
	return max(1, min(len(s.matches), searchMaxVisible))
}

func (s *search) resultLines(width, limit int) []string {
	if limit <= 0 {
		return nil
	}
	if len(s.matches) == 0 {
		empty := "  " + "No matches"
		return []string{clipRow(s.styles.Muted.Render(empty), width)}
	}
	visible := min(limit, len(s.matches))
	start := s.scrollOff
	// scrollOff tracks the normal result window. A constrained layout can
	// offer fewer rows, so tighten that window around the current selection
	// instead of rendering a different match from the one being previewed.
	if s.selected < start {
		start = s.selected
	} else if s.selected >= start+visible {
		start = s.selected - visible + 1
	}
	start = max(0, min(start, len(s.matches)-visible))
	end := min(start+limit, len(s.matches))
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		lines = append(lines, s.renderMatch(s.matches[i], width, i == s.selected))
	}
	return lines
}

// queryLine renders "Search: query█        cur/total", count right-aligned.
func (s *search) queryLine(width int) string {
	count := "0/0"
	if len(s.matches) > 0 {
		if s.olderMore || s.newerMore {
			count = fmt.Sprintf("%d+ matches", len(s.matches))
		} else {
			count = fmt.Sprintf("%d/%d", s.selected+1, len(s.matches))
		}
	}

	label := "Search: "
	query := text.VisualizeTerminalControls(s.query, false)
	// Keep the insertion point visible before spending cells on decoration.
	if width <= len(label)+1 {
		label = ""
	}
	queryWidth := max(0, width-len(label)-1)
	query = ansi.TruncateLeft(query, max(0, ansi.StringWidth(query)-queryWidth), "")
	left := s.styles.Muted.Render(label) + query + "█"
	leftWidth := len(label) + ansi.StringWidth(query) + 1

	pad := width - leftWidth - len(count)
	if pad < 1 {
		pad = 1
	}
	return clipRow(left+strings.Repeat(" ", pad)+s.styles.Muted.Render(count), width)
}

func (s *search) footerLine(width int, cancel string) string {
	help := "↑ older  ↓ newer  Enter keep"
	if cancel != "" {
		help += "  " + cancel + " cancel"
	}
	if s.notice != "" {
		help = s.notice + "  ·  " + help
	}
	return clipRow(s.styles.Muted.Render(help), width)
}

// renderMatch renders one match row, highlighting every occurrence.
// Byte runs index into Stripped; render walks runes tracking their
// byte offsets, so multi-byte text cannot misalign the highlight. A
// first occurrence past the row's width scrolls the text left behind an
// ellipsis so the match stays visible.
func (s *search) renderMatch(m searchMatch, width int, selected bool) string {
	prefix := "  "
	if selected {
		prefix = "> "
	}

	var b strings.Builder
	from := matchWindowStart(m, width-len(prefix))
	if from > 0 {
		ellipsis := "…"
		if selected {
			b.WriteString(s.styles.OverlaySelected.Render(ellipsis))
		} else {
			b.WriteString(s.styles.OverlayNormal.Render(ellipsis))
		}
	}
	runIdx := 0
	for off, r := range m.Stripped {
		if off < from {
			continue
		}
		for runIdx < len(m.ByteRuns) && off >= m.ByteRuns[runIdx][1] {
			runIdx++
		}
		inMatch := runIdx < len(m.ByteRuns) &&
			off >= m.ByteRuns[runIdx][0] && off < m.ByteRuns[runIdx][1]

		ch := text.VisualizeTerminalControls(string(r), false)
		switch {
		case inMatch && selected:
			b.WriteString(s.styles.OverlayMatchSelected.Render(ch))
		case inMatch:
			b.WriteString(s.styles.OverlayMatch.Render(ch))
		case selected:
			b.WriteString(s.styles.OverlaySelected.Render(ch))
		default:
			b.WriteString(s.styles.OverlayNormal.Render(ch))
		}
	}

	var prefixStyled string
	if selected {
		prefixStyled = s.styles.OverlaySelected.Render(prefix)
	} else {
		prefixStyled = s.styles.OverlayNormal.Render(prefix)
	}
	return clipRow(prefixStyled+b.String(), max(1, width))
}

// matchWindowStart returns the byte offset in Stripped where the list row
// starts: 0 when the first occurrence fits in width cells, otherwise the
// rune boundary that puts the occurrence about a third of the way in.
func matchWindowStart(m searchMatch, width int) int {
	if len(m.ByteRuns) == 0 || width < 1 {
		return 0
	}
	first := m.ByteRuns[0]
	if ansi.StringWidth(m.Stripped[:first[1]]) <= width {
		return 0
	}
	lead := width / 3
	from := first[0]
	for from > 0 {
		_, size := utf8.DecodeLastRuneInString(m.Stripped[:from])
		if ansi.StringWidth(m.Stripped[from-size:first[0]]) > lead {
			break
		}
		from -= size
	}
	return from
}
