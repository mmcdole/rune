package tui

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/ui"
)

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

func TestContainedInputSharesBordersAndUsesAssignedHeight(t *testing.T) {
	for _, border := range []ui.PaneBorder{ui.PaneBorderNone, ui.PaneBorderHorizontal, ui.PaneBorderFull} {
		for _, height := range []int{3, 5} {
			t.Run(fmt.Sprintf("%s/%d", border, height), func(t *testing.T) {
				m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 32, 10)
				setLayout(m, containedInputLayout(border, ui.Cells(height), 0))
				input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
				output := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, ui.OutputPaneName)
				if border != ui.PaneBorderNone && output.outer.Max.Y-1 != input.outer.Min.Y {
					t.Fatalf("output and input have separate borders: %v %v", output.outer, input.outer)
				}
				if m.layoutPlan.output.Dx() != input.content.Dx() {
					t.Fatalf("output/input content widths differ: %v %v", output.content, input.content)
				}
				rows := strings.Split(ansi.Strip(m.View().Content), "\n")
				for y, row := range rows {
					if strings.Contains(row, "││") {
						t.Fatalf("doubled divider at row %d: %q", y, row)
					}
				}
				left, right := input.content.Min.X-1, input.content.Max.X
				top, bottom := []rune(rows[input.outer.Min.Y]), []rune(rows[9])
				if top[left] != '├' || top[right] != '┤' || bottom[left] != '└' || bottom[right] != '┘' {
					t.Fatalf("input rules do not meet side dividers:\n%s", strings.Join(rows, "\n"))
				}
			})
		}
	}
}

func TestContainedPickerBordersUseColumnBoundary(t *testing.T) {
	for _, inline := range []bool{false, true} {
		for _, gap := range []int{0, 2} {
			t.Run(fmt.Sprintf("inline=%t/gap=%d", inline, gap), func(t *testing.T) {
				m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 24)
				setLayout(m, containedInputLayout(ui.PaneBorderFull, ui.AutoSize(), gap))
				m.Update(ui.PickerOptions{Title: "Aliases", Inline: inline, Items: []ui.PickerItem{{Text: "north"}, {Text: "south"}}})
				input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
				rows := strings.Split(ansi.Strip(m.View().Content), "\n")
				// Results share one separator with the query field below them.
				pickerBottom := input.content.Max.Y - 2
				for y := input.content.Min.Y; y < pickerBottom; y++ {
					row := []rune(rows[y])
					for _, x := range []int{input.outer.Min.X, input.outer.Max.X - 1} {
						shared := x < input.content.Min.X || x >= input.content.Max.X
						if shared && row[x] != '│' {
							t.Fatalf("missing column edge at (%d,%d): %q", x, y, rows[y])
						}
					}
					for _, x := range []int{input.content.Min.X, input.content.Max.X - 1} {
						if x > input.outer.Min.X && x < input.outer.Max.X-1 && row[x] == '│' {
							t.Fatalf("inset picker border at (%d,%d): %q", x, y, rows[y])
						}
					}
				}
				bottom := []rune(rows[pickerBottom])
				left, right := '─', '─'
				if input.content.Min.X > input.outer.Min.X {
					left = '├'
				}
				if input.content.Max.X < input.outer.Max.X {
					right = '┤'
				}
				if bottom[input.outer.Min.X] != left || bottom[input.outer.Max.X-1] != right {
					t.Fatalf("picker bottom does not join column edges: %q", rows[pickerBottom])
				}
			})
		}
	}
}

func TestInputResultsWithoutLeftNeighborHaveNoLeftWall(t *testing.T) {
	for _, mode := range []string{"modal", "inline", "search"} {
		m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 90, 24)
		setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeRow, Dividers: true, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeColumn, Size: ui.Fraction(2), Children: []ui.LayoutNode{
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
				{Type: ui.LayoutTypeInput},
			}},
			{Type: ui.LayoutTypePane, Name: "sidebar"},
		}})
		if mode == "search" {
			m.Update(ui.SearchOptions{Query: "north"})
		} else {
			m.Update(ui.PickerOptions{Title: "History", Inline: mode == "inline", Items: []ui.PickerItem{{Text: "north"}, {Text: "south"}}})
		}
		input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
		rows := strings.Split(ansi.Strip(m.View().Content), "\n")
		for y := input.content.Min.Y + 1; y < input.content.Max.Y-1; y++ {
			row := []rune(rows[y])
			if row[0] == '│' || row[0] == '└' || row[0] == '├' {
				t.Fatalf("picker introduced a left wall: %q", rows[y])
			}
			if got := row[input.outer.Max.X-1]; got != '│' && got != '┤' {
				t.Fatalf("sidebar divider interrupted: %q", rows[y])
			}
		}
		label := "History: "
		if mode == "search" {
			label = "Search: "
		}
		if mode != "inline" && !strings.HasPrefix(rows[input.content.Max.Y-1], label) {
			t.Fatalf("filter is not at the bottom: %q", rows)
		}
	}
}

