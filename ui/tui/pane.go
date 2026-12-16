package tui

import (
	"fmt"
	"image"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/mmcdole/rune/ui"
)

// pane is a named, scrollable text buffer: scrollback, prompt, and scrolling.
// Its scrollback holds logical lines; the pane wraps the ones it shows at its
// current width, so a width change reflows history. The reserved output pane also
// carries the server prompt and search highlighting. Whether and where a pane
// appears on screen is placement state owned by the layout tree.
type pane struct {
	name          string
	scrollback    *scrollback
	revision      uint64 // changes to text or prompt that may affect measured height
	live          bool   // tailing the newest row; otherwise scrolled to the anchor
	anchorSeq     uint64 // line holding the bottom visible row while scrolled
	anchorCol     int    // column where that row starts within its line
	height        int
	scrollTail    ui.ScrollTail
	historyHeight int // available rows when scrolled, after sizing
	width         int
	newLines      int
	cacheValid    bool
	cachedView    string
	prompt        string
	styles        styleSet
	align         ui.PaneAlign
	hasPlacement  bool

	rowMemo   []rowMemo              // wrapped row counts, indexed by seq modulo capacity
	wrapCache map[uint64]wrappedLine // multi-row lines recently drawn at this width
	highlight *lineHighlight         // active search-match highlight, if any
}

// lineHighlight marks visible column ranges of one line by sequence number
// so appends and ring eviction cannot smear it onto a different line.
type lineHighlight struct {
	seq    uint64
	ranges []colRange
	style  uv.Style
}

// rowMemo caches how many rows one line wraps to at one width.
type rowMemo struct {
	seq         uint64
	width, rows int32
}

// wrappedLine is a line split into styled rows, with the line columns
// each row covers.
type wrappedLine struct {
	rows  []string
	spans []colRange
}

// rowPos addresses one wrapped row: a scrollback line index and the row
// within that line at the current width. It is never stored across
// width changes; anchorSeq/anchorCol are.
type rowPos struct {
	line, row int
}

func (r rowPos) before(other rowPos) bool {
	return r.line < other.line || (r.line == other.line && r.row < other.row)
}

// scrollPos is a sequence-anchored snapshot of a pane's window position.
// It names the bottom visible row by line and starting column, which
// survive both appends and rewrapping at a new width.
type scrollPos struct {
	bottomSeq uint64 // sequence of the line holding the bottom visible row
	bottomCol int    // column where that row starts within its line
	live      bool
	newLines  int
	appended  uint64 // scrollback append counter at save time
}

// newPane creates a pane retaining at most capacity logical lines.
func newPane(name string, capacity int, styles styleSet) *pane {
	sb := newScrollback(capacity)
	return &pane{
		name:       name,
		scrollback: sb,
		live:       true,
		width:      80,
		styles:     styles,
		align:      defaultPaneAlign(name),
		rowMemo:    make([]rowMemo, len(sb.lines)),
		wrapCache:  map[uint64]wrappedLine{},
	}
}

func defaultPaneAlign(name string) ui.PaneAlign {
	if name == ui.OutputPaneName {
		return ui.PaneAlignBottom
	}
	return ui.PaneAlignTop
}

func (p *pane) setAlign(align ui.PaneAlign) {
	if align == "" {
		align = defaultPaneAlign(p.name)
	}
	if p.align == align {
		return
	}
	p.align = align
	p.cacheValid = false
}

// title is the pane's default header: its name plus a scroll indicator while
// scrolled. The output pane has no default header.
func (p *pane) title() string {
	switch {
	case p.name == ui.OutputPaneName:
		return ""
	case p.live:
		return p.name
	case p.newLines > 0:
		return fmt.Sprintf("%s · scroll +%d", p.name, p.newLines)
	default:
		return p.name + " · scroll"
	}
}

// minimumSize keeps one row of server output under layout pressure; other
// panes may collapse.
func (p *pane) minimumSize() image.Point {
	if p.name == ui.OutputPaneName {
		return image.Pt(0, 1)
	}
	return image.Point{}
}

