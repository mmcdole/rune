package tui

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/ui"
)

func addPane(t *testing.T, m *model, name string, lines ...string) {
	t.Helper()
	pane := m.pane(name)
	for _, line := range lines {
		pane.write(line)
	}
	m.applyLayout()
	m.render()
}

func resizeModel(t *testing.T, m *model, width, height int) *model {
	t.Helper()
	next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return next.(*model)
}

func setLayout(m *model, root ui.LayoutNode) {
	m.layout = normalized(ui.LayoutTree{Root: root})
	m.applyLayout()
	m.render()
}

func findLeaf(t *testing.T, plan layoutPlan, kind string, name string) *resolvedNode {
	t.Helper()
	for _, leaf := range plan.leaves {
		if (leaf.node.Type == ui.LayoutTypePane) != (kind == ui.LayoutTypePane) {
			continue
		}
		if kind == ui.LayoutTypePane {
			if leaf.node.Name == name {
				return leaf
			}
		} else {
			leafName := leaf.node.Type
			if leaf.node.Type == ui.LayoutTypeBar {
				leafName = leaf.node.Name
			}
			if leafName == name {
				return leaf
			}
		}
	}
	t.Fatalf("leaf %q was not placed", name)
	return nil
}

func assertExactBlock(t *testing.T, rendered string, width, height int) []string {
	t.Helper()
	rows := strings.Split(rendered, "\n")
	if len(rows) != height {
		t.Fatalf("rendered height = %d, want %d", len(rows), height)
	}
	for row, content := range rows {
		if got := ansi.StringWidth(content); got != width {
			t.Fatalf("row %d width = %d, want %d: %q", row, got, width, content)
		}
	}
	return rows
}

func TestCoreTreeProducesOneExactTerminalBlock(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 32, 12)
	m.syncBars(map[string]ui.BarContent{"status": {Left: "ready"}})
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		{Type: ui.LayoutTypeBar, Name: "status", Size: ui.AutoSize()},
	}})

	plan := m.layoutPlan
	if got, want := plan.output, image.Rect(0, 0, 32, 8); got != want {
		t.Fatalf("output rect = %v, want %v", got, want)
	}
	input := findLeaf(t, plan, "", ui.LayoutTypeInput)
	status := findLeaf(t, plan, "", "status")
	if input.outer != image.Rect(0, 8, 32, 11) {
		t.Fatalf("input rect = %v, want (0,8)-(32,11)", input.outer)
	}
	if status.outer != image.Rect(0, 11, 32, 12) {
		t.Fatalf("status rect = %v, want (0,11)-(32,12)", status.outer)
	}
	assertExactBlock(t, m.View().Content, 32, 12)
}

func TestInactiveBarSubtreesReleaseTheirFixedTracks(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 16)), 40, 12)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
		{Type: ui.LayoutTypeColumn, Size: ui.Cells(3), Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeBar, Name: "status", Size: ui.Cells(3)},
		}},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	for _, step := range []struct {
		name   string
		bars   updateBarsMsg
		height int
	}{
		{"visible", updateBarsMsg{"status": {Left: "STATUS"}}, 6},
		{"empty", updateBarsMsg{"status": {}}, 9},
		{"restored", updateBarsMsg{"status": {Left: "STATUS"}}, 6},
		{"style_only", updateBarsMsg{"status": {Left: "\x1b[31m\x1b[0m"}}, 9},
		{"restored_again", updateBarsMsg{"status": {Left: "STATUS"}}, 6},
		{"removed", updateBarsMsg{}, 9},
	} {
		t.Run(step.name, func(t *testing.T) {
			m.Update(step.bars)
			if got := m.layoutPlan.output.Dy(); got != step.height {
				t.Fatalf("output height = %d, want %d", got, step.height)
			}
			view := m.View().Content
			assertExactBlock(t, view, 40, 12)
			if got, want := strings.Contains(ansi.Strip(view), "STATUS"), step.height == 6; got != want {
				t.Fatalf("bar visible = %v, want %v", got, want)
			}
		})
	}
}

func TestOutputPaneAndSameNamedBarRemainSeparateWidgets(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 5)
	m.syncBars(map[string]ui.BarContent{ui.OutputPaneName: {Left: "bar output"}})
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeBar, Name: ui.OutputPaneName, Size: ui.AutoSize()},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
		},
	})

	plan := m.layoutPlan
	bar := findLeaf(t, plan, "", ui.OutputPaneName)
	if got, want := bar.outer, image.Rect(0, 0, 20, 1); got != want {
		t.Fatalf("same-named bar rect = %v, want %v", got, want)
	}
	if got, want := plan.output, image.Rect(0, 1, 20, 5); got != want {
		t.Fatalf("reserved output pane rect = %v, want %v", got, want)
	}
}

