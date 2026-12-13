package tui

import (
	"image"
	"strings"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/ui"
)

type borderEdges uint8

const (
	borderLeft borderEdges = 1 << iota
	borderRight
	borderTop
	borderBottom
	borderAll = borderLeft | borderRight | borderTop | borderBottom
)

// borderGrid records line connectivity independently from content rendering.
// Titles are rendered after the grid, so a shared lower pane header naturally
// owns a horizontal pane boundary.
type borderGrid struct {
	width, height int
	horizontal    []bool
	vertical      []bool
	cells         []borderCell
}

type borderCell struct {
	x, y int
	cell *uv.Cell
}

func newBorderGrid(width, height int) borderGrid {
	return borderGrid{
		width: width, height: height,
		horizontal: make([]bool, max(0, width*height)),
		vertical:   make([]bool, max(0, width*height)),
	}
}

func (g borderGrid) markHorizontal(y, left, right int) {
	if y < 0 || y >= g.height {
		return
	}
	left, right = max(0, left), min(g.width, right)
	for x := left; x < right; x++ {
		g.horizontal[y*g.width+x] = true
	}
}

func (g borderGrid) markVertical(x, top, bottom int) {
	if x < 0 || x >= g.width {
		return
	}
	top, bottom = max(0, top), min(g.height, bottom)
	for y := top; y < bottom; y++ {
		g.vertical[y*g.width+x] = true
	}
}

// glyph selects the box-drawing character for one cell from the lines that
// meet there. Every marked cell looks at all four neighbors, so a rule that
// ends against a border produces a tee on the border side as well as its own.
func (g borderGrid) glyph(x, y int) string {
	ownVertical := g.at(g.vertical, x, y)
	ownHorizontal := g.at(g.horizontal, x, y)
	if !ownVertical && !ownHorizontal {
		return ""
	}
	glyph := junctionGlyph(
		g.connects(x, y-1, g.vertical, g.horizontal, ownVertical),
		g.connects(x, y+1, g.vertical, g.horizontal, ownVertical),
		g.connects(x-1, y, g.horizontal, g.vertical, ownHorizontal),
		g.connects(x+1, y, g.horizontal, g.vertical, ownHorizontal),
	)
	if glyph != "" {
		return glyph
	}
	if ownVertical {
		return "│"
	}
	return "─"
}

// connects reports whether the neighbor at (x, y) continues a line along the
// given axis into the current cell. A neighbor that also carries the other
// axis, such as a pane corner beside the end of a separator, only connects
// when the current cell runs along that axis itself; otherwise the rule stops
// short instead of sprouting a tee into the corner.
func (g borderGrid) connects(x, y int, along, across []bool, ownAlong bool) bool {
	return g.at(along, x, y) && (ownAlong || !g.at(across, x, y))
}

// junctionGlyphs is indexed by the sides a border cell connects to:
// up=1, down=2, left=4, right=8.
var junctionGlyphs = [16]string{
	"", "│", "│", "│", // nothing, up, down, up+down
	"─", "┘", "┐", "┤", // left, left+up, left+down, left+up+down
	"─", "└", "┌", "├", // right, right+up, right+down, right+up+down
	"─", "┴", "┬", "┼", // left+right, …+up, …+down, all four
}

func junctionGlyph(up, down, left, right bool) string {
	i := 0
	if up {
		i |= 1
	}
	if down {
		i |= 2
	}
	if left {
		i |= 4
	}
	if right {
		i |= 8
	}
	return junctionGlyphs[i]
}

func (g borderGrid) at(cells []bool, x, y int) bool {
	return g.inside(x, y) && cells[y*g.width+x]
}

func (g borderGrid) inside(x, y int) bool {
	return x >= 0 && y >= 0 && x < g.width && y < g.height
}

// paneBorders maps the canonical pane border mode to rendered edges.
func paneBorders(border ui.PaneBorder) borderEdges {
	switch border {
	case ui.PaneBorderNone:
		return 0
	case ui.PaneBorderHorizontal:
		return borderTop | borderBottom
	}
	return borderAll
}