// measureHeight counts wrapped rows at width only until the layout's height budget is met.
func (p *pane) measureHeight(width, limit int) int {
	rows := 0
	if p.prompt != "" {
		rows++
	}
	// Every logical line occupies at least one row, even when empty.
	if p.scrollback.len()+rows >= limit {
		return limit
	}
	for i := p.scrollback.len() - 1; i >= 0 && rows < limit; i-- {
		rows += rowCount(p.scrollback.at(i), width)
	}
	return min(rows, limit)
}

// setSize applies window dimensions and clamps the scroll position.
func (p *pane) setSize(width, height int) {
	p.hasPlacement = true
	p.resize(width, height)
}

// setFallbackSize supplies initial geometry until the pane has a real placement.
// Hiding a previously placed pane retains its last placement geometry.
func (p *pane) setFallbackSize(width, height int) {
	if !p.hasPlacement && width > 0 {
		p.resize(width, max(1, height))
	}
}

// view renders and caches the current scrollback window without changing scroll state.
func (p *pane) view() string {
	if p.cacheValid {
		return p.cachedView
	}

	if p.height <= 0 {
		p.cachedView = ""
		p.cacheValid = true
		return p.cachedView
	}

	bottom := p.resolve()
	rows := make([]string, p.height)
	if !p.live && p.historyHeight < p.height {
		p.fillRows(rows[:p.historyHeight], bottom)
		rows[p.historyHeight] = p.liveDivider()
		p.fillLive(rows[p.historyHeight+1:], p.newest())
	} else if p.live {
		p.fillLive(rows, bottom)
	} else {
		p.fillRows(rows, bottom)
	}

	var b strings.Builder
	b.Grow(p.height * (p.width + 1))
	for i, row := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(clipRow(row, p.width))
	}
	p.cachedView = b.String()
	p.cacheValid = true
	return p.cachedView
}

// liveDivider leaves at least two rule cells on either side of the label.
func (p *pane) liveDivider() string {
	rule := p.styles.paneBorder.Render
	const prefixWidth = 10 // "── ● LIVE "
	if p.width < prefixWidth+2 {
		return rule(strings.Repeat("─", p.width))
	}
	label := p.styles.liveDot.Render("●") + " " + p.styles.muted.Render("LIVE")
	return rule("──") + " " + label + " " + rule(strings.Repeat("─", p.width-prefixWidth))
}

func (p *pane) fillLive(rows []string, bottom rowPos) {
	if p.prompt != "" {
		rows[len(rows)-1] = p.prompt
		rows = rows[:len(rows)-1]
	}
	p.fillRows(rows, bottom)
}

func (p *pane) fillRows(rows []string, bottom rowPos) {
	// Fill upward from the bottom row. Bottom-aligned panes (default for output)
	// leave blank padding at the top when content is shorter than the window;
	// top-aligned panes (default for user panes) shift rows up so content starts
	// at row 0.
	if p.scrollback.len() > 0 {
		y := len(rows) - 1
		var single [1]string
		for line := bottom.line; line >= 0 && y >= 0; line-- {
			lineRows := p.lineRows(line, &single)
			last := len(lineRows) - 1
			if line == bottom.line {
				last = bottom.row
			}
			take := min(last+1, y+1)
			copy(rows[y+1-take:y+1], lineRows[last+1-take:last+1])
			y -= take
		}
		if start := y + 1; start > 0 && p.align != ui.PaneAlignBottom {
			used := copy(rows, rows[start:])
			clear(rows[used:])
		}
	}
}

// write appends logical lines. Wrapping happens at render time.
func (p *pane) write(text string) {
	if !strings.ContainsAny(text, "\r\n\t") {
		p.scrollback.append(text)
		p.onNewLines(1)
		return
	}
	lines := splitLines(text)
	for _, line := range lines {
		p.scrollback.append(expandTabs(line))
	}
	p.onNewLines(len(lines))
}

// setPrompt replaces the prompt overlay.
func (p *pane) setPrompt(text string) bool {
	text = expandTabs(text)
	if p.prompt == text {
		return false
	}
	p.prompt = text
	p.revision++
	p.cacheValid = false
	return true
}