func TestRecursiveRowAndColumnGeometry(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 100, 30)
	addPane(t, m, "chat", "hello")
	addPane(t, m, "map", "@--+")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{
				Type: ui.LayoutTypeRow,
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(7), Border: ui.PaneBorderNone},
					{
						Type: ui.LayoutTypeColumn,
						Size: ui.Fraction(3),
						Children: []ui.LayoutNode{
							{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Fraction(2)},
							{Type: ui.LayoutTypePane, Name: "map", Size: ui.Fraction(1)},
						},
					},
				},
			},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	})

	plan := m.layoutPlan
	if got, want := plan.output, image.Rect(0, 0, 70, 27); got != want {
		t.Fatalf("output rect = %v, want %v", got, want)
	}
	chat := findLeaf(t, plan, ui.LayoutTypePane, "chat")
	mapPane := findLeaf(t, plan, ui.LayoutTypePane, "map")
	if got, want := chat.outer, image.Rect(70, 0, 100, 19); got != want {
		t.Fatalf("chat outer = %v, want %v", got, want)
	}
	if got, want := mapPane.outer, image.Rect(70, 18, 100, 28); got != want {
		t.Fatalf("map outer = %v, want %v", got, want)
	}
	if got, want := chat.content, image.Rect(71, 1, 99, 18); got != want {
		t.Fatalf("chat content = %v, want %v", got, want)
	}
	if got, want := mapPane.content, image.Rect(71, 19, 99, 27); got != want {
		t.Fatalf("map content = %v, want %v", got, want)
	}
	assertExactBlock(t, m.View().Content, 100, 30)
}

type measuringWidget struct {
	width, height                int
	preferred                    func(width int) int
	preferredCalls               int
	text                         string
	measuredWidth, measuredLimit int
}

var _ layoutWidget = (*measuringWidget)(nil)

func (w *measuringWidget) minimumSize() image.Point { return image.Point{} }

func (w *measuringWidget) setSize(width, height int) { w.width, w.height = width, height }

func (w *measuringWidget) measureHeight(width, limit int) int {
	w.preferredCalls++
	w.measuredWidth, w.measuredLimit = width, limit
	return min(limit, w.preferred(max(1, width)))
}

func (w *measuringWidget) view() string { return w.text }

func TestLeafPreferredMatchesBorderPlacement(t *testing.T) {
	for _, kind := range []string{ui.LayoutTypePane, ui.LayoutTypeInput} {
		for edges := borderEdges(0); edges <= borderAll; edges++ {
			for _, shared := range []borderEdges{0, borderLeft | borderTop, borderAll} {
				for _, width := range []int{-1, 0, 1, 2, 80} {
					for _, limits := range []struct{ terminal, maximum int }{
						{0, 0}, {1, 0}, {0, 1}, {1, 3}, {3, 1},
						{ui.MaxLayoutCells + 1, ui.MaxLayoutCells + 1},
					} {
						t.Run(fmt.Sprintf("%s/edges=%d/shared=%d/width=%d/limits=%v", kind, edges, shared, width, limits), func(t *testing.T) {
							measured := &measuringWidget{preferred: func(int) int { return 7 }}
							leaf := &resolvedNode{
								node:   ui.LayoutNode{Type: kind, MaxSize: &limits.maximum},
								widget: measured, edges: edges, shared: shared,
							}
							// Placement supplies the reference geometry, including narrow rectangles.
							content := insetBorders(image.Rect(0, 0, max(0, width), ui.MaxLayoutCells), edges|shared)
							rows := ui.MaxLayoutCells - content.Dy()
							limit := ui.MaxLayoutCells
							if limits.terminal > 0 {
								limit = min(limit, limits.terminal)
							}
							if limits.maximum > 0 {
								limit = min(limit, limits.maximum)
							}
							wantWidth, wantLimit := max(1, content.Dx()), max(0, limit-rows)
							m := model{height: limits.terminal}
							got := m.leafPreferredHeight(leaf, width)
							if measured.measuredWidth != wantWidth || measured.measuredLimit != wantLimit || got != rows+min(7, wantLimit) {
								t.Fatalf("measurement (%d, %d) -> %d; want (%d, %d) -> %d", measured.measuredWidth, measured.measuredLimit, got, wantWidth, wantLimit, rows+min(7, wantLimit))
							}
						})
					}
				}
			}
		}
	}
}

func TestOnlyAutoTracksRequestIntrinsicMeasurement(t *testing.T) {
	tests := []struct {
		name  string
		size  ui.LayoutSize
		calls int
	}{
		{name: "fixed", size: ui.Cells(2), calls: 0},
		{name: "fraction", size: ui.Fraction(1), calls: 0},
		{name: "percent", size: ui.Percent(25), calls: 0},
		{name: "auto", size: ui.AutoSize(), calls: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m := newModel(make(chan ui.UIEvent, 8))
			measured := &measuringWidget{preferred: func(int) int { return 2 }}
			node := ui.LayoutNode{Type: ui.LayoutTypeBar, Name: "measured", Size: test.size}
			child := &resolvedNode{node: node, widget: measured}
			root := &resolvedNode{
				node:     ui.LayoutNode{Type: ui.LayoutTypeColumn},
				children: []*resolvedNode{child},
			}
			m.allocateChildren(root, 12, axisVertical, 20)
			if measured.preferredCalls != test.calls {
				t.Fatalf("PreferredHeight calls = %d, want %d", measured.preferredCalls, test.calls)
			}
		})
	}
}