func TestNestedConstrainedInputDoesNotShareItsEditableRow(t *testing.T) {
	for _, height := range []int{1, 2, 3} {
		m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 30, 10)
		setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
				{Type: ui.LayoutTypeInput, Size: ui.Cells(height)},
			}},
			{Type: ui.LayoutTypePane, Name: "below", Size: ui.Cells(3)},
		}})
		m.Update(setInputMsg{text: "EDIT"})
		if !strings.Contains(ansi.Strip(m.View().Content), "EDIT") {
			t.Fatalf("height %d: neighboring border erased input:\n%s", height, ansi.Strip(m.View().Content))
		}
	}
}

func TestStaggeredBandsAndInputJoinDividers(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 24)
	setLayout(m, staggeredLayout())
	input := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	points := map[image.Point]string{
		image.Pt(12, 6): "┴", // Upper divider terminates on band separator.
		image.Pt(16, 6): "┬", // Lower divider starts on band separator.
		image.Pt(input.outer.Min.X-1, input.outer.Min.Y): "├",
		image.Pt(input.outer.Max.X, input.outer.Min.Y):   "┤",
	}
	rows := assertExactBlock(t, m.View().Content, 80, 24)
	for point, want := range points {
		if got := string([]rune(ansi.Strip(rows[point.Y]))[point.X]); got != want {
			t.Errorf("junction %v = %q, want %q", point, got, want)
		}
	}
}

func TestTitleCannotCoverStaggeredJunction(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 30, 14)
	title, none := strings.Repeat("title", 20), ""
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypeRow, Size: ui.Cells(5), Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "left", Title: &none},
			{Type: ui.LayoutTypePane, Name: "right", Title: &none},
		}},
		{Type: ui.LayoutTypePane, Name: "bottom", Title: &title},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	left := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "left")
	bottom := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "bottom")
	row := []rune(ansi.Strip(strings.Split(m.View().Content, "\n")[bottom.outer.Min.Y]))
	if got := row[left.outer.Max.X-1]; got != '┴' {
		t.Fatalf("title covered junction: %q", string(row))
	}
}

func TestOutputTitleDefaultsToEmpty(t *testing.T) {
	custom, empty := "Custom output", ""
	for _, border := range []ui.PaneBorder{ui.PaneBorderFull, ui.PaneBorderHorizontal} {
		for _, tc := range []struct {
			name  string
			title *string
			want  string
		}{
			{"default", nil, ""},
			{"explicit", &custom, custom},
			{"empty", &empty, ""},
		} {
			t.Run(string(border)+"/"+tc.name, func(t *testing.T) {
				m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 40, 10)
				setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: border, Title: tc.title},
					{Type: ui.LayoutTypeInput},
				}})
				check := func() {
					t.Helper()
					row := ansi.Strip(strings.Split(m.View().Content, "\n")[0])
					if got := strings.Trim(row, "─┌┐ "); got != tc.want {
						t.Fatalf("header text = %q, want %q", got, tc.want)
					}
				}
				check()
				m.output.write(strings.Repeat("line\n", 30))
				m.output.scrollToTop()
				m.output.write("new line")
				check()
			})
		}
	}
}

func TestShortPaneTitlesPreserveRemainingTopBorder(t *testing.T) {
	for _, border := range []ui.PaneBorder{ui.PaneBorderFull, ui.PaneBorderHorizontal} {
		m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 40, 10)
		setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeRow, Dividers: true, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "social", Border: border},
			{Type: ui.LayoutTypePane, Name: "map", Border: border},
		}})
		row := []rune(ansi.Strip(strings.Split(m.View().Content, "\n")[0]))
		for _, name := range []string{"social", "map"} {
			leaf := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, name)
			if got := row[leaf.outer.Max.X-2]; got != '─' {
				t.Fatalf("%s %s erased top border: %q", border, name, string(row))
			}
		}
	}
}

