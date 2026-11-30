package tui

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

func TestDraftEditorNormalizesNewlinesAndPreservesWhitespace(t *testing.T) {
	in := newTestInput(80)
	original := "  first;  \r\n\tsecond\r\n\r\nlast  "
	in.OpenDraftEditor(original, len([]rune(original)))

	want := "  first;  \n\tsecond\n\nlast  "
	if got := in.Value(); got != want {
		t.Fatalf("Value = %q, want %q", got, want)
	}
	if !in.DraftEditorActive() {
		t.Fatal("structured whitespace must activate the draft editor")
	}
	if got, wantCursor := in.Position(), len([]rune(want)); got != wantCursor {
		t.Fatalf("Position = %d, want %d", got, wantCursor)
	}
}

func TestDraftEditorPasteSplicesAtNormalInputCursor(t *testing.T) {
	in := newTestInput(80)
	in.SetValue("prepost")
	in.SetCursor(3)
	in.InsertPaste("  a;\r\n\tb  ")

	want := "pre  a;\n\tb  post"
	if got := in.Value(); got != want {
		t.Fatalf("Value = %q, want %q", got, want)
	}
	if got, wantCursor := in.Position(), len([]rune("pre  a;\n\tb  ")); got != wantCursor {
		t.Fatalf("Position = %d, want %d", got, wantCursor)
	}
}

func TestPlainPasteKeepsNormalInputAndLabels(t *testing.T) {
	in := newTestInput(40)
	in.SetValue("sa")
	in.CursorEnd()
	beforeHeight := in.MeasureHeight(in.width, 1<<14)
	in.InsertPaste("y hello")

	if in.DraftEditorActive() {
		t.Fatal("plain one-line paste should stay on the command line")
	}
	if got := in.Value(); got != "say hello" {
		t.Fatalf("Value = %q, want %q", got, "say hello")
	}
	if got := in.MeasureHeight(in.width, 1<<14); got != beforeHeight || got != 1 {
		t.Fatalf("normal measured height = %d, want unchanged height 3", got)
	}
	view := in.View() + inputLabels(in)
	if strings.Contains(view, "VERBATIM") || strings.Contains(view, "COMMAND") || strings.Contains(view, "Ctrl+Enter") {
		t.Fatalf("normal input gained draft editor artifacts: %q", view)
	}
}

func TestSingleLineTabPasteUsesDraftEditorAndRetainsTab(t *testing.T) {
	in := newTestInput(40)
	in.InsertPaste("left\tright")
	in.SetSize(40, in.MeasureHeight(40, 100))

	if !in.DraftEditorActive() {
		t.Fatal("a tab needs the draft editor to stay visible")
	}
	if got := in.Value(); got != "left\tright" {
		t.Fatalf("Value = %q, want a retained tab", got)
	}
	if !strings.Contains(inputLabels(in), "VERBATIM · 1 line") {
		t.Fatalf("single-line structured draft lacks status: %q", in.View())
	}
}

func TestDraftEditorLocalKeySemantics(t *testing.T) {
	in := newTestInput(50)
	in.OpenDraftEditor("one\ntwo", len([]rune("one\ntwo")))

	for _, msg := range []tea.KeyPressMsg{
		{Code: 'j', Mod: tea.ModCtrl},
		{Code: tea.KeyEnter, Mod: tea.ModCtrl},
		{Code: tea.KeyEnter, Mod: tea.ModShift},
		{Code: tea.KeyKpEnter, Mod: tea.ModCtrl},
	} {
		if in.HandleKey(msg) {
			t.Fatal("newline actions belong to the controller")
		}
	}

	if in.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter}) {
		t.Fatal("plain Enter belongs to the submit controller")
	}
	if in.HandleKey(tea.KeyPressMsg{Code: tea.KeyKpEnter}) {
		t.Fatal("keypad Enter belongs to the submit controller")
	}
	if got := in.Value(); got != "one\ntwo" {
		t.Fatalf("plain Enter mutated draft: %q", got)
	}
	if in.HandleKey(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl}) {
		t.Fatal("Ctrl+E must remain available to the external editor binding")
	}
	if in.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}) {
		t.Fatal("Alt+Enter should remain available as an Lua binding")
	}
	if got := in.Value(); got != "one\ntwo" {
		t.Fatalf("after Alt+Enter Value = %q", got)
	}
}