func TestAutoRowMeasuresChildrenAtAllocatedWidths(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 8))
	wrapped := &measuringWidget{
		preferred: func(width int) int { return (24 + width - 1) / width },
		text:      "wrapped",
	}
	// Row children default to one fraction, as NormalizeLayoutTree assigns.
	wrappedNode := ui.LayoutNode{Type: ui.LayoutTypeBar, Name: "wrapped", Size: ui.Fraction(1)}
	wrappedResolved := &resolvedNode{node: wrappedNode, widget: wrapped}
	inputNode := ui.LayoutNode{Type: ui.LayoutTypeInput, Size: ui.Fraction(1)}
	inputResolved := m.resolveNode(inputNode, 20, axisHorizontal)
	row := &resolvedNode{
		node:     ui.LayoutNode{Type: ui.LayoutTypeRow},
		children: []*resolvedNode{wrappedResolved, inputResolved},
		hasInput: true,
	}
	row.boundaries = childBoundaries(row.node, row.children, axisHorizontal)
	if got := m.preferredHeight(row, 20); got != 3 {
		t.Fatalf("auto row preferred height = %d, want 3", got)
	}
	plan := layoutPlan{}
	m.placeNode(row, image.Rect(0, 0, 20, 3), axisVertical, 0, false, &plan)
	measured := findLeaf(t, plan, "", "wrapped")
	input := findLeaf(t, plan, "", ui.LayoutTypeInput)
	if got, want := measured.outer, image.Rect(0, 0, 10, 3); got != want {
		t.Fatalf("wrapped rect = %v, want %v", got, want)
	}
	if got, want := input.outer, image.Rect(10, 0, 20, 3); got != want {
		t.Fatalf("input rect = %v, want %v", got, want)
	}
}

func TestAutoColumnSumsNestedPreferredHeights(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 8))
	twoRows := &measuringWidget{preferred: func(int) int { return 2 }, text: "two"}
	twoNode := ui.LayoutNode{Type: ui.LayoutTypeBar, Name: "two", Size: ui.AutoSize()}
	twoResolved := &resolvedNode{node: twoNode, widget: twoRows}
	inputNode := ui.LayoutNode{Type: ui.LayoutTypeInput, Size: ui.AutoSize()}
	inputResolved := m.resolveNode(inputNode, 30, axisVertical)
	column := &resolvedNode{
		node:     ui.LayoutNode{Type: ui.LayoutTypeColumn},
		children: []*resolvedNode{twoResolved, inputResolved},
		hasInput: true,
	}
	column.boundaries = childBoundaries(column.node, column.children, axisVertical)
	if got := m.preferredHeight(column, 30); got != 5 {
		t.Fatalf("auto column preferred height = %d, want 5", got)
	}
}

func TestOutputPaneWrapsAtItsResolvedWidth(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 8)
	addPane(t, m, "map")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "map", Size: ui.Cells(8)},
		},
	})

	next, _ := m.Update(printLineMsg("abcdefghijklmn"))
	m = next.(*model)
	wantScrollback(t, m, "abcdefghijklmn")
	wantOutputRows(t, m, "abcdefghijkl", "mn")
}

func TestResizeReflowsExistingOutputRows(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 40, 8)
	addPane(t, m, "map")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(3), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "map", Size: ui.Fraction(1)},
		},
	})

	next, _ := m.Update(printLineMsg(strings.Repeat("a", 35)))
	m = next.(*model)
	wantOutputRows(t, m, strings.Repeat("a", 30), "aaaaa")

	m = resizeModel(t, m, 80, 8)
	if got := m.layoutPlan.output.Dx(); got != 60 {
		t.Fatalf("resized output width = %d, want 60", got)
	}
	wantOutputRows(t, m, strings.Repeat("a", 35))

	m = resizeModel(t, m, 20, 8)
	wantOutputRows(t, m, strings.Repeat("a", 15), strings.Repeat("a", 15), "aaaaa")
}

// A side column toggled visible narrows output; history already on
// screen must rewrap rather than disappear behind the column, and
// unwrap again when the column hides.
func TestOutputReflowsWhenSidePaneToggles(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 30, 8)
	addPane(t, m, "status")
	tree := ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "status", Size: ui.Cells(10), Border: ui.PaneBorderNone, Hidden: true},
		},
	}}
	next, _ := m.Update(normalized(tree))
	m = next.(*model)

	line := "the quick brown fox jumps over"
	next, _ = m.Update(printLineMsg(line))
	m = next.(*model)
	wantOutputRows(t, m, line)

	shown, _, _ := tree.WithPaneVisibility("status", true)
	next, _ = m.Update(normalized(shown))
	m = next.(*model)
	if got := m.layoutPlan.output.Dx(); got != 20 {
		t.Fatalf("output width with status shown = %d, want 20", got)
	}
	wantOutputRows(t, m, "the quick brown fox", "jumps over")

	next, _ = m.Update(normalized(tree))
	m = next.(*model)
	wantOutputRows(t, m, line)
}