func insetBorders(rect image.Rectangle, edges borderEdges) image.Rectangle {
	if edges&borderLeft != 0 && rect.Min.X < rect.Max.X {
		rect.Min.X++
	}
	if edges&borderRight != 0 && rect.Min.X < rect.Max.X {
		rect.Max.X--
	}
	if edges&borderTop != 0 && rect.Min.Y < rect.Max.Y {
		rect.Min.Y++
	}
	if edges&borderBottom != 0 && rect.Min.Y < rect.Max.Y {
		rect.Max.Y--
	}
	return rect
}

// Center the divider in the gap. With no gap, reuse the preceding
// child's final border if present, otherwise use the next child's edge.
func (g borderGrid) markDivider(rect image.Rectangle, axis splitAxis, offset, gap int, preceding borderEdges) {
	_, end, _ := axisEdges(axis)
	if gap > 0 {
		offset += (gap - 1) / 2
	} else if preceding&end != 0 {
		offset--
	}
	if axis == axisHorizontal {
		g.markVertical(rect.Min.X+offset, rect.Min.Y, rect.Max.Y)
	} else {
		g.markHorizontal(rect.Min.Y+offset, rect.Min.X, rect.Max.X)
	}
}

// markLeafBorders adds a leaf's own borders and any internal input separator
// to the border grid. Shared coordinates merge in borderGrid, including T and
// cross junctions.
func (borders borderGrid) markLeafBorders(leaf *resolvedNode) {
	if input, ok := leaf.widget.(*inputField); ok {
		if row := input.separatorRow(leaf.content.Dx(), leaf.content.Dy()); row >= 0 {
			// Extend the internal separator to the surrounding side borders.
			borders.markHorizontal(leaf.content.Min.Y+row, leaf.outer.Min.X, leaf.outer.Max.X)
		}
	}
	outer := leaf.outer
	if leaf.edges&borderTop != 0 {
		borders.markHorizontal(outer.Min.Y, outer.Min.X, outer.Max.X)
	}
	if leaf.edges&borderBottom != 0 {
		borders.markHorizontal(outer.Max.Y-1, outer.Min.X, outer.Max.X)
	}
	if leaf.edges&borderLeft != 0 {
		borders.markVertical(outer.Min.X, outer.Min.Y, outer.Max.Y)
	}
	if leaf.edges&borderRight != 0 {
		borders.markVertical(outer.Max.X-1, outer.Min.Y, outer.Max.Y)
	}
}

// resolveBorderCells prepares a layout's borders on its first render. Geometry
// updates before that render can replace the layout without preparing unused cells.
func (m *model) resolveBorderCells(grid *borderGrid) {
	grid.cells = []borderCell{} // non-nil also records an empty, prepared grid
	for index := range grid.horizontal {
		if !grid.horizontal[index] && !grid.vertical[index] {
			continue
		}
		x, y := index%grid.width, index/grid.width
		glyph := grid.glyph(x, y)
		cell := m.borderCells[glyph]
		if cell == nil {
			cell = styledCell(m.styles.paneBorder.Render(glyph))
			m.borderCells[glyph] = cell
		}
		grid.cells = append(grid.cells, borderCell{x: x, y: y, cell: cell})
	}
}

func styledCell(rendered string) *uv.Cell {
	canvas := newCanvas(1, 1)
	drawStyled(canvas, rendered, canvas.Bounds())
	return canvas.CellAt(0, 0)
}

// separator renders a horizontal line.
type separator struct {
	width       int
	char        string
	borderStyle lipgloss.Style
}

// newSeparator creates a separator with a fixed character and border style.
// Anything but a single-cell value falls back to the default rule.
func newSeparator(char string, borderStyle lipgloss.Style) *separator {
	if ansi.StringWidth(char) != 1 {
		char = "─"
	}
	return &separator{char: char, borderStyle: borderStyle}
}

func (s *separator) minimumSize() image.Point { return image.Point{} }

func (s *separator) measureHeight(width, limit int) int { return min(1, limit) }

func (s *separator) setSize(width, height int) {
	s.width = width
}

func (s *separator) view() string {
	return s.borderStyle.Render(strings.Repeat(s.char, s.width))
}
