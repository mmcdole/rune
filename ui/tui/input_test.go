package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

func newTestInput(width int) *inputField {
	styles := defaultStyles()
	in := newInputField(styles, newSearch(newScrollback(100), styles))
	in.setSize(width, in.measureHeight(width, ui.MaxLayoutCells))
	return in
}

func TestModalPickerShowsResultsAboveItsQueryField(t *testing.T) {
	in := newTestInput(40)
	in.setValue("unfinished command")
	in.showPicker(ui.PickerOptions{Title: "Aliases", Items: []ui.PickerItem{{Text: "north"}, {Text: "south"}}})
	in.setSize(40, in.measureHeight(in.width, 1<<14)+2)
	plan := in.layout(40, in.height)
	rows := strings.Split(text.StripANSI(in.view()), "\n")
	if len(rows) != in.height || !strings.Contains(rows[0], "north") || !strings.Contains(rows[in.height-1], "Aliases: █") {
		t.Fatalf("picker placement changed: %q", rows)
	}
	if row := in.separatorRow(40, in.height); row != plan.results.Max.Y {
		t.Fatalf("picker separator disagrees with content geometry: %d, %+v", row, plan)
	}
	if strings.Contains(in.view(), "─") {
		t.Fatal("content rendered renderer-owned rules")
	}
	if strings.Contains(in.view(), "unfinished command") || strings.Count(in.view(), "█") != 1 {
		t.Fatal("modal picker exposed the inactive command input")
	}
	in.hidePicker()
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))
	if in.value() != "unfinished command" || !strings.Contains(text.StripANSI(in.view()), "unfinished command") {
		t.Fatal("closing picker did not restore the command draft")
	}
}

func inputLabels(in *inputField) string {
	var labels []string
	for _, lbl := range in.labels() {
		labels = append(labels, text.StripANSI(lbl.text))
	}
	return strings.Join(labels, "\n")
}

func TestInputRenderingHonorsAllocation(t *testing.T) {
	for _, mode := range []string{"normal", "draft", "inline", "modal", "search"} {
		t.Run(mode, func(t *testing.T) {
			in := newTestInput(80)
			in.setValue("say 世界")
			if mode == "draft" {
				in.openDraftEditor("say 世界\nsay e\u0301", 0)
			}
			switch mode {
			case "inline", "modal":
				in.showPicker(ui.PickerOptions{Inline: mode == "inline", Items: []ui.PickerItem{{Text: "世界"}}})
			case "search":
				in.showSearch(ui.SearchOptions{Query: "世界"})
			}
			for _, width := range []int{-1, 0, 1, 2, 3, 10, 80} {
				for _, height := range []int{-1, 0, 1, 2, 3, 10} {
					t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
						in.setSize(width, height)
						geometry := in.separatorRow(width, height)
						labels := in.labels()
						if width <= 0 || height <= 0 {
							if view := in.view(); view != "" || geometry != -1 || len(labels) != 0 {
								t.Fatalf("unallocated input drew content=%q, rules=%v, labels=%v", view, geometry, labels)
							}
						} else if rows := len(strings.Split(in.view(), "\n")); rows != height {
							t.Fatalf("rendered %d rows, want allocated height %d", rows, height)
						}
						if (mode != "draft" || width <= 0 || height <= 0) && len(labels) != 0 {
							t.Fatalf("inactive or unallocated draft has labels: %+v", labels)
						}
						for _, lbl := range labels {
							onRule := lbl.position.Y == -1 || lbl.position.Y == height
							if !onRule || lbl.position.X < 0 || lbl.position.X+lipgloss.Width(lbl.text) > width {
								t.Fatalf("label %+v is outside its border", lbl)
							}
						}
					})
				}
			}
		})
	}
}

func TestInputLabelsUseCurrentDraftAfterMeasurement(t *testing.T) {
	in := newTestInput(80)
	in.openDraftEditor("first\nsecond", 0)
	in.setSize(80, in.measureHeight(80, 100))
	in.separatorRow(10, 3)
	if labels := inputLabels(in); !strings.Contains(labels, "2 lines") {
		t.Fatalf("provisional measurement affected final labels: %q", labels)
	}
	in.setValue("first\nsecond\n世界")
	in.separatorRow(3, 1)
	if labels := inputLabels(in); !strings.Contains(labels, "3 lines") {
		t.Fatalf("draft edit left stale labels: %q", labels)
	}
}