func TestConstrainedBarAndInputRenderInTheirOwnRowSlots(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 12)
	m.syncBars(map[string]ui.BarContent{"vitals": {Left: "abcdefghijklmnop"}})
	m.applyLayout()
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{
				Type: ui.LayoutTypeRow,
				Size: ui.AutoSize(),
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypeBar, Name: "vitals"},
					{Type: ui.LayoutTypeInput},
				},
			},
		},
	})

	plan := m.layoutPlan
	bar := findLeaf(t, plan, "", "vitals")
	input := findLeaf(t, plan, "", ui.LayoutTypeInput)
	if bar.outer != image.Rect(0, 9, 10, 12) || input.outer != image.Rect(10, 9, 20, 12) {
		t.Fatalf("row slots = bar %v input %v", bar.outer, input.outer)
	}
	rows := assertExactBlock(t, m.View().Content, 20, 12)
	plain := ansi.Strip(rows[9])
	if plain[:10] != "abcdefghij" || plain[10:] != strings.Repeat("─", 10) {
		t.Fatalf("first constrained row = %q", plain)
	}
}

func TestHiddenPaneIsPrunedAndOutputReclaimsItsTrack(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 40, 10)
	addPane(t, m, "map")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "map"},
		},
	})
	if got := m.layoutPlan.output.Dx(); got != 20 {
		t.Fatalf("output width with map = %d, want 20", got)
	}

	hidden, found, changed := m.layout.WithPaneVisibility("map", false)
	if !found || !changed {
		t.Fatalf("WithPaneVisibility(map, false) = found %v changed %v", found, changed)
	}
	next, _ := m.Update(normalized(hidden))
	m = next.(*model)
	if got := m.layoutPlan.output.Dx(); got != 40 {
		t.Fatalf("output width without map = %d, want 40", got)
	}
}

func TestSmallTerminalProtectsInputThenOutputWithoutOverflow(t *testing.T) {
	tests := []struct {
		name         string
		height       int
		outputHeight int
		inputTop     int
	}{
		{name: "one row belongs to input", height: 1, outputHeight: 0, inputTop: 0},
		{name: "two rows preserve both", height: 2, outputHeight: 1, inputTop: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 12, test.height)
			plan := m.layoutPlan
			if got := plan.output.Dy(); got != test.outputHeight {
				t.Fatalf("output height = %d, want %d", got, test.outputHeight)
			}
			input := findLeaf(t, plan, "", ui.LayoutTypeInput)
			if input.outer != image.Rect(0, test.inputTop, 12, test.height) {
				t.Fatalf("input rect = %v, want y=%d..%d", input.outer, test.inputTop, test.height)
			}
			for _, leaf := range plan.leaves {
				if leaf.outer.Min.X < 0 || leaf.outer.Min.Y < 0 ||
					leaf.outer.Max.X > 12 || leaf.outer.Max.Y > test.height {
					t.Fatalf("leaf escaped terminal bounds: %v", leaf.outer)
				}
			}
			rows := assertExactBlock(t, m.View().Content, 12, test.height)
			if got := ansi.Strip(rows[test.inputTop]); !strings.Contains(got, "> ") {
				t.Fatalf("protected input row = %q, want editable prompt", got)
			}
		})
	}
}

func TestTinyFallbackProtectsNestedInputAndOutputInTheSameTrack(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 12, 2)
	addPane(t, m, "extra")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{
				Type: ui.LayoutTypeColumn,
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
					{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
				},
			},
			{Type: ui.LayoutTypePane, Name: "extra"},
		},
	})

	plan := m.layoutPlan
	if got, want := plan.output, image.Rect(0, 0, 12, 1); got != want {
		t.Fatalf("nested output rect = %v, want %v", got, want)
	}
	input := findLeaf(t, plan, "", ui.LayoutTypeInput)
	if got, want := input.outer, image.Rect(0, 1, 12, 2); got != want {
		t.Fatalf("nested input rect = %v, want %v", got, want)
	}
	for _, leaf := range plan.leaves {
		if leaf.node.Type == ui.LayoutTypePane && leaf.node.Name == "extra" {
			t.Fatalf("ordinary pane received a protected row: %v", leaf.outer)
		}
	}
}

func TestFallbackDropsOversizedGapsInsideParent(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 16, 2)
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Gap:  100,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	})

	plan := m.layoutPlan
	if got, want := plan.output, image.Rect(0, 0, 16, 1); got != want {
		t.Fatalf("output rect = %v, want %v", got, want)
	}
	if got, want := findLeaf(t, plan, "", ui.LayoutTypeInput).outer,
		image.Rect(0, 1, 16, 2); got != want {
		t.Fatalf("input rect = %v, want %v", got, want)
	}
	assertExactBlock(t, m.View().Content, 16, 2)
}

