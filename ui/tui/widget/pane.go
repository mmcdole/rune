package widget

import (
	"fmt"
	"image"
	"strings"

	"github.com/mmcdole/rune/ui"

	"github.com/mmcdole/rune/ui/tui/style"
	"github.com/mmcdole/rune/ui/tui/util"
)

// ScrollMode indicates whether a pane is live or scrolled back.
type ScrollMode int

const (
	ModeLive ScrollMode = iota
	ModeScrolled
)

// Pane is a named, scrollable text buffer: scrollback, prompt, and scrolling.
// Scrollback holds logical lines; Pane wraps the ones it shows at its current
// width, so a width change reflows history. The reserved output pane also
// carries the server prompt and search highlighting. Whether and where a pane
// appears on screen is placement state owned by the layout tree.
type Pane struct {
	name         string
	scrollback   *Scrollback
	live         bool   // tailing the newest row; otherwise scrolled to the anchor
	anchorSeq    uint64 // line holding the bottom visible row while scrolled
	anchorCol    int    // column where that row starts within its line
	height       int
	width        int
	newLines     int
	cacheValid   bool
	cachedView   string
	prompt       string
	styles       style.Styles
	hasPlacement bool

	rowMemo   []rowMemo              // wrapped row counts, indexed by seq modulo capacity
	wrapCache map[uint64]wrappedLine // multi-row lines recently drawn at this width

	// Search-match highlight, anchored by sequence number so appends
	// and ring eviction cannot smear it onto a different line.
	hlSet    bool
	hlSeq    uint64
	hlRanges []util.ColRange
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
	spans []util.ColRange
}

// cursor addresses one wrapped row: a scrollback line index and the row
// within that line at the current width. It is never stored across
// width changes; anchorSeq/anchorCol are.
type cursor struct {
	line, row int
}

func (c cursor) before(d cursor) bool {
	return c.line < d.line || (c.line == d.line && c.row < d.row)
}

// NewPane creates a pane retaining at most capacity logical lines.
func NewPane(name string, capacity int, styles style.Styles) *Pane {
	sb := NewScrollback(capacity)
	return &Pane{
		name:       name,
		scrollback: sb,
		live:       true,
		width:      80,
		styles:     styles,
		rowMemo:    make([]rowMemo, sb.capacity),
		wrapCache:  map[uint64]wrappedLine{},
	}
}

func (p *Pane) Scrollback() *Scrollback { return p.scrollback }
func (p *Pane) Width() int              { return p.width }
func (p *Pane) Prompt() string          { return p.prompt }