func TestDraftEditorMeasurementAndViewDoNotChangeNavigation(t *testing.T) {
	in := newTestInput(40)
	in.setValue(strings.Repeat("a\nb\n", 12))
	in.setSize(40, 7)
	before := in.editor.topRow
	in.measureHeight(5, 24)
	in.separatorRow(5, 24)
	in.labels()
	in.view()
	if in.editor.topRow != before || in.width != 40 || in.height != 7 {
		t.Fatal("measurement or rendering changed applied geometry")
	}
	in.editor.setCursor(0)
	in.view()
	if in.editor.topRow != before {
		t.Fatal("view applied a navigation change")
	}
	in.setSize(40, 7)
	if in.editor.topRow != 0 {
		t.Fatal("setSize did not bring the cursor into view")
	}
}

func TestSearchKeepsCursorVisibleAtNarrowWidths(t *testing.T) {
	for _, width := range []int{1, 3, 4, 5, 10, 40} {
		in := newTestInput(width)
		in.search.open(strings.Repeat("query", 20), searchScope{})
		in.mode = modeSearch
		in.setSize(width, in.measureHeight(in.width, 1<<14))
		view := text.StripANSI(in.view())
		if !strings.Contains(view, "█") {
			t.Errorf("width %d lost search cursor: %q", width, view)
		}
		for _, row := range strings.Split(view, "\n") {
			if lipgloss.Width(row) > width {
				t.Errorf("width %d overflows: %q", width, row)
			}
		}
	}
}

func TestInputViewContainsOnlyEditableContent(t *testing.T) {
	in := newTestInput(40)
	in.setValue("kill goblin")

	rows := strings.Split(in.view(), "\n")
	if len(rows) != 1 {
		t.Fatalf("expected one content row, got %d rows: %q", len(rows), rows)
	}
	if !strings.Contains(rows[0], "kill goblin") {
		t.Errorf("input row should show the typed text, got %q", rows[0])
	}
	if in.measureHeight(in.width, 1<<14) != 1 {
		t.Errorf("measureHeight = %d, want 1", in.measureHeight(in.width, 1<<14))
	}
}

func TestInputValueAndCursorRoundTrip(t *testing.T) {
	in := newTestInput(40)

	in.setValue("hello world")
	if in.value() != "hello world" {
		t.Errorf("value = %q", in.value())
	}
	in.setCursor(5, 0)
	if in.cursor() != 5 {
		t.Errorf("position = %d, want 5", in.cursor())
	}
	in.cursorEnd()
	if in.cursor() != len("hello world") {
		t.Errorf("cursorEnd position = %d, want %d", in.cursor(), len("hello world"))
	}
	in.reset()
	if in.value() != "" {
		t.Errorf("reset should clear, got %q", in.value())
	}
}

func TestInputSetCursorReleasesWholeLineSelection(t *testing.T) {
	in := newTestInput(40)
	in.setValue("north")
	in.selectAll()

	in.setCursor(2, 0)

	if in.selected {
		t.Fatal("moving the cursor left the whole line selected")
	}
	if got := in.value(); got != "north" {
		t.Fatalf("moving the cursor changed input to %q", got)
	}
}

func TestInputSelectionReplacementUsesExactDeleteChords(t *testing.T) {
	tests := []struct {
		name string
		key  tea.KeyPressMsg
		want string
	}{
		{name: "backspace", key: tea.KeyPressMsg{Code: tea.KeyBackspace}, want: ""},
		{name: "delete", key: tea.KeyPressMsg{Code: tea.KeyDelete}, want: ""},
		{name: "shift backspace", key: tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModShift}, want: ""},
		{name: "alt backspace", key: tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt}, want: "north "},
		{name: "shift delete", key: tea.KeyPressMsg{Code: tea.KeyDelete, Mod: tea.ModShift}, want: "north east"},
		{name: "alt delete", key: tea.KeyPressMsg{Code: tea.KeyDelete, Mod: tea.ModAlt}, want: "north east"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInput(40)
			in.setValue("north east")
			in.selectAll()

			in.handleEditKey(tt.key)

			if got := in.value(); got != tt.want {
				t.Fatalf("input value = %q, want %q", got, tt.want)
			}
			if in.selected {
				t.Fatal("editing key left the input selected")
			}
		})
	}
}

