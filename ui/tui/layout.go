package tui

import (
	"image"

	"github.com/mmcdole/rune/ui"
)

// layoutWidget supplies content measurements and renders at the allocated size.
// All widgets exclude outside borders from measurement, sizing, and view.
// The input owns only the separator inside its picker/search content.
type layoutWidget interface {
	minimumSize() image.Point
	measureHeight(width, limit int) int
	setSize(width, height int)
	view() string
}

type splitAxis uint8

const (
	axisHorizontal splitAxis = iota
	axisVertical
)

// layoutPlan is the complete geometry for one frame. The same plan sizes the
// output window for interaction and places every leaf for rendering.
type layoutPlan struct {
	leaves  []*resolvedNode
	borders borderGrid
	output  image.Rectangle
	// Text changes only affect geometry for these panes or their auto ancestors.
	autoPanes map[string]bool
}

// resolvedNode is an active tree node. Leaves carry a widget and its geometry;
// containers carry children.
type resolvedNode struct {
	node       ui.LayoutNode
	widget     layoutWidget
	children   []*resolvedNode
	boundaries []boundary // resolved once, shared by measurement and allocation
	outer      image.Rectangle
	content    image.Rectangle
	edges      borderEdges // outside borders: requested during measurement, final after placement
	shared     borderEdges // anticipated shared cells, used only for measurement
	hasInput   bool
}

// applyLayout resolves current state and applies all leaf rectangles once at
// the end of Update, before geometry-dependent navigation and rendering.
func (m *model) applyLayout() {
	if !m.initialized {
		return
	}
	m.layouts++
	plan := m.resolveLayout()
	if width, height := plan.output.Dx(), plan.output.Dy(); width > 0 && height > 0 {
		m.output.setSize(width, height)
	} else {
		m.output.setFallbackSize(m.width, m.height)
	}
	for _, leaf := range plan.leaves {
		if !leaf.content.Empty() && leaf.widget != m.output {
			leaf.widget.setSize(leaf.content.Dx(), leaf.content.Dy())
		}
	}
	m.layoutPlan = plan
	m.needsClear = true
}

func (m *model) resolveLayout() layoutPlan {
	plan := layoutPlan{}
	if m.width <= 0 || m.height <= 0 {
		return plan
	}
	root := m.resolveNode(m.layout.Root, m.width, axisVertical)
	if root == nil {
		return plan
	}
	assignSharedEdges(root, 0)
	plan.borders = newBorderGrid(m.width, m.height)
	m.placeNode(root, image.Rect(0, 0, m.width, m.height), axisVertical, 0, false, &plan)
	return plan
}

// resolveNode prunes hidden placements and leaves that cannot currently
// render, returning nil for an inactive subtree. Leaf selection and initial
// border measurement live here; placement applies the final dimensions later.
func (m *model) resolveNode(node ui.LayoutNode, availableWidth int, parentAxis splitAxis) *resolvedNode {
	if node.Hidden {
		return nil
	}
	if parentAxis == axisHorizontal {
		if node.Size.Kind == ui.LayoutSizeCells {
			availableWidth = min(availableWidth, node.Size.Value)
		}
		if maximum := nodeMaximum(node); maximum > 0 {
			availableWidth = min(availableWidth, maximum)
		}
	}
	resolved := &resolvedNode{node: node}
	if node.IsContainer() {
		resolved.children = make([]*resolvedNode, 0, len(node.Children))
		for _, childNode := range node.Children {
			if child := m.resolveNode(childNode, availableWidth, nodeAxis(node)); child != nil {
				resolved.children = append(resolved.children, child)
				resolved.hasInput = resolved.hasInput || child.hasInput
			}
		}
		if len(resolved.children) == 0 {
			return nil
		}
		resolved.boundaries = childBoundaries(node, resolved.children, nodeAxis(node))
		resolved.edges = containerBorders(node, resolved.children)
		// A hard cap can force descendants to drop borders. Do not promise that
		// capped container's boundary to a neighbor before the fallback runs.
		if maximum := nodeMaximum(node); resolved.hasInput && maximum > 0 && maximum < intrinsicMinimum(resolved, parentAxis) {
			resolved.edges = 0
		}
		return resolved
	}

	switch node.Type {
	case ui.LayoutTypeInput:
		m.input.setBorder(node.InputBorder)
		var height int
		if parentAxis == axisVertical && node.Size.Kind == ui.LayoutSizeCells {
			height = node.Size.Value
		} else {
			borderRows := countEdges(m.input.preferredBorders(), borderTop|borderBottom)
			height = borderRows + m.input.measureHeight(max(1, availableWidth), ui.MaxLayoutCells-borderRows)
		}
		if parentAxis == axisVertical {
			if maximum := nodeMaximum(node); maximum > 0 {
				height = min(height, maximum)
			}
		}
		resolved.widget, resolved.hasInput = m.input, true
		resolved.edges = m.input.outerBorders(availableWidth, height)
	case ui.LayoutTypeSeparator:
		resolved.widget = newSeparator(node.SeparatorChar, m.styles.paneBorder)
	case ui.LayoutTypePane:
		// First placement creates an empty named buffer, so it remains a
		// visible pane even before any text is written to it.
		p := m.pane(node.Name)
		p.setAlign(node.Align)
		resolved.widget = p
		resolved.edges = paneBorders(node.Border)
	case ui.LayoutTypeBar:
		b := m.bars[node.Name]
		// Missing and empty bars collapse even when assigned a fixed track.
		if b == nil || b.measureHeight(availableWidth, 1) == 0 {
			return nil
		}
		resolved.widget = b
	default:
		return nil
	}
	return resolved
}

