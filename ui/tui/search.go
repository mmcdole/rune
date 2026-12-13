package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
)

// searchPageSize bounds the matches materialized on either side of the
// active search anchor. Reaching a loaded edge scans another page, so a
// common query cannot make typing allocate matches for the full 100k-row
// buffer and the cap never makes older history unreachable.
const searchPageSize = 250

// searchMaxVisible is the maximum number of match rows shown at once.
const searchMaxVisible = 5

type searchViewState struct {
	snapshot   scrollPos
	focus      *searchMatch
	priorFocus *searchMatch
	// Navigation waits until Update has applied the final output window size.
	positionPending bool
	restore         bool
}

// search owns the query, paged matches and their preview in the output pane.
type search struct {
	output     *pane
	view       searchViewState
	query      string
	pristine   bool // reopened with a preserved query: first typed rune replaces it
	matches    []searchMatch
	selected   int // index into chronological matches
	scrollOff  int
	olderMore  bool
	newerMore  bool
	frozenTail uint64
	frozenSet  bool
	notice     string
}

func newSearch(output *pane) *search {
	return &search{output: output}
}

func (s *search) reset() {
	*s = search{output: s.output, query: s.query}
}

// Capture the position to restore on cancel and exclude incoming lines
// until the user closes search.
func (s *search) open(query string) {
	s.view.snapshot = s.output.saveScroll()
	s.view.priorFocus = s.view.focus
	buf := s.output.scrollback
	s.frozenSet = buf.len() > 0
	if s.frozenSet {
		s.frozenTail = buf.seq(buf.len() - 1)
	}
	s.reopen(query)
}

// An empty query resumes the current match. A new query starts at the
// original position, even when the user is already previewing a result.
func (s *search) reopen(query string) {
	anchor := s.view.snapshot.bottomSeq
	if query != "" {
		s.query = query
	} else if s.view.focus != nil {
		anchor = s.view.focus.seq
	}
	s.pristine = true
	s.rescan(anchor)
}

func (s *search) close(accepted bool) {
	// Reopening rescans from the saved focus. No result pages need to survive.
	s.matches = nil
	if !accepted {
		s.view.restore = true
		s.setFocus(s.view.priorFocus)
	}
	s.view.priorFocus = nil
	s.view.positionPending = true
}

func (s *search) preview() {
	match, ok := s.selectedMatch()
	s.view.positionPending = true
	s.view.restore = !ok
	if ok {
		s.setFocus(&match)
	} else {
		s.setFocus(nil)
	}
}

func (s *search) setFocus(focus *searchMatch) {
	s.view.focus = focus
	if focus == nil {
		s.output.clearHighlight()
	} else {
		s.output.setHighlight(focus.seq, focus.ranges)
	}
}

// Opening or closing search changes the available height. Wait for layout
// before centering the selected row or restoring the previous position.
func (s *search) applyPosition(recenter bool) {
	if !s.view.positionPending && !recenter {
		return
	}
	if s.view.restore {
		s.output.restoreScroll(s.view.snapshot)
	} else if focus := s.view.focus; focus != nil {
		s.output.centerOn(focus.seq, focus.col())
	}
	s.view.positionPending, s.view.restore = false, false
}

// typeText appends typed text to the query, replacing a preserved
// query on the first edit after open.
func (s *search) typeText(text string) {
	selected, selectedSet := s.selectedMatch()
	if s.pristine {
		s.query = ""
		s.pristine = false
		selectedSet = false
	}
	s.query += text
	s.rescanFrom(selected, selectedSet)
}

// backspace deletes the last rune of the query.
func (s *search) backspace() {
	selected, selectedSet := s.selectedMatch()
	s.pristine = false
	_, sz := utf8.DecodeLastRuneInString(s.query)
	s.query = s.query[:len(s.query)-sz]
	s.rescanFrom(selected, selectedSet)
}