func (p *pane) commitPrompt(text string) bool {
	changed := text != "" || p.prompt != ""
	if text != "" {
		p.write(text)
	}
	p.setPrompt("")
	return changed
}

// clear empties scrollback and resets scrolling and highlighting.
// The live prompt remains visible.
func (p *pane) clear() {
	p.scrollback.clear()
	p.revision++
	clear(p.wrapCache)
	p.live = true
	p.newLines = 0
	p.highlight = nil
	p.cacheValid = false
}

// setHighlight marks visible column ranges of the line with the given
// sequence number to render restyled (search-match highlighting).
func (p *pane) setHighlight(seq uint64, ranges []colRange) {
	if p.highlight != nil {
		delete(p.wrapCache, p.highlight.seq)
	}
	delete(p.wrapCache, seq)
	style := styledCell(p.styles.overlayMatch.Render("x")).Style
	p.highlight = &lineHighlight{seq: seq, ranges: ranges, style: style}
	p.cacheValid = false
}

// clearHighlight removes the search-match highlight.
func (p *pane) clearHighlight() {
	if p.highlight != nil {
		delete(p.wrapCache, p.highlight.seq)
		p.highlight = nil
		p.cacheValid = false
	}
}

// pageUp scrolls up one page.
func (p *pane) pageUp() {
	p.scrollUp(max(1, p.historyHeight-1))
}

// pageDown scrolls down one page.
func (p *pane) pageDown() {
	p.scrollDown(max(1, p.historyHeight-1))
}

// scrollUp scrolls up by the given rows (toward older content).
func (p *pane) scrollUp(rows int) {
	if rows <= 0 || p.scrollback.len() == 0 {
		return
	}
	var pos rowPos
	if p.live {
		pos = p.liveBoundary()
	} else {
		pos = p.resolve()
	}
	p.setAnchor(p.up(pos, rows))
}

// scrollDown scrolls down by the given rows (toward newer content).
func (p *pane) scrollDown(rows int) {
	if rows <= 0 || p.live {
		return
	}
	pos := p.resolve()
	p.setAnchor(p.down(pos, rows))
}

// scrollToTop scrolls to the oldest line.
func (p *pane) scrollToTop() {
	if p.scrollback.len() == 0 {
		return
	}
	p.setAnchor(rowPos{})
}

// scrollToBottom returns to live mode.
func (p *pane) scrollToBottom() {
	p.live = true
	p.newLines = 0
	p.cacheValid = false
}

// centerOn scrolls so the row holding column col of the line with the
// given sequence number sits vertically centered (as close as clamping
// allows). An evicted line pins to the oldest surviving window.
func (p *pane) centerOn(seq uint64, col int) {
	if p.scrollback.len() == 0 {
		return
	}
	p.setAnchor(p.down(p.locate(seq, col), (p.historyHeight+1)/2-1))
}

// saveScroll captures the current position for a later restoreScroll.
func (p *pane) saveScroll() scrollPos {
	pos := scrollPos{live: p.live, newLines: p.newLines, appended: p.scrollback.appended}
	if p.scrollback.len() > 0 {
		bottom := p.resolve()
		pos.bottomSeq = p.scrollback.seq(bottom.line)
		pos.bottomCol = p.colOf(bottom)
	}
	return pos
}

// restoreScroll returns to a saved position: the same text, not the
// same distance from live. A live snapshot returns to live (tailing is
// itself a position); a scrolled snapshot re-anchors on the saved
// bottom row, counting lines that arrived meanwhile into newLines,
// and pins to the oldest surviving window if the line was evicted.
func (p *pane) restoreScroll(pos scrollPos) {
	if pos.live || p.scrollback.len() == 0 {
		p.scrollToBottom()
		return
	}
	p.setAnchor(p.locate(pos.bottomSeq, pos.bottomCol))
	if !p.live {
		p.newLines = pos.newLines + int(p.scrollback.appended-pos.appended)
	}
}