func TestInputSelectionStylesTextWithoutFillingRow(t *testing.T) {
	in := newTestInput(40)
	in.setValue("north")
	in.selectAll()

	rows := strings.Split(in.view(), "\n")
	if len(rows) != 1 {
		t.Fatalf("selected input rows = %d, want 1", len(rows))
	}
	selectedText := in.styles.inputSelected.Inline(true).Render("north")
	prefix := in.styles.inputText.Render("> ") + selectedText
	padding := in.width - lipgloss.Width(prefix)
	if padding < 0 {
		t.Fatalf("selected input prefix width = %d, exceeds row width %d",
			lipgloss.Width(prefix), in.width)
	}
	want := prefix + strings.Repeat(" ", padding)
	if rows[0] != want {
		t.Fatalf("selected input row = %q, want exact text and plain padding %q",
			rows[0], want)
	}
	if got := lipgloss.Width(rows[0]); got != in.width {
		t.Fatalf("selected input row width = %d, want %d", got, in.width)
	}
}

func TestInputPickerOverlayGrowsView(t *testing.T) {
	in := newTestInput(40)
	items := []ui.PickerItem{
		{Text: "midgaard", Value: "midgaard"},
		{Text: "arctic", Value: "arctic"},
	}

	in.showPicker(ui.PickerOptions{Title: "Worlds", Items: items})
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))
	if in.measureHeight(in.width, 1<<14) <= 3 {
		t.Error("active picker must add to the preferred height")
	}
	view := text.StripANSI(in.view())
	if !strings.Contains(view, "midgaard") || !strings.Contains(view, "arctic") {
		t.Errorf("picker overlay should list items, got %q", view)
	}
	if !strings.Contains(view, "Worlds") {
		t.Errorf("modal picker should show its title, got %q", view)
	}

	in.hidePicker()
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))
	if in.measureHeight(in.width, 1<<14) != 1 {
		t.Errorf("measureHeight after hide = %d, want 1", in.measureHeight(in.width, 1<<14))
	}
	if strings.Contains(text.StripANSI(in.view()), "midgaard") {
		t.Error("hidden picker must not render")
	}
}

func TestConstrainedPickerKeepsEditableInputVisible(t *testing.T) {
	in := newTestInput(20)
	in.setValue("nor")
	in.showPicker(ui.PickerOptions{
		Inline: true,
		Items:  []ui.PickerItem{{Text: "north", Value: "north"}},
	})

	for _, height := range []int{1, 2} {
		in.setSize(20, height)
		rows := strings.Split(text.StripANSI(in.view()), "\n")
		if len(rows) != height {
			t.Fatalf("height %d rendered %d rows: %q", height, len(rows), rows)
		}
		if !strings.Contains(rows[len(rows)-1], "> nor") {
			t.Fatalf("height %d hid editable input behind picker: %q", height, rows)
		}
		if height == 2 && !strings.Contains(rows[0], "north") {
			t.Fatalf("spare row should show selected completion: %q", rows)
		}
	}
}

func TestConstrainedModalPickerPreservesFocus(t *testing.T) {
	for _, title := range []string{"", "Aliases"} {
		in := newTestInput(30)
		items := make([]ui.PickerItem, 10)
		for n := range items {
			items[n].Text = strings.Repeat("x", n+1)
		}
		in.showPicker(ui.PickerOptions{Title: title, Items: items})
		in.picker.selectUp() // wrap to the last result, outside the initial window
		for _, height := range []int{1, 2, 3, 5, 8} {
			in.setSize(30, height)
			rows := strings.Split(text.StripANSI(in.view()), "\n")
			if len(rows) != height || !strings.Contains(strings.Join(rows, "\n"), "█") {
				t.Fatalf("height %d lost focused query: %q", height, rows)
			}
			if height >= 2 && !strings.Contains(strings.Join(rows, "\n"), "xxxxxxxxxx") {
				t.Fatalf("height %d lost selected result: %q", height, rows)
			}
		}
	}
}

func TestConstrainedSearchKeepsActiveQueryVisible(t *testing.T) {
	in := newTestInput(24)
	in.showSearch(ui.SearchOptions{Query: "thief"})

	for _, height := range []int{1, 2} {
		in.setSize(24, height)
		rows := strings.Split(text.StripANSI(in.view()), "\n")
		if len(rows) != height {
			t.Fatalf("height %d rendered %d rows: %q", height, len(rows), rows)
		}
		if !strings.Contains(rows[len(rows)-1], "Search: thief") {
			t.Fatalf("height %d hid active search query: %q", height, rows)
		}
	}
}

