package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
)

// Shared rendering for the picker and search overlays.

// overlayRow builds one result row, styling consecutive text that shares a
// style as one run instead of styling each character.
type overlayRow struct {
	styles   styleSet
	selected bool
	b        strings.Builder
	run      strings.Builder
	match    bool // style of the pending run
}

// write adds s, highlighted as a match or not.
func (r *overlayRow) write(s string, match bool) {
	if r.run.Len() > 0 && match != r.match {
		r.flush()
	}
	r.match = match
	r.run.WriteString(s)
}

func (r *overlayRow) flush() {
	if r.run.Len() == 0 {
		return
	}
	style := r.styles.OverlayNormal
	switch {
	case r.match && r.selected:
		style = r.styles.OverlayMatchSelected
	case r.match:
		style = r.styles.OverlayMatch
	case r.selected:
		style = r.styles.OverlaySelected
	}
	r.b.WriteString(style.Render(r.run.String()))
	r.run.Reset()
}

// String flushes the pending run and returns the row clipped to width.
func (r *overlayRow) String(width int) string {
	r.flush()
	return clipRow(r.b.String(), max(1, width))
}

// visibleStart is the first visible row of a list: the remembered scroll
// position, moved just enough to keep the selected row in view.
func visibleStart(scroll, selected, visible, total int) int {
	start := min(max(scroll, selected-visible+1), selected)
	return max(0, min(start, total-visible))
}

// queryField renders a muted label, the query cut from the left so its end
// stays visible, and the cursor. The label is dropped when there is no room
// for it. It returns the field and its width in cells.
func queryField(muted lipgloss.Style, label, query string, width int) (string, int) {
	query = text.VisualizeTerminalControls(query, false)
	if ansi.StringWidth(label)+1 >= width {
		label = ""
	}
	room := max(0, width-ansi.StringWidth(label)-1)
	query = ansi.TruncateLeft(query, max(0, ansi.StringWidth(query)-room), "")
	return muted.Render(label) + query + "█", ansi.StringWidth(label) + ansi.StringWidth(query) + 1
}
