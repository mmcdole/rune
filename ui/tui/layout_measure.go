package tui

import (
	"image"
	"math/bits"

	"github.com/mmcdole/rune/ui"
)

// boundary records the gap and shared-cell overlap between two children.
type boundary struct {
	gap           int
	overlap       bool
	before, after borderEdges // shared edges supplied by each neighbor
}

type childAllocation struct {
	sizes       []int
	boundaries  []boundary
	constrained bool
}

// With no declared gap, a divider needs a cell only when neither child
// supplies a border at the boundary.
func childBoundaries(node ui.LayoutNode, children []*resolvedNode, axis splitAxis) []boundary {
	boundaries := make([]boundary, max(0, len(children)-1))
	start, end, _ := axisEdges(axis)
	for i := range boundaries {
		before, after := seamBorders(children, i, axis)
		gap := node.Gap
		if node.Dividers && gap == 0 && !before && !after {
			gap = 1
		}
		b := boundary{gap: gap, overlap: gap == 0 && before && after}
		if b.overlap || (gap == 0 && node.Dividers) {
			if before {
				b.before = end
			}
			if after {
				b.after = start
			}
		}
		boundaries[i] = b
	}
	return boundaries
}

// A container requests the union of its descendants' cross-axis edges. When
// that edge is shared, descendants without their own border reserve the same
// boundary cell rather than rendering content into it. Along the split axis,
// only the first and last children can supply the outer edges.
func containerBorders(node ui.LayoutNode, children []*resolvedNode) borderEdges {
	start, end, cross := axisEdges(nodeAxis(node))
	var edges borderEdges
	for i, child := range children {
		edges |= child.edges & cross
		if i == 0 {
			edges |= child.edges & start
		}
		if i == len(children)-1 {
			edges |= child.edges & end
		}
	}
	return edges
}

func assignSharedEdges(node *resolvedNode, inherited borderEdges) {
	node.shared = inherited
	if node.widget != nil {
		return
	}
	for i, child := range node.children {
		assignSharedEdges(child, childSharedEdges(node, i, inherited, node.boundaries))
	}
}

// The allocation carries the seam decisions. Constrained allocations have
// empty boundaries, so they inherit outer edges without sharing sibling cells.
func childSharedEdges(node *resolvedNode, index int, inherited borderEdges, boundaries []boundary) borderEdges {
	start, end, cross := axisEdges(nodeAxis(node.node))
	shared := inherited & cross
	if index == 0 {
		shared |= inherited & start
	} else {
		shared |= boundaries[index-1].after
	}
	if index == len(node.children)-1 {
		shared |= inherited & end
	} else {
		shared |= boundaries[index].before
	}
	return shared
}

func (plan *layoutPlan) allocateChildren(node *resolvedNode, extent int, axis splitAxis, cross int) childAllocation {
	boundaries := node.boundaries
	space := boundarySpace(boundaries)
	effectiveExtent := max(0, extent) - space
	tracks := make([]axisTrack, len(node.children))
	for i, child := range node.children {
		track := axisTrack{
			size: child.node.Size,
			min:  minimum(child, axis),
			max:  nodeMaximum(child.node),
		}
		if axis == axisVertical && track.size.Kind == ui.LayoutSizeAuto {
			track.auto = plan.preferredHeight(child, cross)
		}
		tracks[i] = track
	}
	sizes, err := allocateAxis(effectiveExtent, tracks)
	if err != nil {
		return fallbackAllocation(node.children, extent, axis, tracks)
	}

	used := space
	for i, size := range sizes {
		if size < 0 || (i < len(boundaries) && boundaries[i].overlap && (size == 0 || sizes[i+1] == 0)) {
			return fallbackAllocation(node.children, extent, axis, tracks)
		}
		used += size
		child := node.children[i]
		if input, ok := child.widget.(*inputField); ok {
			width, height := cross, size
			start, end, _ := axisEdges(axis)
			if axis == axisHorizontal {
				width, height = size, cross
			}
			var required borderEdges
			if i > 0 && boundaries[i-1].overlap {
				required |= start
			}
			if i < len(boundaries) && boundaries[i].overlap {
				required |= end
			}
			if required&^input.outerBorders(width, height) != 0 {
				return fallbackAllocation(node.children, extent, axis, tracks)
			}
		}
	}
	if used > extent {
		return fallbackAllocation(node.children, extent, axis, tracks)
	}
	return childAllocation{sizes: sizes, boundaries: boundaries}
}