// selectOlder moves toward earlier scrollback, loading another result page
// on demand. It stops rather than wrapping at the oldest match.
func (s *search) selectOlder() {
	defer s.preview()
	if len(s.matches) == 0 {
		return
	}
	s.notice = ""
	if s.selected > 0 {
		s.selected--
		s.adjustScroll()
		return
	}
	if !s.olderMore || s.matches[0].seq == 0 {
		s.notice = "Oldest match"
		return
	}
	page, more := scanOlder(s.output.scrollback, substringMatcher(s.query), s.matches[0].seq-1, searchPageSize)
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

// selectNewer moves toward the live tail, loading another result page on
// demand. It stops rather than wrapping at the newest match.
func (s *search) selectNewer() {
	defer s.preview()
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
	page, more := scanNewer(s.output.scrollback, substringMatcher(s.query), s.matches[len(s.matches)-1].seq, s.frozenTail, searchPageSize)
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

// selectedMatch returns the currently selected match.
func (s *search) selectedMatch() (searchMatch, bool) {
	if len(s.matches) == 0 || s.selected < 0 || s.selected >= len(s.matches) {
		return searchMatch{}, false
	}
	return s.matches[s.selected], true
}

// resultHeight measures matching rows only; inputField owns query, help, and separators.
func (s *search) resultHeight() int {
	return max(1, min(len(s.matches), searchMaxVisible))
}

func (s *search) resultRows(width, height int) []string {
	if height <= 0 {
		return nil
	}
	if len(s.matches) == 0 {
		return []string{clipRow(s.output.styles.muted.Render("  No matches"), width)}
	}
	visible := min(height, len(s.matches))
	// scrollOff tracks the normal result window. A constrained layout can
	// offer fewer rows, so tighten that window around the current selection
	// instead of rendering a different match from the one being previewed.
	start := visibleStart(s.scrollOff, s.selected, visible, len(s.matches))
	end := min(start+height, len(s.matches))
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		rows = append(rows, s.renderMatch(s.matches[i], width, i == s.selected))
	}
	return rows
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

	left, leftWidth := queryField(s.output.styles.muted, "Search: ", s.query, width)

	pad := max(1, width-leftWidth-len(count))
	return clipRow(left+strings.Repeat(" ", pad)+s.output.styles.muted.Render(count), width)
}

func (s *search) footerLine(width int, cancel string) string {
	help := "↑ older  ↓ newer  Enter keep"
	if cancel != "" {
		help += "  " + cancel + " cancel"
	}
	if s.notice != "" {
		help = s.notice + "  ·  " + help
	}
	return clipRow(s.output.styles.muted.Render(help), width)
}

// --- Helpers ---

// rescanFrom rescans around the previously selected match, or from the
// origin when there was none.
func (s *search) rescanFrom(selected searchMatch, ok bool) {
	if ok {
		s.rescan(selected.seq)
		return
	}
	s.rescan(s.view.snapshot.bottomSeq)
}

func (s *search) rescan(anchor uint64) {
	defer s.preview()
	s.matches = nil
	s.olderMore = false
	s.newerMore = false
	s.selected = 0
	s.scrollOff = 0
	s.notice = ""
	if s.query == "" || !s.frozenSet {
		return
	}

	match := substringMatcher(s.query)
	older, olderMore := scanOlder(s.output.scrollback, match, anchor, searchPageSize)
	newer, newerMore := scanNewer(s.output.scrollback, match, anchor, s.frozenTail, searchPageSize)
	s.matches = append(older, newer...)
	s.olderMore = olderMore
	s.newerMore = newerMore

	// Prefer the exact anchor when it still matches. Otherwise start at the
	// closest older match, falling forward only when none exists.
	for i := range s.matches {
		if s.matches[i].seq == anchor {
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

func (s *search) adjustScroll() {
	visible := min(searchMaxVisible, len(s.matches))
	if visible == 0 {
		s.scrollOff = 0
		return
	}
	s.scrollOff = max(0, min(s.selected-visible/2, len(s.matches)-visible))
}

// renderMatch renders one match row, highlighting every occurrence.
// byteRuns index into stripped; render walks runes tracking their
// byte offsets, so multi-byte text cannot misalign the highlight. A
// first occurrence past the row's width scrolls the text left behind an
// ellipsis so the match stays visible.
func (s *search) renderMatch(m searchMatch, width int, selected bool) string {
	prefix := "  "
	if selected {
		prefix = "> "
	}

	row := overlayRow{styles: s.output.styles, selected: selected}
	row.write(prefix, false)
	from := matchWindowStart(m, width-len(prefix))
	if from > 0 {
		row.write("…", false)
	}
	runIdx := 0
	for off, r := range m.stripped {
		if off < from {
			continue
		}
		for runIdx < len(m.byteRuns) && off >= m.byteRuns[runIdx][1] {
			runIdx++
		}
		inMatch := runIdx < len(m.byteRuns) &&
			off >= m.byteRuns[runIdx][0] && off < m.byteRuns[runIdx][1]
		row.write(text.VisualizeTerminalControls(string(r), false), inMatch)
	}
	return row.render(width)
}

// matchWindowStart returns the byte offset in stripped where the list row
// starts: 0 when the first occurrence fits in width cells, otherwise the
// rune boundary that puts the occurrence about a third of the way in.
func matchWindowStart(m searchMatch, width int) int {
	if len(m.byteRuns) == 0 || width < 1 {
		return 0
	}
	first := m.byteRuns[0]
	if ansi.StringWidth(m.stripped[:first[1]]) <= width {
		return 0
	}
	lead := width / 3
	from := first[0]
	for from > 0 {
		_, size := utf8.DecodeLastRuneInString(m.stripped[:from])
		if ansi.StringWidth(m.stripped[from-size:first[0]]) > lead {
			break
		}
		from -= size
	}
	return from
}
