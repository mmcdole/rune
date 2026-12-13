package tui

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/ui"
)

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
							plan := layoutPlan{terminalHeight: limits.terminal}
							got := plan.leafPreferredHeight(leaf, width)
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
			plan := layoutPlan{terminalHeight: 12}
			measured := &measuringWidget{preferred: func(int) int { return 2 }}
			node := ui.LayoutNode{Type: ui.LayoutTypeBar, Name: "measured", Size: test.size}
			child := &resolvedNode{node: node, widget: measured}
			root := &resolvedNode{
				node:     ui.LayoutNode{Type: ui.LayoutTypeColumn},
				children: []*resolvedNode{child},
			}
			plan.allocateChildren(root, 12, axisVertical, 20)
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
	plan := layoutPlan{terminalHeight: 24}
	if got := plan.preferredHeight(row, 20); got != 3 {
		t.Fatalf("auto row preferred height = %d, want 3", got)
	}
	plan.placeNode(row, image.Rect(0, 0, 20, 3), axisVertical, 0)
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
	plan := layoutPlan{terminalHeight: 24}
	if got := plan.preferredHeight(column, 30); got != 5 {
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

func TestExplicitGapsRemainBetweenOutputAndInput(t *testing.T) {
	for _, gap := range []int{1, 3} {
		m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 60, 20)
		setLayout(m, containedInputLayout(ui.PaneBorderFull, ui.AutoSize(), gap))
		input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
		output := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, ui.OutputPaneName)
		if got := input.outer.Min.Y - output.outer.Max.Y; got != gap {
			t.Fatalf("gap = %d, want %d", got, gap)
		}
	}
}

func TestContainedInputModesPreserveLabelsAndCursor(t *testing.T) {
	for _, mode := range []string{"normal", "draft_editor", "picker", "search"} {
		for _, size := range []image.Point{image.Pt(100, 30), image.Pt(20, 8), image.Pt(3, 3), image.Pt(1, 1)} {
			t.Run(fmt.Sprintf("%s/%dx%d", mode, size.X, size.Y), func(t *testing.T) {
				m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), size.X, size.Y)
				setLayout(m, containedInputLayout(ui.PaneBorderFull, ui.AutoSize(), 0))
				switch mode {
				case "normal":
					m.Update(setInputMsg{text: "north"})
				case "draft_editor":
					m.Update(setInputMsg{text: "first\nsecond"})
				case "picker":
					m.Update(ui.PickerOptions{Title: "Aliases", Items: []ui.PickerItem{{Text: "north"}, {Text: "south"}}})
				case "search":
					m.Update(ui.SearchOptions{Query: "query"})
				}
				input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
				if input.content.Empty() {
					t.Fatal("input content was consumed by borders")
				}
				view := m.View().Content
				assertExactBlock(t, view, size.X, size.Y)
				plain := ansi.Strip(view)
				if (mode == "search" || mode == "picker") && !strings.Contains(plain, "█") {
					t.Fatalf("focused %s cursor missing:\n%s", mode, plain)
				}
				if size.X == 100 {
					var labels []string
					switch mode {
					case "normal":
						labels = []string{"north"}
					case "draft_editor":
						labels = []string{"VERBATIM", "Enter send", "first", "second"}
					case "picker":
						labels = []string{"Aliases:", "north", "south", "> "}
					}
					for _, label := range labels {
						if !strings.Contains(plain, label) {
							t.Errorf("missing %q:\n%s", label, plain)
						}
					}
				}
			})
		}
	}
}

func TestUpdateAppliesGeometryOnce(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 30)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: "probe", Size: ui.Cells(3)},
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	for _, msg := range []tea.Msg{
		tea.WindowSizeMsg{Width: 90, Height: 30},
		updateBarsMsg{"status": {Left: "changed status"}},
		ui.SearchOptions{Query: "test"},
		tea.KeyPressMsg{Code: tea.KeyEsc},
		setInputMsg{text: "first\nsecond"},
	} {
		before := m.layouts
		m.Update(msg)
		m.View()
		if got := m.layouts - before; got != 1 {
			t.Fatalf("%T applied geometry %d times", msg, got)
		}
	}
}

func TestResolveAndViewDoNotResizeWidgets(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 24)
	m.Update(setInputMsg{text: strings.Repeat("a\nb\n", 12)})
	before := m.layoutPlan
	live, count := m.output.live, m.output.newLines
	for range 3 {
		m.resolveLayout()
		m.View()
	}
	if before.leaves[0] != m.layoutPlan.leaves[0] || before.output != m.layoutPlan.output ||
		live != m.output.live || count != m.output.newLines {
		t.Fatal("measurement or rendering changed applied geometry/navigation")
	}
}

func TestAutoPaneMeasuresWrappedContentAndBounds(t *testing.T) {
	for _, test := range []struct{ width, limit, want int }{
		{12, 20, 4}, // 20 cells at inner width 10, plus two border rows.
		{7, 20, 6},
		{7, 4, 4},
	} {
		m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), test.width, 24)
		addPane(t, m, "chat", strings.Repeat("a", 20))
		setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.AutoSize(), MaxSize: &test.limit},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
		}})
		if got := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat").outer.Dy(); got != test.want {
			t.Errorf("width %d, limit %d: auto pane height %d, want %d", test.width, test.limit, got, test.want)
		}
	}
}