// Title is the pane's default header: its name plus a scroll indicator while
// scrolled. The output pane has no default header.
func (p *Pane) Title() string {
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

// MinimumSize keeps one row of server output under layout pressure; other
// panes may collapse.
func (p *Pane) MinimumSize() image.Point {
	if p.name == ui.OutputPaneName {
		return image.Pt(0, 1)
	}
	return image.Point{}
}

// MeasureHeight counts wrapped rows at width only until the layout's height budget is met.
func (p *Pane) MeasureHeight(width, limit int) int {
	rows := 0
	if p.prompt != "" {
		rows++
	}
	for i := p.scrollback.Count() - 1; i >= 0 && rows < limit; i-- {
		rows += util.RowCount(p.scrollback.At(i), width)
	}
	return min(rows, limit)
}

// Write appends logical lines. Wrapping happens at render time.
func (p *Pane) Write(text string) {
	if !strings.ContainsAny(text, "\r\n\t") {
		p.scrollback.Append(text)
		p.onNewLines(1)
		return
	}
	lines := util.SplitLines(text)
	for _, line := range lines {
		p.scrollback.Append(util.ExpandTabs(line))
	}
	p.onNewLines(len(lines))
}

func (p *Pane) CommitPrompt(text string) bool {
	changed := text != "" || p.prompt != ""
	if text != "" {
		p.Write(text)
	}
	p.SetPrompt("")
	return changed
}

// SetFallbackSize supplies initial geometry until the pane has a real placement.
// Hiding a previously placed pane retains its last placement geometry.
func (p *Pane) SetFallbackSize(width, height int) {
	if !p.hasPlacement && width > 0 {
		p.resize(width, max(1, height))
	}
}

// View renders and caches the current scrollback window without changing scroll state.
func (p *Pane) View() string {
	if p.cacheValid {
		return p.cachedView
	}

	if p.height <= 0 {
		p.cachedView = ""
		p.cacheValid = true
		return p.cachedView
	}

	bottom, live := p.resolve()
	hasPrompt := live && p.prompt != ""
	contentHeight := p.height
	if hasPrompt {
		contentHeight--
	}

	// Fill upward from the bottom row; rows left empty pad the top.
	rows := make([]string, contentHeight)
	y := contentHeight - 1
	for line := bottom.line; line >= 0 && y >= 0; line-- {
		last := bottom.row
		if line != bottom.line {
			last = p.rows(line) - 1
		}
		take := min(last+1, y+1)
		p.renderRows(line, last+1-take, rows[y+1-take:y+1])
		y -= take
	}

	var b strings.Builder
	b.Grow(p.height * (p.width + 1))
	for i, row := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(util.ClipRow(row, p.width))
	}
	if hasPrompt {
		if contentHeight > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(util.ClipRow(p.prompt, p.width))
	}
	p.cachedView = b.String()
	p.cacheValid = true
	return p.cachedView
}

// renderRows fills dst with the wrapped rows of line index i starting at row first.
func (p *Pane) renderRows(i, first int, dst []string) {
	if p.rows(i) > 1 {
		copy(dst, p.wrapped(i).rows[first:])
		return
	}
	line := p.scrollback.At(i)
	if p.hlSet && p.scrollback.Seq(i) == p.hlSeq {
		line = p.highlight(line)
	}
	dst[0] = line
}

func (p *Pane) highlight(line string) string {
	return util.HighlightRanges(line, p.hlRanges, func(s string) string { return p.styles.OverlayMatch.Render(s) })
}

// rows returns how many rows line index i wraps to at the current width.
func (p *Pane) rows(i int) int {
	line := p.scrollback.At(i)
	if p.width < 1 || len(line) <= p.width {
		return 1
	}
	seq := p.scrollback.Seq(i)
	memo := &p.rowMemo[seq%uint64(len(p.rowMemo))]
	if memo.rows == 0 || memo.seq != seq || int(memo.width) != p.width {
		*memo = rowMemo{seq: seq, width: int32(p.width), rows: int32(util.RowCount(line, p.width))}
	}
	return int(memo.rows)
}

// wrapped splits line index i into rows at the current width. Lines are
// cached while they stay on screen, so redrawing a very long line does
// not rewrap it every frame.
func (p *Pane) wrapped(i int) wrappedLine {
	seq := p.scrollback.Seq(i)
	if w, ok := p.wrapCache[seq]; ok {
		return w
	}
	if len(p.wrapCache) > 4*max(1, p.height) {
		clear(p.wrapCache)
	}
	line := p.scrollback.At(i)
	if p.hlSet && seq == p.hlSeq {
		// Highlighting preserves visible text, so wrap points do not move.
		line = p.highlight(line)
	}
	rows := util.WrapLine(line, p.width)
	w := wrappedLine{rows: rows, spans: util.WrapSpans(line, rows)}
	p.wrapCache[seq] = w
	return w
}

// rowAt returns the row of line index i that contains column col.
func (p *Pane) rowAt(i, col int) int {
	if col <= 0 || p.rows(i) == 1 {
		return 0
	}
	row := 0
	for k, span := range p.wrapped(i).spans {
		if span.Start <= col {
			row = k
		}
	}
	return row
}

// colOf returns the line column where row c starts.
func (p *Pane) colOf(c cursor) int {
	if c.row == 0 {
		return 0
	}
	return p.wrapped(c.line).spans[c.row].Start
}