func (m *model) placeNode(node *resolvedNode, rect image.Rectangle, parentAxis splitAxis, shared borderEdges, inAuto bool, plan *layoutPlan) {
	inAuto = inAuto || node.node.Size.Kind == ui.LayoutSizeAuto
	if node.widget != nil {
		if inAuto && node.node.Type == ui.LayoutTypePane {
			if plan.autoPanes == nil {
				plan.autoPanes = make(map[string]bool)
			}
			plan.autoPanes[node.node.Name] = true
		}
		if rect.Empty() {
			return
		}
		edges := node.edges
		if node.widget == m.input {
			// Constrained input may drop borders at the allocated size.
			edges = m.input.outerBorders(rect.Dx(), rect.Dy())
		}
		node.edges = edges
		node.outer, node.content = rect, insetBorders(rect, edges|shared)
		if node.node.Type == ui.LayoutTypeSeparator && node.node.SeparatorChar == "" && parentAxis == axisVertical {
			// Default separators in columns join the border grid; custom
			// characters and separators in rows keep their widget content.
			plan.borders.markHorizontal(rect.Min.Y, rect.Min.X, rect.Max.X)
			node.content = image.Rectangle{}
		}
		m.markLeafBorders(&plan.borders, node)
		if node.widget == m.output {
			plan.output = node.content
		}
		plan.leaves = append(plan.leaves, node)
		return
	}
	if rect.Empty() {
		for _, child := range node.children {
			m.placeNode(child, image.Rectangle{}, nodeAxis(node.node), 0, inAuto, plan)
		}
		return
	}

	axis := nodeAxis(node.node)
	allocation := m.allocateChildren(node, axisExtent(rect, axis), axis, crossExtent(rect, axis))

	position := rect.Min.X
	if axis == axisVertical {
		position = rect.Min.Y
	}
	for i, child := range node.children {
		size := allocation.sizes[i]
		childArea := childRect(rect, axis, position, size).Intersect(rect)
		inherited := childSharedEdges(node, i, shared, allocation.boundaries)
		if childArea.Min.X != rect.Min.X {
			inherited &^= shared & borderLeft
		}
		if childArea.Max.X != rect.Max.X {
			inherited &^= shared & borderRight
		}
		if childArea.Min.Y != rect.Min.Y {
			inherited &^= shared & borderTop
		}
		if childArea.Max.Y != rect.Max.Y {
			inherited &^= shared & borderBottom
		}
		m.placeNode(child, childArea, axis, inherited, inAuto, plan)
		position += size
		if i < len(node.children)-1 {
			gap := allocation.boundaries[i].gap
			// The tiny-terminal fallback drops gaps, and with them the cell a
			// divider draws in, so dividers degrade away with their gap.
			if node.node.Dividers && !allocation.constrained {
				at := position + (gap-1)/2
				if gap == 0 {
					before, _ := seamBorders(node.children, i, axis)
					at = position
					if before {
						at--
					}
				}
				if axis == axisHorizontal {
					plan.borders.markVertical(at, rect.Min.Y, rect.Max.Y)
				} else {
					plan.borders.markHorizontal(at, rect.Min.X, rect.Max.X)
				}
			}
			position += gap
			if allocation.boundaries[i].overlap {
				position--
			}
		}
	}
}