func TestHorizontalPaneBorderKeepsFullContentWidth(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 4)
	addPane(t, m, "chat", "12345678901234567890", "second")
	setLayout(m, ui.LayoutNode{
		Type:   ui.LayoutTypePane,
		Name:   "chat",
		Border: ui.PaneBorderHorizontal,
	})

	plan := m.layoutPlan
	pane := findLeaf(t, plan, ui.LayoutTypePane, "chat")
	if got, want := pane.content, image.Rect(0, 1, 20, 3); got != want {
		t.Fatalf("horizontal-border content = %v, want %v", got, want)
	}
	rows := assertExactBlock(t, m.View().Content, 20, 4)
	plain := make([]string, len(rows))
	for i, row := range rows {
		plain[i] = ansi.Strip(row)
	}
	if !strings.Contains(plain[0], " chat ") || strings.ContainsAny(plain[0], "┌┐") {
		t.Fatalf("header = %q, want titled horizontal rule without corners", plain[0])
	}
	if plain[1] != "12345678901234567890" || !strings.HasPrefix(plain[2], "second") {
		t.Fatalf("content rows = %q, want full twenty-cell width", plain[1:3])
	}
	if plain[3] != strings.Repeat("─", 20) {
		t.Fatalf("closing rule = %q", plain[3])
	}
}

func TestPaneBorderEdgesAreLogicalTrackMinima(t *testing.T) {
	tests := []struct {
		name   string
		root   string
		border ui.PaneBorder
		want   int
	}{
		{name: "full border height", root: ui.LayoutTypeColumn, want: 2},
		{name: "full border width", root: ui.LayoutTypeRow, want: 2},
		{name: "horizontal border height", root: ui.LayoutTypeColumn, border: ui.PaneBorderHorizontal, want: 2},
		{name: "horizontal border has no width minimum", root: ui.LayoutTypeRow, border: ui.PaneBorderHorizontal, want: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 10, 10)
			addPane(t, m, "chat")
			setLayout(m, ui.LayoutNode{
				Type: test.root,
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(1), Border: test.border},
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
				},
			})

			pane := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat")
			got := pane.outer.Dy()
			if test.root == ui.LayoutTypeRow {
				got = pane.outer.Dx()
			}
			if got != test.want {
				t.Fatalf("pane track = %d, want %d", got, test.want)
			}
		})
	}
}

func TestExplicitMaximumCanClipPaneBordersWithoutFallingBackParent(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 10)
	addPane(t, m, "chat")
	one := 1
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(1), MaxSize: &one},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
		},
	})

	plan := m.layoutPlan
	pane := findLeaf(t, plan, ui.LayoutTypePane, "chat")
	if pane.outer.Dy() != 1 {
		t.Fatalf("pane height = %d, want explicit maximum 1", pane.outer.Dy())
	}
	if plan.output != image.Rect(0, 1, 20, 10) {
		t.Fatalf("output rect = %v, want remaining nine rows", plan.output)
	}
}

func TestTinyFallbackStillRespectsHardMaximum(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 10)
	addPane(t, m, "chat")
	one := 1
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Gap:  20,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "chat", MaxSize: &one},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
		},
	})

	plan := m.layoutPlan
	pane := findLeaf(t, plan, ui.LayoutTypePane, "chat")
	if pane.outer.Dy() != 1 {
		t.Fatalf("fallback pane height = %d, want hard maximum 1", pane.outer.Dy())
	}
	if plan.output != image.Rect(0, 1, 20, 10) {
		t.Fatalf("fallback output rect = %v, want remaining nine rows", plan.output)
	}
}

func TestNestedMinimumIncludesGapsAndSharedBorderSeams(t *testing.T) {
	for _, test := range []struct {
		name string
		gap  int
		want int
	}{
		{name: "shared seam", gap: 0, want: 3},
		{name: "explicit gap", gap: 2, want: 6},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 10)
			addPane(t, m, "one")
			addPane(t, m, "two")
			setLayout(m, ui.LayoutNode{
				Type: ui.LayoutTypeColumn,
				Children: []ui.LayoutNode{
					{
						Type: ui.LayoutTypeColumn,
						Size: ui.Cells(1),
						Gap:  test.gap,
						Children: []ui.LayoutNode{
							{Type: ui.LayoutTypePane, Name: "one"},
							{Type: ui.LayoutTypePane, Name: "two"},
						},
					},
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
				},
			})

			if got := m.layoutPlan.output.Min.Y; got != test.want {
				t.Fatalf("output starts at row %d, want nested minimum %d", got, test.want)
			}
		})
	}
}

func TestPaneBordersOwnFourEdgesAndMergeNestedJunctions(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 8)
	for _, name := range []string{"west", "north", "south"} {
		addPane(t, m, name)
	}
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeRow,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "west"},
			{
				Type: ui.LayoutTypeColumn,
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: "north"},
					{Type: ui.LayoutTypePane, Name: "south"},
				},
			},
		},
	})

	rows := assertExactBlock(t, m.View().Content, 20, 8)
	plain := make([][]rune, len(rows))
	for i, row := range rows {
		plain[i] = []rune(ansi.Strip(row))
	}
	if plain[0][0] != '┌' || plain[0][10] != '┬' || plain[0][19] != '┐' {
		t.Fatalf("top border junctions = %q", string(plain[0]))
	}
	if plain[4][10] != '├' || plain[4][19] != '┤' {
		t.Fatalf("nested shared boundary = %q, want left and right T junctions", string(plain[4]))
	}
	if plain[7][0] != '└' || plain[7][10] != '┴' || plain[7][19] != '┘' {
		t.Fatalf("bottom border junctions = %q", string(plain[7]))
	}
	west := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "west")
	if got, want := west.content, image.Rect(1, 1, 10, 7); got != want {
		t.Fatalf("west content = %v, want %v", got, want)
	}
}