// newest is the last row of the newest line.
func (p *Pane) newest() cursor {
	n := p.scrollback.Count() - 1
	return cursor{n, p.rows(n) - 1}
}

// up moves c toward older rows by n, stopping at the oldest row.
func (p *Pane) up(c cursor, n int) cursor {
	for n > 0 {
		if c.row >= n {
			c.row -= n
			break
		}
		n -= c.row
		c.row = 0
		if c.line == 0 {
			break
		}
		c.line--
		c.row = p.rows(c.line) - 1
		n--
	}
	return c
}

// down moves c toward newer rows by n, stopping at the newest row.
func (p *Pane) down(c cursor, n int) cursor {
	last := p.scrollback.Count() - 1
	for n > 0 {
		rest := p.rows(c.line) - 1 - c.row
		if rest >= n {
			c.row += n
			break
		}
		c.row += rest
		n -= rest
		if c.line == last {
			break
		}
		c.line++
		c.row = 0
		n--
	}
	return c
}

// clamp keeps a scrolled bottom row low enough that the window stays
// full, and reports live once it reaches the newest row.
func (p *Pane) clamp(c cursor) (cursor, bool) {
	if p.scrollback.Count() == 0 {
		return cursor{}, true
	}
	if top := p.down(cursor{}, p.height-1); c.before(top) {
		c = top
	}
	newest := p.newest()
	if !c.before(newest) {
		return newest, true
	}
	return c, false
}

// resolve maps the stored anchor onto the current width. An evicted
// anchor pins to the oldest full window.
func (p *Pane) resolve() (cursor, bool) {
	if p.scrollback.Count() == 0 {
		return cursor{}, true
	}
	if p.live {
		return p.newest(), true
	}
	return p.clamp(p.locate(p.anchorSeq, p.anchorCol))
}

// locate finds the row holding column col of the line with sequence seq,
// or the oldest row when that line has been evicted.
func (p *Pane) locate(seq uint64, col int) cursor {
	if idx, ok := p.scrollback.IndexOf(seq); ok {
		return cursor{idx, p.rowAt(idx, col)}
	}
	return cursor{}
}

// setCursor makes c the bottom visible row, or returns to live at the newest row.
func (p *Pane) setCursor(c cursor) {
	c, live := p.clamp(c)
	p.live = live
	if live {
		p.newLines = 0
	} else {
		p.anchorSeq = p.scrollback.Seq(c.line)
		p.anchorCol = p.colOf(c)
	}
	p.cacheValid = false
}

// SetSize applies window dimensions and clamps the scroll position.
func (p *Pane) SetSize(width, height int) {
	p.hasPlacement = true
	p.resize(width, height)
}

// resize keeps the same text at the bottom of a scrolled window: the
// anchor names a line and column, which survive rewrapping.
func (p *Pane) resize(width, height int) {
	if width != p.width || height != p.height {
		if width != p.width {
			clear(p.wrapCache)
		}
		p.width = width
		p.height = height
		if !p.live {
			p.setCursor(p.locate(p.anchorSeq, p.anchorCol))
		}
		p.cacheValid = false
	}
}

// onNewLines is called when lines are appended to the scrollback. A
// scrolled window stays anchored to its line.
func (p *Pane) onNewLines(count int) {
	if !p.live {
		p.newLines += count
	}
	p.cacheValid = false
}

// SetPrompt replaces the prompt overlay.
func (p *Pane) SetPrompt(text string) bool {
	text = util.ExpandTabs(text)
	if p.prompt == text {
		return false
	}
	p.prompt = text
	p.cacheValid = false
	return true
}

// PageUp scrolls up one page.
func (p *Pane) PageUp() {
	if rows := p.height - 1; rows > 0 {
		p.ScrollUp(rows)
	}
}

// PageDown scrolls down one page.
func (p *Pane) PageDown() {
	if rows := p.height - 1; rows > 0 {
		p.ScrollDown(rows)
	}
}