func TestDraftEditorStaysVerbatimAfterLastStructureDeleted(t *testing.T) {
	in := newTestInput(40)
	in.OpenDraftEditor("north\neast", len([]rune("north\n")))
	in.SetSize(40, in.MeasureHeight(40, 100))

	if !in.HandleKey(tea.KeyPressMsg{Code: tea.KeyBackspace}) {
		t.Fatal("Backspace should be handled locally")
	}
	if !in.DraftEditorActive() {
		t.Fatal("deleting the only newline silently exited verbatim mode")
	}
	if got := in.Value(); got != "northeast" {
		t.Fatalf("Value = %q, want joined verbatim input", got)
	}
	if plain := inputLabels(in); !strings.Contains(plain, "VERBATIM · 1 line") {
		t.Fatalf("sticky verbatim status missing: %q", plain)
	}
}

func TestSetValueAdmitsAndKeepsVerbatimSticky(t *testing.T) {
	in := newTestInput(40)

	// A command-mode input becomes verbatim when a replacement contains
	// physical structure.
	in.SetValue("one\ntwo")
	if !in.DraftEditorActive() {
		t.Fatal("multiline SetValue did not enter verbatim mode")
	}

	// Once admitted, a non-empty plain replacement cannot silently change
	// submission semantics.
	in.SetValue("one;two")
	if !in.DraftEditorActive() || in.Value() != "one;two" {
		t.Fatalf("plain draft editor result changed mode/value: draft editor active=%v value=%q", in.DraftEditorActive(), in.Value())
	}

	// Empty is the explicit reset back to ordinary command input.
	in.SetValue("")
	if in.DraftEditorActive() || in.Value() != "" {
		t.Fatalf("clearing input did not cancel draft editor: draft editor active=%v value=%q", in.DraftEditorActive(), in.Value())
	}

	// Terminal controls also require verbatim admission even without LF/TAB.
	in.SetValue("safe\x1b[31m")
	if !in.DraftEditorActive() || in.Value() != "safe\x1b[31m" {
		t.Fatalf("control SetValue was not admitted verbatim: draft editor active=%v value=%q", in.DraftEditorActive(), in.Value())
	}
}

func TestDraftEditorRenderExpandsTabsWithoutMutatingDraft(t *testing.T) {
	in := newTestInput(50)
	in.OpenDraftEditor("a\tb\n\tindent", len([]rune("a\tb\n\tindent")))
	in.SetSize(in.width, in.MeasureHeight(in.width, ui.MaxLayoutCells))

	view := in.View()
	plain := text.StripANSI(view)
	if strings.Contains(view, "\t") {
		t.Fatalf("raw tab reached renderer: %q", view)
	}
	if !strings.Contains(plain, "a       b") {
		t.Fatalf("tab did not expand to the next 8-column content stop: %q", plain)
	}
	if !strings.Contains(plain, "        indent") {
		t.Fatalf("leading tab did not expand to 8 cells: %q", plain)
	}
	if got := in.Value(); got != "a\tb\n\tindent" {
		t.Fatalf("render mutated canonical draft: %q", got)
	}
}

func TestDraftEditorRenderEscapesControlSequences(t *testing.T) {
	in := newTestInput(50)
	raw := "safe\x1b[31mred\x00"
	in.InsertPaste(raw)
	if !in.DraftEditorActive() || in.Value() != raw {
		t.Fatalf("one-line control paste was not preserved in draft editor: draft editor active=%v value=%q", in.DraftEditorActive(), in.Value())
	}

	view := in.View()
	plain := text.StripANSI(view)
	if strings.Contains(view, "\x1b[31m") {
		t.Fatal("pasted ANSI escape reached the terminal renderer")
	}
	if !strings.Contains(plain, "␛[31m") || !strings.Contains(plain, "␀") {
		t.Fatalf("controls were not rendered visibly and safely: %q", plain)
	}
}

func TestDraftEditorDistinguishesHardLinesAndSoftWraps(t *testing.T) {
	in := newTestInput(16) // 4-cell gutter, 12-cell content
	in.OpenDraftEditor("abcdefghijklmnop\nnext", 0)
	in.SetSize(in.width, in.MeasureHeight(in.width, ui.MaxLayoutCells))
	plain := text.StripANSI(in.View())

	if !strings.Contains(plain, "1 │ abcdefghijkl") {
		t.Fatalf("first hard-line row missing: %q", plain)
	}
	if !strings.Contains(plain, "  ↳ mnop") {
		t.Fatalf("soft continuation marker missing: %q", plain)
	}
	if !strings.Contains(plain, "2 │ next") {
		t.Fatalf("second hard-line marker missing: %q", plain)
	}
}