func TestConstrainedDraftEditorKeepsEditableBodyVisible(t *testing.T) {
	in := newTestInput(24)
	in.openDraftEditor("say north\nsay south", 4)
	in.setSize(24, 1)

	rows := strings.Split(text.StripANSI(in.view()), "\n")
	if len(rows) != 1 || !strings.Contains(rows[0], "say north") {
		t.Fatalf("one-row draft editor hid editable body: %q", rows)
	}
}

func TestInputInlinePickerSeedsFilterFromInput(t *testing.T) {
	in := newTestInput(40)
	items := []ui.PickerItem{
		{Text: "connect", Value: "connect"},
		{Text: "disconnect", Value: "disconnect"},
		{Text: "reload", Value: "reload"},
	}

	in.setValue("rel")
	in.showPicker(ui.PickerOptions{Items: items, Inline: true})
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))

	if got := in.picker.query; got != "rel" {
		t.Errorf("inline picker query = %q, want %q", got, "rel")
	}
	sel, ok := in.picker.selectedItem()
	if !ok || sel.Text != "reload" {
		t.Errorf("inline selection = %v (%v), want reload", sel, ok)
	}
	if view := text.StripANSI(in.view()); strings.Contains(view, "disconnect") {
		t.Errorf("non-matching items should be filtered out, got %q", view)
	}

	// Typing more re-filters from the input value.
	in.setValue("re")
	in.picker.filter(in.value())
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))
	view := text.StripANSI(in.view())
	if !strings.Contains(view, "reload") {
		t.Errorf("re-filtered view should keep matches, got %q", view)
	}
}

func TestInputSearchReplacesInactiveCommandField(t *testing.T) {
	buf := newTestBuffer("a thief passes")
	styles := defaultStyles()
	s := newSearch(buf, styles)
	in := newInputField(styles, s)
	in.setValue("COMMAND-DRAFT")
	in.showSearch(ui.SearchOptions{Query: "thief"})
	in.setSize(60, in.measureHeight(60, ui.MaxLayoutCells))

	view := text.StripANSI(in.view())
	if !strings.Contains(view, "Search:") || !strings.Contains(view, "a thief passes") {
		t.Fatalf("search navigator missing from input view:\n%s", view)
	}
	if strings.Contains(view, "COMMAND-DRAFT") {
		t.Fatalf("inactive command field remained visible during search:\n%s", view)
	}
	if got, want := in.measureHeight(in.width, 1<<14), 4; got != want {
		t.Fatalf("measureHeight = %d, want search-only height %d", got, want)
	}
	rows := strings.Split(view, "\n")
	if !strings.HasPrefix(rows[len(rows)-1], "Search: thief") || strings.Count(view, "█") != 1 {
		t.Fatalf("search must have one bottom query field: %q", rows)
	}
	if !strings.Contains(view, "↑ older") || !strings.Contains(view, "1/1") {
		t.Fatalf("search lost help or match count: %q", rows)
	}

	in.hideSearch()
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))
	if view := text.StripANSI(in.view()); !strings.Contains(view, "COMMAND-DRAFT") {
		t.Fatalf("command draft did not return after search closed:\n%s", view)
	}
}

func TestCommandLineScrollsHorizontallyToKeepCursorVisible(t *testing.T) {
	in := newTestInput(10) // "> " leaves 8 text columns
	in.setValue("abcdefghijklmnop")

	visible := func() string { return strings.TrimRight(ansi.Strip(in.view()), " ") }
	if got := visible(); got != "> jklmnop" {
		t.Fatalf("cursor at end shows %q, want the tail", got)
	}
	in.setCursor(12, 0) // still inside the window: it must not move
	if got := visible(); got != "> jklmnop" {
		t.Fatalf("cursor inside window shows %q, want the same window", got)
	}
	in.setCursor(0, 0)
	if got := visible(); got != "> abcdefgh" {
		t.Fatalf("cursor at start shows %q, want the head", got)
	}
	in.setValue("ab")
	if got := visible(); got != "> ab" {
		t.Fatalf("short value shows %q, want no leftover scroll", got)
	}
}