// scrollTailRows resolves the preference inside the assigned pane. If
// the minimum cannot fit alongside history, use ordinary scrolling.
func scrollTailRows(tail ui.ScrollTail, height int) int {
	const minHistory, divider = 5, 1
	available := height - minHistory - divider
	minimum := max(1, tail.MinSize)
	if tail.Size.Kind == ui.LayoutSizeDefault || available < minimum {
		return 0
	}
	rows := tail.Size.Value
	if tail.Size.Kind == ui.LayoutSizePercent {
		rows = roundedPercent(height, rows)
	}
	return min(available, clampTrack(rows, axisTrack{min: minimum, max: tail.MaxSize}))
}

// resize keeps the same text at the bottom of a scrolled window: the
// anchor names a line and column, which survive rewrapping.
func (p *pane) resize(width, height int) {
	history := height
	if rows := scrollTailRows(p.scrollTail, height); rows > 0 {
		history -= 1 + rows
	}
	if width != p.width || height != p.height || history != p.historyHeight {
		p.historyHeight = history
		if width != p.width {
			clear(p.wrapCache)
		}
		p.width = width
		p.height = height
		if !p.live {
			p.setAnchor(p.locate(p.anchorSeq, p.anchorCol))
		}
		p.cacheValid = false
	}
}

// onNewLines is called when lines are appended to the scrollback. A
// scrolled window stays anchored to its line.
func (p *pane) onNewLines(count int) {
	p.revision++
	if !p.live {
		p.newLines += count
		// Only a ring no larger than the pane can lose enough wrapped
		// rows on eviction for the entire buffer to fit again.
		if len(p.scrollback.lines) <= p.height && p.scrollback.len() == len(p.scrollback.lines) {
			p.setAnchor(p.locate(p.anchorSeq, p.anchorCol))
		}
	}
	p.cacheValid = false
}

// --- Wrapping and highlight cache ---

// lineRows returns the rendered rows of line index i at the current width,
// wrapping at most once on first draw and reusing single for one-row lines.
func (p *pane) lineRows(i int, single *[1]string) []string {
	if p.rows(i) == 1 {
		return p.singleRow(p.scrollback.at(i), p.scrollback.seq(i), single)
	}
	return p.wrapped(i).rows
}

func (p *pane) singleRow(raw string, seq uint64, single *[1]string) []string {
	if p.highlight != nil && seq == p.highlight.seq {
		raw = highlightRanges(raw, 0, p.highlight.ranges, p.highlight.style)
	}
	single[0] = raw
	return single[:]
}

// rows returns how many rows line index i wraps to at the current width.
func (p *pane) rows(i int) int {
	line := p.scrollback.at(i)
	if p.width < 1 || len(line) <= p.width {
		return 1
	}
	seq := p.scrollback.seq(i)
	memo := &p.rowMemo[seq%uint64(len(p.rowMemo))]
	if memo.rows > 0 && memo.seq == seq && int(memo.width) == p.width {
		return int(memo.rows)
	}
	if fits(line, p.width) {
		p.memoizeRows(seq, 1)
		return 1
	}
	return len(p.wrapped(i).rows)
}

// wrapped splits line index i into rows at the current width. Lines are
// cached while they stay on screen, so redrawing a very long line does
// not rewrap it every frame. Column spans are computed lazily by spans().
func (p *pane) wrapped(i int) wrappedLine {
	seq := p.scrollback.seq(i)
	if w, ok := p.wrapCache[seq]; ok {
		return w
	}
	if len(p.wrapCache) > 4*max(1, p.height) {
		clear(p.wrapCache)
	}
	line := p.scrollback.at(i)
	w := wrappedLine{rows: wrapLine(line, p.width)}
	if h := p.highlight; h != nil && h.seq == seq {
		// Wrap before styling. Escape sequences inside a run of spaces
		// can change which spaces the word wrapper drops at a line break.
		w.spans = wrapSpans(line, w.rows)
		ranges := h.ranges
		for j, span := range w.spans {
			for len(ranges) > 0 && ranges[0].end <= span.start {
				ranges = ranges[1:]
			}
			if len(ranges) > 0 && ranges[0].start < span.end {
				w.rows[j] = highlightRanges(w.rows[j], span.start, ranges, h.style)
			}
		}
	}
	p.memoizeRows(seq, len(w.rows))
	p.wrapCache[seq] = w
	return w
}