func TestDraftEditorHeightCapsAndScrollsToCursor(t *testing.T) {
	in := newTestInput(80)
	var lines []string
	for n := 1; n <= 20; n++ {
		lines = append(lines, "line")
	}
	value := strings.Join(lines, "\n")
	in.OpenDraftEditor(value, len([]rune(value)))

	if got := in.MeasureHeight(in.width, 1<<14); got != maxDraftBodyRows {
		t.Fatalf("PreferredHeight = %d, want capped %d", got, maxDraftBodyRows)
	}
	in.SetSize(80, in.MeasureHeight(in.width, 1<<14))
	view := in.View()
	if got := len(strings.Split(view, "\n")); got != maxDraftBodyRows {
		t.Fatalf("View rows = %d, want %d", got, maxDraftBodyRows)
	}
	if !strings.Contains(text.StripANSI(view), "20 │ line") {
		t.Fatalf("draft editor did not scroll to the cursor's final line: %q", text.StripANSI(view))
	}
}

func TestDraftEditorHonorsAllocatedHeight(t *testing.T) {
	in := newTestInput(40)
	in.OpenDraftEditor("one\ntwo\nthree\nfour", 0)
	in.SetSize(40, 5)

	if got := len(strings.Split(in.View(), "\n")); got != 5 {
		t.Fatalf("View rows = %d, want allocated height 5", got)
	}
}

func TestDraftEditorFullWidthEndCursorUsesContinuationRow(t *testing.T) {
	// Width 10 gives a 4-cell gutter and 6 cells of draft content.
	layout := newEditor("abcdef\nx", 6).layout(10)
	if layout.cursorRow != 1 || layout.cursorCol != 0 {
		t.Fatalf("full-width end cursor = row %d col %d, want continuation row 1 col 0",
			layout.cursorRow, layout.cursorCol)
	}
	if !layout.rows[1].continuation {
		t.Fatal("full-width end cursor row must be marked as a soft continuation")
	}
}

func TestDraftEditorWideRunesWrapWithoutOverflow(t *testing.T) {
	layout := newEditor("abcd界x", len([]rune("abcd界x"))).layout(10)
	if len(layout.rows) < 2 || !layout.rows[1].continuation {
		t.Fatalf("wide-rune line did not soft-wrap: %+v", layout.rows)
	}

	in := newTestInput(10)
	in.OpenDraftEditor("abcd界x", len([]rune("abcd界x")))
	in.SetSize(in.width, in.MeasureHeight(in.width, ui.MaxLayoutCells))
	for n, row := range strings.Split(in.View(), "\n") {
		if width := ansi.StringWidth(row); width > 10 {
			t.Fatalf("rendered row %d width = %d, exceeds terminal width 10: %q", n, width, row)
		}
	}
}

func TestDraftEditorGraphemesShareTerminalCellWidths(t *testing.T) {
	for _, value := range []string{"❤️", "👩‍💻", "1️⃣", "🇺🇸"} {
		layout := newEditor(value, len([]rune(value))).layout(40)
		if layout.cursorCol != 2 {
			t.Errorf("cursor after %q = %d, want 2", value, layout.cursorCol)
		}
		if got := layout.rows[0].glyphs; len(got) != 1 || got[0].text != value || got[0].width != 2 {
			t.Errorf("grapheme was split: %+v", got)
		}
	}
}

func TestDraftEditorVerticalMovementRetainsDisplayColumn(t *testing.T) {
	c := newEditor("123456\nab\n12345", len([]rune("123456\nab\n12345")))
	c.moveVertical(-1, 40)
	if got, want := c.Position(), len([]rune("123456\nab")); got != want {
		t.Fatalf("first Up Position = %d, want short-line end %d", got, want)
	}
	c.moveVertical(-1, 40)
	if got, want := c.Position(), 5; got != want {
		t.Fatalf("second Up Position = %d, want retained column %d", got, want)
	}
}

func TestDraftEditorAltArrowsMoveByWord(t *testing.T) {
	in := newTestInput(40)
	in.OpenDraftEditor("one two\nthree", len([]rune("one two\nthree")))

	if !in.HandleKey(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt}) {
		t.Fatal("Alt+Left should be handled locally")
	}
	if got, want := in.Position(), len([]rune("one two\n")); got != want {
		t.Fatalf("Alt+Left Position = %d, want word start %d", got, want)
	}
	if !in.HandleKey(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModAlt}) {
		t.Fatal("Alt+Right should be handled locally")
	}
	if got, want := in.Position(), len([]rune("one two\nthree")); got != want {
		t.Fatalf("Alt+Right Position = %d, want document end %d", got, want)
	}
}