func TestPaneTitleClipsWideTextAndVisualizesControlsInsideCorners(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 12, 4)
	addPane(t, m, "map")
	title := "界界界界界界\nignored"
	setLayout(m, ui.LayoutNode{
		Type:  ui.LayoutTypePane,
		Name:  "map",
		Title: &title,
	})

	rows := assertExactBlock(t, m.View().Content, 12, 4)
	top := []rune(ansi.Strip(rows[0]))
	if top[0] != '┌' || top[len(top)-1] != '┐' {
		t.Fatalf("wide clipped title overwrote pane corners: %q", string(top))
	}
	if strings.Contains(string(top), "\n") {
		t.Fatalf("title injected a physical newline: %q", string(top))
	}
}

func TestSearchUsesTheSameResolvedOutputRectangleAsView(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 16)), 40, 16)
	if got := m.layoutPlan.output.Dy(); got != 13 {
		t.Fatalf("normal output height = %d, want 13", got)
	}

	next, _ := m.Update(ui.SearchOptions{})
	m = next.(*model)
	plan := m.layoutPlan
	if got := plan.output.Dy(); got != 10 {
		t.Fatalf("search output height = %d, want 10", got)
	}
	if got := len(strings.Split(m.output.view(), "\n")); got != plan.output.Dy() {
		t.Fatalf("output window height = %d, want resolved output height %d", got, plan.output.Dy())
	}
	assertExactBlock(t, m.View().Content, 40, 16)
}

func TestContainerDividersDrawBetweenActiveChildren(t *testing.T) {
	noTitle := ""
	band := func(hideSocial bool) ui.LayoutNode {
		return ui.LayoutNode{
			Type: ui.LayoutTypeColumn,
			Children: []ui.LayoutNode{
				{
					Type: ui.LayoutTypeRow, Dividers: true, Size: ui.Cells(4),
					Children: []ui.LayoutNode{
						{Type: ui.LayoutTypePane, Name: "social", Size: ui.Fraction(2),
							Border: ui.PaneBorderHorizontal, Title: &noTitle, Hidden: hideSocial},
						{Type: ui.LayoutTypePane, Name: "map", Size: ui.Fraction(1),
							Border: ui.PaneBorderHorizontal, Title: &noTitle},
					},
				},
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			},
		}
	}

	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 21, 8)
	addPane(t, m, "social")
	addPane(t, m, "map")
	setLayout(m, band(false))

	plan := m.layoutPlan
	social := findLeaf(t, plan, ui.LayoutTypePane, "social")
	mapLeaf := findLeaf(t, plan, ui.LayoutTypePane, "map")
	if social.outer != image.Rect(0, 0, 13, 4) || mapLeaf.outer != image.Rect(14, 0, 21, 4) {
		t.Fatalf("band rects = %v and %v, want the divider cell between x=13 and x=14",
			social.outer, mapLeaf.outer)
	}

	rows := assertExactBlock(t, m.View().Content, 21, 8)
	plain := make([][]rune, len(rows))
	for i, row := range rows {
		plain[i] = []rune(ansi.Strip(row))
	}
	if plain[0][0] != '─' || plain[0][20] != '─' {
		t.Fatalf("horizontal panes grew outer walls: %q", string(plain[0]))
	}
	if plain[0][13] != '┬' || plain[1][13] != '│' || plain[2][13] != '│' || plain[3][13] != '┴' {
		t.Fatalf("divider column = %q and %q, want tee, bar, bar, tee at x=13",
			string(plain[0]), string(plain[3]))
	}

	setLayout(m, band(true))
	rows = assertExactBlock(t, m.View().Content, 21, 8)
	for i, row := range rows {
		if strings.ContainsRune(ansi.Strip(row), '│') {
			t.Fatalf("row %d still draws a divider with one active child: %q", i, row)
		}
	}
}