func fallbackAllocation(
	children []*resolvedNode,
	extent int,
	axis splitAxis,
	tracks []axisTrack,
) childAllocation {
	count := len(children)
	result := childAllocation{
		constrained: true,
		sizes:       make([]int, count),
		boundaries:  make([]boundary, max(0, count-1)),
	}
	extent = max(0, extent)
	if extent == 0 || count == 0 {
		return result
	}

	// Retry without gaps or ordinary minima, preserving the original sizing
	// rules and hard maxima. Keep the input reachable on either axis.
	relaxed := append([]axisTrack(nil), tracks...)
	for i := range relaxed {
		relaxed[i].min = 0
	}
	remaining := extent
	// Reserve input's subtree minimum first, then other declared/measured minima
	// in layout order. No pane names or scrollback-specific priority here.
	for _, protectInput := range []bool{true, false} {
		for i, child := range children {
			if child.hasInput != protectInput {
				continue
			}
			minSize := tracks[i].min
			if child.hasInput {
				minSize = max(1, interactionMinimum(child, axis))
			}
			grant := min(minSize, remaining)
			if relaxed[i].max > 0 {
				grant = min(grant, relaxed[i].max)
			}
			relaxed[i].min = grant
			remaining -= grant
		}
	}

	// The relaxed minima were granted from extent, so they always fit and
	// allocation cannot fail; on the impossible error the sizes stay zero.
	if sizes, err := allocateAxis(extent, relaxed); err == nil {
		result.sizes = sizes
	}
	return result
}

// Under pressure, preserve content rather than the borders included in normal
// minima. In particular the input can fall back to one editable row.
func interactionMinimum(node *resolvedNode, axis splitAxis) int {
	if node.widget != nil {
		minSize := node.widget.minimumSize()
		if axis == axisHorizontal {
			return minSize.X
		}
		return minSize.Y
	}
	minSize := 0
	for _, child := range node.children {
		value := interactionMinimum(child, axis)
		if nodeAxis(node.node) == axis {
			minSize += value
		} else {
			minSize = max(minSize, value)
		}
	}
	return minSize
}

func (plan *layoutPlan) preferredHeight(node *resolvedNode, width int) int {
	if node.widget != nil {
		return plan.leafPreferredHeight(node, width)
	}

	if nodeAxis(node.node) == axisVertical {
		total := boundarySpace(node.boundaries)
		for _, child := range node.children {
			desired := 0
			switch child.node.Size.Kind {
			case ui.LayoutSizeCells:
				desired = child.node.Size.Value
			default:
				// An auto container asks every non-fixed child for its
				// intrinsic preference. Fraction and percent rules take
				// effect later if the container is assigned a different size.
				desired = plan.preferredHeight(child, width)
			}
			desired = max(desired, minimum(child, axisVertical))
			if maximum := nodeMaximum(child.node); maximum > 0 {
				desired = min(desired, maximum)
			}
			total += desired
		}
		return total
	}

	// A row's preferred height depends on the widths assigned to its children;
	// wrapped input, search, and multiline widgets are then measurable side by
	// side.
	widths := plan.allocateChildren(node, max(0, width), axisHorizontal, 1).sizes
	preferred := 0
	for i, child := range node.children {
		preferred = max(preferred, plan.preferredHeight(child, widths[i]))
	}
	return preferred
}

func (plan *layoutPlan) leafPreferredHeight(leaf *resolvedNode, width int) int {
	insets := leaf.edges | leaf.shared
	contentWidth := max(1, max(0, width)-countEdges(insets, borderLeft|borderRight))
	borderRows := countEdges(insets, borderTop|borderBottom)
	limit := ui.MaxLayoutCells
	if plan.terminalHeight > 0 {
		limit = min(limit, plan.terminalHeight)
	}
	if maximum := nodeMaximum(leaf.node); maximum > 0 {
		limit = min(limit, maximum)
	}
	limit = max(0, limit-borderRows)
	height := leaf.widget.measureHeight(contentWidth, limit)
	if p, ok := leaf.widget.(*pane); ok {
		plan.measurements = append(plan.measurements, paneMeasurement{
			pane: p, revision: p.revision, width: contentWidth, limit: limit, height: height,
		})
	}
	return borderRows + height
}