// ScrollUp scrolls up by the given rows (toward older content).
func (p *Pane) ScrollUp(rows int) {
	if rows <= 0 || p.scrollback.Count() == 0 {
		return
	}
	c, _ := p.resolve()
	p.setCursor(p.up(c, rows))
}

// ScrollDown scrolls down by the given rows (toward newer content).
func (p *Pane) ScrollDown(rows int) {
	if rows <= 0 || p.live {
		return
	}
	c, _ := p.resolve()
	p.setCursor(p.down(c, rows))
}

// ScrollToBottom returns to live mode.
func (p *Pane) ScrollToBottom() {
	p.live = true
	p.newLines = 0
	p.cacheValid = false
}

// ScrollToTop scrolls to the oldest line.
func (p *Pane) ScrollToTop() {
	if p.scrollback.Count() == 0 {
		return
	}
	p.setCursor(cursor{})
}

// CenterOn scrolls so the row holding column col of the line with the
// given sequence number sits vertically centered (as close as clamping
// allows). An evicted line pins to the oldest surviving window.
func (p *Pane) CenterOn(seq uint64, col int) {
	if p.scrollback.Count() == 0 {
		return
	}
	p.setCursor(p.down(p.locate(seq, col), (p.height+1)/2-1))
}

// SetHighlight marks visible column ranges of the line with the given
// sequence number to render restyled (search-match highlighting).
func (p *Pane) SetHighlight(seq uint64, ranges []util.ColRange) {
	p.hlSet = true
	p.hlSeq = seq
	p.hlRanges = ranges
	clear(p.wrapCache)
	p.cacheValid = false
}

// ClearHighlight removes the search-match highlight.
func (p *Pane) ClearHighlight() {
	if p.hlSet {
		p.hlSet = false
		p.hlRanges = nil
		clear(p.wrapCache)
		p.cacheValid = false
	}
}

// Clear empties scrollback and resets scrolling and highlighting.
// The live prompt remains visible.
func (p *Pane) Clear() {
	p.scrollback.Clear()
	clear(p.wrapCache)
	p.live = true
	p.newLines = 0
	p.hlSet = false
	p.hlRanges = nil
	p.cacheValid = false
}

// ScrollPos is a sequence-anchored snapshot of a pane's window position.
// It names the bottom visible row by line and starting column, which
// survive both appends and rewrapping at a new width.
type ScrollPos struct {
	BottomSeq uint64 // sequence of the line holding the bottom visible row
	BottomCol int    // column where that row starts within its line
	Mode      ScrollMode
	NewLines  int
	Appended  uint64 // scrollback append counter at save time
}

// SaveScroll captures the current position for a later RestoreScroll.
func (p *Pane) SaveScroll() ScrollPos {
	pos := ScrollPos{Mode: p.Mode(), NewLines: p.newLines, Appended: p.scrollback.appended}
	if p.scrollback.Count() > 0 {
		c, _ := p.resolve()
		pos.BottomSeq = p.scrollback.Seq(c.line)
		pos.BottomCol = p.colOf(c)
	}
	return pos
}

// RestoreScroll returns to a saved position: the same text, not the
// same distance from live. A live snapshot returns to live (tailing is
// itself a position); a scrolled snapshot re-anchors on the saved
// bottom row, counting lines that arrived meanwhile into NewLineCount,
// and pins to the oldest surviving window if the line was evicted.
func (p *Pane) RestoreScroll(pos ScrollPos) {
	if pos.Mode == ModeLive || p.scrollback.Count() == 0 {
		p.ScrollToBottom()
		return
	}
	p.setCursor(p.locate(pos.BottomSeq, pos.BottomCol))
	if !p.live {
		p.newLines = pos.NewLines + int(p.scrollback.appended-pos.Appended)
	}
}

// Mode returns the current scroll mode.
func (p *Pane) Mode() ScrollMode {
	if p.live {
		return ModeLive
	}
	return ModeScrolled
}

// NewLineCount returns lines added while scrolled.
func (p *Pane) NewLineCount() int {
	return p.newLines
}