func TestContainerDividersReuseBorderedPaneSeams(t *testing.T) {
	noTitle := ""
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 6)
	addPane(t, m, "left")
	addPane(t, m, "right")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeRow, Dividers: true,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "left", Title: &noTitle},
			{Type: ui.LayoutTypePane, Name: "right", Title: &noTitle},
		},
	})

	plan := m.layoutPlan
	left := findLeaf(t, plan, ui.LayoutTypePane, "left")
	right := findLeaf(t, plan, ui.LayoutTypePane, "right")
	if left.outer != image.Rect(0, 0, 11, 6) || right.outer != image.Rect(10, 0, 20, 6) {
		t.Fatalf("pane rects = %v and %v, want one shared boundary at x=10", left.outer, right.outer)
	}

	rows := assertExactBlock(t, m.View().Content, 20, 6)
	middle := []rune(ansi.Strip(rows[2]))
	for _, x := range []int{0, 10, 19} {
		if middle[x] != '│' {
			t.Fatalf("middle row = %q, want vertical rule at x=%d", string(middle), x)
		}
	}
	if middle[9] == '│' || middle[11] == '│' {
		t.Fatalf("divider added walls beside the shared seam: %q", string(middle))
	}
}

func TestColumnDividerDrawsInsideDeclaredGap(t *testing.T) {
	noTitle := ""
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 15, 9)
	addPane(t, m, "north")
	addPane(t, m, "south")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn, Dividers: true, Gap: 3,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "north", Border: ui.PaneBorderNone, Title: &noTitle},
			{Type: ui.LayoutTypePane, Name: "south", Border: ui.PaneBorderNone, Title: &noTitle},
		},
	})

	plan := m.layoutPlan
	north := findLeaf(t, plan, ui.LayoutTypePane, "north")
	south := findLeaf(t, plan, ui.LayoutTypePane, "south")
	if north.outer != image.Rect(0, 0, 15, 3) || south.outer != image.Rect(0, 6, 15, 9) {
		t.Fatalf("pane rects = %v and %v, want a three-row gap", north.outer, south.outer)
	}

	rows := assertExactBlock(t, m.View().Content, 15, 9)
	if got := ansi.Strip(rows[4]); got != strings.Repeat("─", 15) {
		t.Fatalf("middle gap row = %q, want divider", got)
	}
	if strings.ContainsRune(ansi.Strip(rows[3]), '─') || strings.ContainsRune(ansi.Strip(rows[5]), '─') {
		t.Fatalf("divider escaped the center of its gap: %q / %q", rows[3], rows[5])
	}
}

func TestDividerContainerPropagatesItsContinuousBorder(t *testing.T) {
	noTitle := ""
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 20, 8)
	for _, name := range []string{"left", "right", "bottom"} {
		addPane(t, m, name)
	}
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{
				Type: ui.LayoutTypeRow, Dividers: true,
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: "left", Border: ui.PaneBorderHorizontal, Title: &noTitle},
					{Type: ui.LayoutTypePane, Name: "right", Border: ui.PaneBorderHorizontal, Title: &noTitle},
				},
			},
			{Type: ui.LayoutTypePane, Name: "bottom", Title: &noTitle},
		},
	})

	plan := m.layoutPlan
	left := findLeaf(t, plan, ui.LayoutTypePane, "left")
	bottom := findLeaf(t, plan, ui.LayoutTypePane, "bottom")
	if left.outer.Max.Y != bottom.outer.Min.Y+1 {
		t.Fatalf("nested seam does not overlap: top ends at %d, bottom starts at %d",
			left.outer.Max.Y, bottom.outer.Min.Y)
	}

	rows := assertExactBlock(t, m.View().Content, 20, 8)
	seam := ansi.Strip(rows[bottom.outer.Min.Y])
	if strings.Count(seam, "─") < 17 {
		t.Fatalf("nested seam is not continuous: %q", seam)
	}
}

// TestDividerJoinsBordersAndSeparatorsAboveAndBelow covers the user-visible
// gap where a row divider stopped one cell short of the pane border above it
// and the separator below it instead of meeting them with tees.
func TestDividerJoinsBordersAndSeparatorsAboveAndBelow(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 21, 12)
	addPane(t, m, "chat")
	addPane(t, m, "group")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(4)},
			{
				Type:     ui.LayoutTypeRow,
				Dividers: true,
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
					{Type: ui.LayoutTypePane, Name: "group", Border: ui.PaneBorderNone},
				},
			},
			{Type: ui.LayoutTypeSeparator, Size: ui.AutoSize()},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	})

	plan := m.layoutPlan
	separator := findLeaf(t, plan, "", ui.LayoutTypeSeparator)
	if separator.outer != image.Rect(0, 8, 21, 9) || !separator.content.Empty() {
		t.Fatalf("separator outer=%v content=%v, want row 8 drawn by the border grid", separator.outer, separator.content)
	}

	rows := assertExactBlock(t, m.View().Content, 21, 12)
	plain := make([][]rune, len(rows))
	for i, row := range rows {
		plain[i] = []rune(ansi.Strip(row))
	}
	if plain[3][0] != '└' || plain[3][10] != '┬' || plain[3][20] != '┘' {
		t.Fatalf("chat bottom border = %q, want the divider to meet it with a tee", string(plain[3]))
	}
	for y := 4; y < 8; y++ {
		if plain[y][10] != '│' {
			t.Fatalf("row %d = %q, want the divider bar at x=10", y, string(plain[y]))
		}
	}
	if plain[8][0] != '─' || plain[8][10] != '┴' || plain[8][20] != '─' {
		t.Fatalf("separator row = %q, want the divider to meet it with a tee", string(plain[8]))
	}
}