func TestDraftEditorTinyWidthsDoNotPanicOrLeakTabs(t *testing.T) {
	for width := 0; width <= 8; width++ {
		t.Run(string(rune('0'+width)), func(t *testing.T) {
			in := newTestInput(width)
			in.OpenDraftEditor("\t界\ntext", len([]rune("\t界\ntext")))
			in.SetSize(width, in.MeasureHeight(width, ui.MaxLayoutCells))
			view := in.View()
			if strings.Contains(view, "\t") {
				t.Fatalf("width %d emitted a raw tab", width)
			}
		})
	}
}

func TestDraftEditorLayoutTracksEditsAfterMeasurement(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*editor)
		want string
	}{
		{"replace_same_length", func(c *editor) { c.Set("XYZ\n123", 3) }, "XYZ\n123"},
		{"insert", func(c *editor) { c.Insert("!") }, "abc!\ndef"},
		{"backspace", (*editor).Backspace, "ab\ndef"},
		{"delete", (*editor).Delete, "abcdef"},
		{"delete_word", (*editor).DeleteWordBack, "\ndef"},
		{"delete_start", (*editor).DeleteToLineStart, "\ndef"},
		{"delete_end", (*editor).DeleteToLineEnd, "abcdef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newEditor("abc\ndef", 3)
			c.layout(80) // measurement before the edit must not freeze its pixels
			tc.edit(c)
			if got, want := c.lines(), strings.Count(tc.want, "\n")+1; got != want {
				t.Fatalf("line count = %d, want %d", got, want)
			}
			var rows []string
			for _, row := range c.layout(80).rows {
				var text strings.Builder
				for _, glyph := range row.glyphs {
					text.WriteString(glyph.text)
				}
				rows = append(rows, text.String())
			}
			if got := strings.Join(rows, "\n"); got != tc.want {
				t.Fatalf("rendered draft = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDraftEditorKeepsRowsDuringNavigationAndMeasurement(t *testing.T) {
	for _, tc := range []struct {
		value string
		width int
	}{
		{"a\tb界é\n", 1}, {"a\tb界é\n", 20},
		{strings.Repeat("long draft\n", 1000), 20}, {strings.Repeat("wrap ", 1000), 20},
	} {
		c := newEditor(tc.value, 0)
		rows := c.layout(tc.width).rows
		for _, width := range []int{1, 10, 80, 270} {
			c.measureRows(width)
			if &c.layout(tc.width).rows[0] != &rows[0] {
				t.Fatal("measurement evicted the editing layout")
			}
		}
		// Check every source insertion point, including grapheme interiors and
		// empty continuation rows created by tabs at narrow widths.
		for rowIndex, row := range rows {
			for _, point := range row.points {
				c.SetCursor(point.offset)
				layout := c.layout(tc.width)
				if &layout.rows[0] != &rows[0] {
					t.Fatal("cursor movement reshaped the draft")
				}
				if layout.cursorRow != rowIndex || layout.cursorCol != point.col {
					t.Fatalf("offset %d: cursor = (%d,%d), want (%d,%d)", point.offset, layout.cursorRow, layout.cursorCol, rowIndex, point.col)
				}
			}
		}
	}
}

func TestDraftEditorMeasurementMatchesFullLayout(t *testing.T) {
	values := []string{"", "abcdef", "a\tb界é\n", strings.Repeat("\t", 20), strings.Repeat("long line 界 é ", 100), strings.Repeat("x\n", 10)}
	random := rand.New(rand.NewSource(42))
	alphabet := []rune("ab界\t\ń👩‍💻")
	for range 30 {
		var value strings.Builder
		for range random.Intn(200) {
			value.WriteRune(alphabet[random.Intn(len(alphabet))])
		}
		values = append(values, value.String())
	}
	for n, value := range values {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			c := newEditor(value, 0)
			for width := 1; width <= 80; width++ {
				got := c.measureRows(width)
				want := min(len(c.layout(width).rows), maxDraftBodyRows)
				if got != want {
					t.Fatalf("width %d, %q: measured %d, want %d", width, value, got, want)
				}
			}
		})
	}
}