func (p *pane) memoizeRows(seq uint64, count int) {
	p.rowMemo[seq%uint64(len(p.rowMemo))] = rowMemo{
		seq:   seq,
		width: int32(p.width),
		rows:  int32(count),
	}
}

// spans returns the line columns each wrapped row of line index i covers,
// computing and caching them on demand for anchor and scroll calculations.
func (p *pane) spans(i int) []colRange {
	w := p.wrapped(i)
	if w.spans == nil {
		w.spans = wrapSpans(p.scrollback.at(i), w.rows)
		p.wrapCache[p.scrollback.seq(i)] = w
	}
	return w.spans
}

// rowAt returns the row of line index i that contains column col.
func (p *pane) rowAt(i, col int) int {
	if col <= 0 || p.rows(i) == 1 {
		return 0
	}
	row := 0
	for k, span := range p.spans(i) {
		if span.start <= col {
			row = k
		}
	}
	return row
}

// colOf returns the line column where row pos starts.
func (p *pane) colOf(pos rowPos) int {
	if pos.row == 0 {
		return 0
	}
	return p.spans(pos.line)[pos.row].start
}

// --- Scroll resolution ---

// resolve pins an evicted anchor to the oldest full window. Only
// navigation checks the live boundary: a transient prompt disappearing
// must not release the anchor while we are reading history.
func (p *pane) resolve() rowPos {
	if p.scrollback.len() == 0 {
		return rowPos{}
	}
	if p.live {
		return p.newest()
	}
	return p.clampOldest(p.locate(p.anchorSeq, p.anchorCol))
}

func (p *pane) clampOldest(pos rowPos) rowPos {
	if top := p.down(rowPos{}, p.historyHeight-1); pos.before(top) {
		return top
	}
	return pos
}

// setAnchor makes pos the bottom history row or resumes live output.
func (p *pane) setAnchor(pos rowPos) {
	if p.scrollback.len() == 0 {
		p.scrollToBottom()
		return
	}
	pos = p.clampOldest(pos)
	if !pos.before(p.liveBoundary()) {
		p.scrollToBottom()
		return
	}
	p.live = false
	p.anchorSeq = p.scrollback.seq(pos.line)
	p.anchorCol = p.colOf(pos)
	p.cacheValid = false
}

// liveBoundary is the history bottom that would put the same text at
// the top as the live view. Moving up one row then reveals one older row.
func (p *pane) liveBoundary() rowPos {
	reserve := p.height - p.historyHeight
	if reserve > 0 && p.prompt != "" {
		reserve--
	}
	return p.up(p.newest(), reserve)
}

// locate finds the row holding column col of the line with sequence seq,
// or the oldest row when that line has been evicted.
func (p *pane) locate(seq uint64, col int) rowPos {
	if idx, ok := p.scrollback.indexOf(seq); ok {
		return rowPos{idx, p.rowAt(idx, col)}
	}
	return rowPos{}
}

// newest is the last row of the newest line.
func (p *pane) newest() rowPos {
	n := p.scrollback.len() - 1
	return rowPos{n, p.rows(n) - 1}
}

// up moves pos toward older rows by n, stopping at the oldest row.
func (p *pane) up(pos rowPos, n int) rowPos {
	for n > 0 {
		if pos.row >= n {
			pos.row -= n
			break
		}
		n -= pos.row
		pos.row = 0
		if pos.line == 0 {
			break
		}
		pos.line--
		pos.row = p.rows(pos.line) - 1
		n--
	}
	return pos
}

// down moves pos toward newer rows by n, stopping at the newest row.
func (p *pane) down(pos rowPos, n int) rowPos {
	last := p.scrollback.len() - 1
	for n > 0 {
		rest := p.rows(pos.line) - 1 - pos.row
		if rest >= n {
			pos.row += n
			break
		}
		pos.row += rest
		n -= rest
		if pos.line == last {
			break
		}
		pos.line++
		pos.row = 0
		n--
	}
	return pos
}