func TestCommandLineLeavesMultilineKeysToTheController(t *testing.T) {
	in := newTestInput(40)
	in.setValue("north")
	for _, key := range []tea.KeyPressMsg{
		{Code: tea.KeyTab}, {Code: tea.KeyUp}, {Code: tea.KeyDown}, {Code: tea.KeyPgUp},
	} {
		if in.handleEditKey(key) {
			t.Fatalf("%s was handled by the command line", key)
		}
	}
	if in.value() != "north" || in.mode == modeDraftEditor {
		t.Fatalf("multiline keys edited the command line: %q", in.value())
	}
}

func TestDeleteWordForward(t *testing.T) {
	in := newTestInput(40)
	in.setValue("cast fire ball")
	in.setCursor(5, 0)
	in.handleEditKey(tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt})
	if got := in.value(); got != "cast ball" {
		t.Fatalf("Alt+D left %q, want %q", got, "cast ball")
	}
}

func TestDraftEditorLabelsPrioritizeEssentialActions(t *testing.T) {
	for _, mode := range []input.SubmissionMode{input.ModeCommand, input.ModeVerbatim} {
		t.Run(mode.String(), func(t *testing.T) {
			in := newTestInput(100)
			in.openDraftEditor("first\nsecond", 0)
			in.setSubmissionMode(mode)
			for _, width := range []int{32, 40, 60, 80, 100} {
				t.Run(fmt.Sprint(width), func(t *testing.T) {
					in.setSize(width, in.measureHeight(width, 100))
					labels := inputLabels(in)
					if !strings.Contains(labels, "Enter ") || !strings.Contains(labels, "Ctrl+J newline") {
						t.Fatalf("essential editing hints missing at width %d: %q", width, labels)
					}
					destination := "Alt+V verbatim"
					if mode == input.ModeVerbatim {
						destination = "Alt+V command"
					}
					if !strings.Contains(labels, destination) {
						t.Fatalf("mode switch missing: %q", labels)
					}
					if width >= 40 && !strings.Contains(labels, "2 lines") {
						t.Fatalf("line count missing: %q", labels)
					}
					if width == 32 && strings.Contains(labels, "2 lines") {
						t.Fatalf("line count crowded out mode switch: %q", labels)
					}
					if width == 100 && !strings.Contains(labels, "Ctrl+E editor") {
						t.Fatalf("available editor hint missing: %q", labels)
					}
					if width == 32 && (strings.Contains(labels, "Ctrl+E") || strings.Contains(labels, "Alt+Enter")) {
						t.Fatalf("secondary hints crowded essential actions: %q", labels)
					}
				})
			}
		})
	}
}

func TestDraftEditorLabelsStayCompleteAndInsideTheirRules(t *testing.T) {
	in := newTestInput(100)
	in.openDraftEditor("first\nsecond", 0)
	complete := map[string]bool{
		"COMMAND": true, "VERBATIM": true, "COMMAND · 2 lines": true, "VERBATIM · 2 lines": true,
		"Alt+V command": true, "Alt+V verbatim": true,
		"Enter run": true, "Enter send": true, "Ctrl+J newline": true,
		"Esc×2 discard": true, "Ctrl+E editor": true,
		"Esc again to discard": true, "Esc to discard": true,
	}
	for _, mode := range []input.SubmissionMode{input.ModeCommand, input.ModeVerbatim} {
		in.setSubmissionMode(mode)
		for _, confirmation := range []bool{false, true} {
			in.discardPending = confirmation
			for width := 1; width <= 120; width++ {
				in.setSize(width, in.measureHeight(width, 100))
				ends := make(map[int]int)
				for _, lbl := range in.labels() {
					if lbl.position.X <= ends[lbl.position.Y] || lbl.position.X+ansi.StringWidth(lbl.text) >= width {
						t.Fatalf("overlapping/outside label at width %d: %+v", width, lbl)
					}
					ends[lbl.position.Y] = lbl.position.X + ansi.StringWidth(lbl.text)
					value := strings.TrimSpace(text.StripANSI(lbl.text))
					if complete[value] {
						continue
					}
					for _, hint := range strings.Split(value, " · ") {
						if !complete[hint] {
							t.Fatalf("incomplete hint at width %d: %q", width, hint)
						}
					}
				}
			}
		}
	}
}