func TestSearchToDraftEditorUsesFinalGeometry(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 30)
	m.Update(ui.SearchOptions{Query: "missing"})
	m.Update(setInputMsg{text: "one\ntwo\nthree\nfour\nfive"})
	leaf := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if got, want := leaf.content.Dy(), m.input.measureHeight(leaf.content.Dx(), ui.MaxLayoutCells); got != want {
		t.Fatalf("search -> draft editor allocated height %d, preferred %d", got, want)
	}
}

func TestHorizontalPressureKeepsInputReachable(t *testing.T) {
	for _, width := range []int{100, 40, 3, 1} {
		m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), width, 20)
		setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeRow, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
				{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
			}},
			{Type: ui.LayoutTypePane, Name: "sidebar", Size: ui.Cells(100), Border: ui.PaneBorderNone},
		}})
		leaf := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
		if leaf.outer.Empty() {
			t.Fatalf("input disappeared at width %d", width)
		}
		assertExactBlock(t, m.View().Content, width, 20)
	}
}

func TestOversizedAutoPreferenceUsesAvailableSpace(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 40, 24)
	layout := ui.LayoutTree{Root: ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypeColumn, Size: ui.AutoSize(), Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Cells(ui.MaxLayoutCells), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(ui.MaxLayoutCells), Border: ui.PaneBorderNone},
		}},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}}}
	if _, err := ui.NormalizeLayoutTree(layout); err != nil {
		t.Fatalf("fixture must be a valid layout: %v", err)
	}
	m.Update(normalized(layout))
	input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if input.outer.Max.Y != 24 || input.content.Empty() || m.layoutPlan.output.Empty() {
		t.Fatalf("oversized preference left usable space unallocated: input=%v output=%v", input.outer, m.layoutPlan.output)
	}
}

func TestNestedInputSurvivesConstrainedGeometryInEveryMode(t *testing.T) {
	for _, width := range []int{1, 2, 3, 40, 100} {
		for _, height := range []int{1, 2, 3, 8, 30} {
			for _, mode := range []string{"normal", "draft_editor", "search"} {
				m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), width, height)
				setLayout(m, staggeredLayout())
				switch mode {
				case "normal":
					m.Update(setInputMsg{text: "edit"})
				case "draft_editor":
					m.Update(setInputMsg{text: "one\ntwo\nthree\nfour\nfive"})
				case "search":
					m.Update(ui.SearchOptions{Query: "query"})
				}
				input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
				if input.content.Empty() || !input.content.In(image.Rect(0, 0, width, height)) {
					t.Fatalf("%s at %dx%d: input outside terminal: %v", mode, width, height, input.content)
				}
				view := m.View().Content
				assertExactBlock(t, view, width, height)
				if mode == "search" && !strings.Contains(ansi.Strip(view), "█") {
					t.Fatalf("search at %dx%d lost its cursor: %q", width, height, view)
				}
			}
		}
	}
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

func TestAutoPaneReusesLayoutUntilMeasuredHeightChanges(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 12, 24)
	limit := 4
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: "chat", Size: ui.AutoSize(), MaxSize: &limit},
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	for _, step := range []struct {
		msg     tea.Msg
		height  int
		rebuild bool
	}{
		{paneWriteMsg{name: "chat", text: "one"}, 3, true},
		{paneReplaceMsg{name: "chat", text: "two"}, 3, false},
		{paneReplaceMsg{name: "chat", text: "12345678901"}, 4, true},
		{paneWriteMsg{name: "chat", text: "more"}, 4, false},
		{paneReplaceMsg{name: "chat", text: "short"}, 3, true},
		{paneClearMsg{name: "chat"}, 2, true},
		{paneClearMsg{name: "chat"}, 2, false},
	} {
		before := m.layouts
		m.Update(step.msg)
		if got := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat").outer.Dy(); got != step.height {
			t.Fatalf("%v: height %d, want %d", step.msg, got, step.height)
		}
		if (m.layouts != before) != step.rebuild {
			t.Fatalf("%v: want layout rebuild = %v", step.msg, step.rebuild)
		}
	}
}

func TestNestedAutoPaneMatchesFreshLayout(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 32, 16)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypeRow, Size: ui.AutoSize(), Dividers: true, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "chat"},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
		}},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	for _, msg := range []tea.Msg{
		paneWriteMsg{name: "chat", text: "a longer line that wraps"},
		paneReplaceMsg{name: "chat", text: "a new line that wraps"},
		printLineMsg("one\ntwo"), setPromptMsg("HP>"), setPromptMsg("MP>"),
		commitPromptMsg("MP> go"), setPromptMsg("HP>"), setPromptMsg(""),
		tea.WindowSizeMsg{Width: 8, Height: 3},
		paneClearMsg{name: "chat"}, paneWriteMsg{name: "chat", text: "界界"},
		tea.WindowSizeMsg{Width: 20, Height: 12},
		paneClearMsg{name: ui.OutputPaneName},
	} {
		m.Update(msg)
		view, output := m.View().Content, m.layoutPlan.output
		m.applyLayout()
		m.render()
		if view != m.View().Content || output != m.layoutPlan.output {
			t.Fatalf("%T (%v) differed from a fresh layout", msg, msg)
		}
	}
}