func TestFixedNestedBordersShareBoundary(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 30, 11)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypeRow, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
				{Type: ui.LayoutTypePane, Name: "a", Size: ui.Cells(4)},
				{Type: ui.LayoutTypePane, Name: "b", Size: ui.Cells(5)},
			}},
			{Type: ui.LayoutTypePane, Name: "c"},
		}},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	plan := m.layoutPlan
	a := findLeaf(t, plan, ui.LayoutTypePane, "a")
	c := findLeaf(t, plan, ui.LayoutTypePane, "c")
	if a.outer.Max.X-1 != c.outer.Min.X {
		t.Fatalf("nested panes do not share boundary: a=%v c=%v", a.outer, c.outer)
	}
}

func TestInputBorderModesAndExpandedRestore(t *testing.T) {
	cases := []struct {
		border     ui.InputBorder
		wantHeight int
		wantEdges  borderEdges
	}{
		{border: "", wantHeight: 3, wantEdges: borderTop | borderBottom},
		{border: ui.InputBorderHorizontal, wantHeight: 3, wantEdges: borderTop | borderBottom},
		{border: ui.InputBorderTop, wantHeight: 2, wantEdges: borderTop},
		{border: ui.InputBorderBottom, wantHeight: 2, wantEdges: borderBottom},
		{border: ui.InputBorderNone, wantHeight: 1, wantEdges: 0},
	}

	for _, tc := range cases {
		t.Run(string(tc.border), func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 50, 12)
			setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
				{Type: ui.LayoutTypeInput, Size: ui.AutoSize(), InputBorder: tc.border},
			}})
			leaf := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
			if leaf.outer.Dy() != tc.wantHeight || leaf.content.Dy() != 1 || leaf.edges != tc.wantEdges {
				t.Fatalf("normal mode border=%q: outer=%d content=%d edges=%v, want outer=%d content=1 edges=%v",
					tc.border, leaf.outer.Dy(), leaf.content.Dy(), leaf.edges, tc.wantHeight, tc.wantEdges)
			}
		})
	}

	// border="none" restores horizontal borders while draft editor, search, or
	// picker are active, then collapses back to 1 borderless row on exit.
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 60, 16)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize(), InputBorder: ui.InputBorderNone},
	}})

	// Draft editor restores top + bottom borders with mode labels.
	m.Update(setInputMsg{text: "one\ntwo"})
	leaf := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if leaf.edges != borderTop|borderBottom {
		t.Fatalf("draft editor edges = %v, want top|bottom", leaf.edges)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "VERBATIM · 2 lines") {
		t.Fatalf("draft editor missing border header label:\n%s", ansi.Strip(m.View().Content))
	}

	// Exiting draft editor returns to 1 borderless row.
	m.Update(setInputMsg{text: ""})
	m.input.reset()
	m.applyLayout()
	leaf = findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if leaf.outer.Dy() != 1 || leaf.edges != 0 {
		t.Fatalf("after draft exit: outer=%d edges=%v, want outer=1 edges=0", leaf.outer.Dy(), leaf.edges)
	}

	// Search overlay restores top + bottom borders.
	m.output.write("find me")
	m.Update(ui.SearchOptions{Query: "find"})
	leaf = findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if leaf.edges != borderTop|borderBottom {
		t.Fatalf("search overlay edges = %v, want top|bottom", leaf.edges)
	}
	m.input.closeSearchIfOpen()
	m.applyLayout()
	leaf = findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if leaf.outer.Dy() != 1 || leaf.edges != 0 {
		t.Fatalf("after search close: outer=%d edges=%v, want outer=1 edges=0", leaf.outer.Dy(), leaf.edges)
	}

	// Picker overlay restores top + bottom borders.
	m.Update(ui.PickerOptions{Title: "History", Items: []ui.PickerItem{{Text: "north"}, {Text: "south"}}})
	leaf = findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if leaf.edges != borderTop|borderBottom {
		t.Fatalf("picker overlay edges = %v, want top|bottom", leaf.edges)
	}
	m.input.closePickerIfOpen()
	m.applyLayout()
	leaf = findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if leaf.outer.Dy() != 1 || leaf.edges != 0 {
		t.Fatalf("after picker close: outer=%d edges=%v, want outer=1 edges=0", leaf.outer.Dy(), leaf.edges)
	}

	// Replacing layout without border resets back to default horizontal borders.
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	leaf = findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	if leaf.outer.Dy() != 3 || leaf.edges != borderTop|borderBottom {
		t.Fatalf("after reset layout: outer=%d edges=%v, want outer=3 edges=top|bottom", leaf.outer.Dy(), leaf.edges)
	}
}