// TestSeparatorDoesNotTeeIntoPaneCornersBelow keeps a rule that merely
// touches a pane corner from joining it: the corner belongs to the pane.
func TestSeparatorDoesNotTeeIntoPaneCornersBelow(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 12, 8)
	addPane(t, m, "map")
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeSeparator, Size: ui.AutoSize()},
			{Type: ui.LayoutTypePane, Name: "map", Size: ui.Cells(4)},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	})

	rows := assertExactBlock(t, m.View().Content, 12, 8)
	top := []rune(ansi.Strip(rows[0]))
	paneTop := []rune(ansi.Strip(rows[1]))
	if string(top) != strings.Repeat("─", 12) {
		t.Fatalf("separator row = %q, want a plain rule with no tees", string(top))
	}
	if paneTop[0] != '┌' || paneTop[11] != '┐' {
		t.Fatalf("pane top border = %q, want its own corners", string(paneTop))
	}
}

// TestSeparatorInsideRowKeepsWidgetRendering: a separator placed by a row
// has no horizontal rule to contribute, so it stays a widget.
func TestSeparatorInsideRowKeepsWidgetRendering(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 8)), 12, 4)
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{
				Type: ui.LayoutTypeRow,
				Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
					{Type: ui.LayoutTypeSeparator, Size: ui.Cells(1)},
				},
			},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		},
	})
	separator := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeSeparator)
	if want := image.Rect(11, 0, 12, 1); separator.content != want {
		t.Fatalf("row separator content=%v, want %v for widget rendering", separator.content, want)
	}
	rows := assertExactBlock(t, m.View().Content, 12, 4)
	if got := ansi.Strip(rows[0]); got != strings.Repeat(" ", 11)+"─" {
		t.Fatalf("row separator rendered %q, want a rule in the final cell", got)
	}
}

// TestBarNameDoesNotReplaceBuiltinWidget verifies that bar and built-in names
// belong to independent namespaces.
func TestBarNameDoesNotReplaceBuiltinWidget(t *testing.T) {
	m := newTestModel(t)
	inputWidget := m.input

	next, _ := m.Update(updateBarsMsg{"input": {Left: "hijack"}})
	m = next.(*model)

	if m.input != inputWidget {
		t.Fatal("bar named \"input\" replaced the input widget")
	}
	if _, exists := m.bars["input"]; !exists {
		t.Fatal("bar named \"input\" was not retained in its own namespace")
	}

	next, _ = m.Update(updateBarsMsg{})
	m = next.(*model)

	if m.input != inputWidget {
		t.Fatal("removing the colliding bar deleted the input widget")
	}
}

func TestSeparatorLeavesKeepCharactersAndShareBorderStyle(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 16))
	m.styles.paneBorder = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	m = resizeModel(t, m, 40, 12)

	// Exercise a custom rule, a standalone default rule inside a row, and
	// a default rule owned by the border grid. No input rules can mask them.
	next, _ := m.Update(normalized(ui.LayoutTree{Root: ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeSeparator, SeparatorChar: "═", Size: ui.AutoSize()},
			{Type: ui.LayoutTypeRow, Size: ui.Cells(1), Children: []ui.LayoutNode{
				{Type: ui.LayoutTypeSeparator},
			}},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypeSeparator, Size: ui.AutoSize()},
		},
	}}))
	m = next.(*model)

	rows := assertExactBlock(t, m.View().Content, m.width, m.height)
	expected := styledCell(m.styles.paneBorder.Render("─"))
	for _, row := range []int{0, 1, m.height - 1} {
		char := "─"
		if row == 0 {
			char = "═"
		}
		if got := ansi.Strip(rows[row]); got != strings.Repeat(char, m.width) {
			t.Fatalf("row %d = %q, want an independent %s separator", row, got, char)
		}
		for x := range m.width {
			cell := m.canvas.CellAt(x, row)
			if cell == nil || !cell.Style.Equal(&expected.Style) {
				t.Fatalf("separator cell (%d,%d) does not use the configured border style", x, row)
			}
		}
	}
}

// The separator's contract: anything that is not exactly one display cell
// falls back to the default so the rule always spans its assigned width.
func TestSeparatorChar(t *testing.T) {
	cases := []struct {
		name  string
		char  string
		width int
		want  string
	}{
		{"default", "", 5, "─────"},
		{"double rule", "═", 5, "═════"},
		{"ascii equals", "=", 3, "==="},
		{"wide char falls back", "全", 4, "────"},
		{"multi-char falls back", "==", 4, "────"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeparator(tc.char, lipgloss.NewStyle())
			s.setSize(tc.width, 1)
			if got := s.view(); got != tc.want {
				t.Errorf("view() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSeparatorUsesSuppliedStyle(t *testing.T) {
	borderStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	s := newSeparator("═", borderStyle)
	s.setSize(3, 1)
	if got, want := s.view(), borderStyle.Render("═══"); got != want {
		t.Fatalf("view() = %q, want supplied style %q", got, want)
	}
}