// An auto track can measure a nested pane at a different width than its
// final placement. Recheck the same measurement when the pane changes.
type paneMeasurement struct {
	pane                 *pane
	revision             uint64
	width, limit, height int
}

func (plan *layoutPlan) paneHeightChanged() bool {
	for i := range plan.measurements {
		m := &plan.measurements[i]
		if m.revision == m.pane.revision {
			continue
		}
		if m.pane.measureHeight(m.width, m.limit) != m.height {
			return true
		}
		m.revision = m.pane.revision
	}
	return false
}

func minimum(node *resolvedNode, axis splitAxis) int {
	minSize := 0
	if node.node.MinSize != nil {
		minSize = *node.node.MinSize
	}
	minSize = max(minSize, intrinsicMinimum(node, axis))
	if node.widget != nil && node.node.Type != ui.LayoutTypePane && node.node.Size.Kind == ui.LayoutSizeCells {
		minSize = min(minSize, node.node.Size.Value)
	}
	// max_size is a hard user constraint. If it is smaller than intrinsic
	// borders, degrade those borders inside the capped rectangle instead of making
	// the parent allocation inconsistent and triggering a global fallback.
	if maximum := nodeMaximum(node.node); maximum > 0 {
		minSize = min(minSize, maximum)
	}
	return minSize
}

// intrinsicMinimum is independent of the node's own track constraint. A
// node's min_size is expressed along its parent's axis and therefore must not
// leak into cross-axis measurement.
func intrinsicMinimum(node *resolvedNode, axis splitAxis) int {
	if node.widget != nil {
		minSize := node.widget.minimumSize()
		insets := node.edges | node.shared
		if axis == axisVertical {
			return minSize.Y + countEdges(insets, borderTop|borderBottom)
		}
		return minSize.X + countEdges(insets, borderLeft|borderRight)
	}

	direction := nodeAxis(node.node)
	if direction == axis {
		total := boundarySpace(node.boundaries)
		for _, child := range node.children {
			total += minimum(child, axis)
		}
		return max(0, total)
	}
	widest := 0
	for _, child := range node.children {
		widest = max(widest, intrinsicMinimum(child, axis))
	}
	return widest
}

func boundarySpace(boundaries []boundary) int {
	total := 0
	for _, b := range boundaries {
		total += b.gap
		if b.overlap {
			total--
		}
	}
	return total
}

func seamBorders(children []*resolvedNode, index int, axis splitAxis) (before, after bool) {
	start, end, _ := axisEdges(axis)
	return children[index].hasBorder(end), children[index+1].hasBorder(start)
}

func (n *resolvedNode) hasBorder(edge borderEdges) bool {
	return n != nil && n.edges&edge != 0
}

// axisEdges returns the edges that begin and end a run along axis, and the
// two edges across it.
func axisEdges(axis splitAxis) (start, end, cross borderEdges) {
	if axis == axisHorizontal {
		return borderLeft, borderRight, borderTop | borderBottom
	}
	return borderTop, borderBottom, borderLeft | borderRight
}

func countEdges(edges, mask borderEdges) int {
	return bits.OnesCount8(uint8(edges & mask))
}

func nodeAxis(node ui.LayoutNode) splitAxis {
	if node.Type == ui.LayoutTypeRow {
		return axisHorizontal
	}
	return axisVertical
}

func nodeMaximum(node ui.LayoutNode) int {
	if node.MaxSize == nil {
		return 0
	}
	return *node.MaxSize
}

func axisExtent(rect image.Rectangle, axis splitAxis) int {
	if axis == axisHorizontal {
		return rect.Dx()
	}
	return rect.Dy()
}

func crossExtent(rect image.Rectangle, axis splitAxis) int {
	if axis == axisHorizontal {
		return rect.Dy()
	}
	return rect.Dx()
}

func childRect(parent image.Rectangle, axis splitAxis, position, size int) image.Rectangle {
	if axis == axisHorizontal {
		return image.Rect(position, parent.Min.Y, position+size, parent.Max.Y)
	}
	return image.Rect(parent.Min.X, position, parent.Max.X, position+size)
}
