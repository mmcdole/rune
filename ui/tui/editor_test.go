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
	in.openDraftEditor(original, len([]rune(original)))

	want := "  first;  \n\tsecond\n\nlast  "
	if got := in.value(); got != want {
		t.Fatalf("value = %q, want %q", got, want)
	}
	if in.mode != modeDraftEditor {
		t.Fatal("structured whitespace must activate the draft editor")
	}
	if got, wantCursor := in.cursor(), len([]rune(want)); got != wantCursor {
		t.Fatalf("position = %d, want %d", got, wantCursor)
	}
}

func TestDraftEditorPasteSplicesAtNormalInputCursor(t *testing.T) {
	in := newTestInput(80)
	in.setValue("prepost")
	in.setCursor(3, 0)
	in.insertPaste("  a;\r\n\tb  ")

	want := "pre  a;\n\tb  post"
	if got := in.value(); got != want {
		t.Fatalf("value = %q, want %q", got, want)
	}
	if got, wantCursor := in.cursor(), len([]rune("pre  a;\n\tb  ")); got != wantCursor {
		t.Fatalf("position = %d, want %d", got, wantCursor)
	}
}

func TestPlainPasteKeepsNormalInputAndLabels(t *testing.T) {
	in := newTestInput(40)
	in.setValue("sa")
	in.cursorEnd()
	beforeHeight := in.measureHeight(in.width, 1<<14)
	in.insertPaste("y hello")

	if in.mode == modeDraftEditor {
		t.Fatal("plain one-line paste should stay on the command line")
	}
	if got := in.value(); got != "say hello" {
		t.Fatalf("value = %q, want %q", got, "say hello")
	}
	if got := in.measureHeight(in.width, 1<<14); got != beforeHeight || got != 1 {
		t.Fatalf("normal measured height = %d, want unchanged height 1", got)
	}
	view := in.view() + inputLabels(in)
	if strings.Contains(view, "VERBATIM") || strings.Contains(view, "COMMAND") || strings.Contains(view, "Ctrl+Enter") {
		t.Fatalf("normal input gained draft editor artifacts: %q", view)
	}
}

func TestSingleLineTabPasteUsesDraftEditorAndRetainsTab(t *testing.T) {
	in := newTestInput(40)
	in.insertPaste("left\tright")
	in.setSize(40, in.measureHeight(40, 100))

	if in.mode != modeDraftEditor {
		t.Fatal("a tab needs the draft editor to stay visible")
	}
	if got := in.value(); got != "left\tright" {
		t.Fatalf("value = %q, want a retained tab", got)
	}
	if !strings.Contains(inputLabels(in), "VERBATIM · 1 line") {
		t.Fatalf("single-line structured draft lacks status: %q", in.view())
	}
}

func TestDraftEditorLocalKeySemantics(t *testing.T) {
	in := newTestInput(50)
	in.openDraftEditor("one\ntwo", len([]rune("one\ntwo")))

	for _, msg := range []tea.KeyPressMsg{
		{Code: 'j', Mod: tea.ModCtrl},
		{Code: tea.KeyEnter, Mod: tea.ModCtrl},
		{Code: tea.KeyEnter, Mod: tea.ModShift},
		{Code: tea.KeyKpEnter, Mod: tea.ModCtrl},
	} {
		if in.handleEditKey(msg) {
			t.Fatal("newline actions belong to the controller")
		}
	}

	if in.handleEditKey(tea.KeyPressMsg{Code: tea.KeyEnter}) {
		t.Fatal("plain Enter belongs to the submit controller")
	}
	if in.handleEditKey(tea.KeyPressMsg{Code: tea.KeyKpEnter}) {
		t.Fatal("keypad Enter belongs to the submit controller")
	}
	if got := in.value(); got != "one\ntwo" {
		t.Fatalf("plain Enter mutated draft: %q", got)
	}
	if in.handleEditKey(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl}) {
		t.Fatal("Ctrl+E must remain available to the external editor binding")
	}
	if in.handleEditKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}) {
		t.Fatal("Alt+Enter should remain available as an Lua binding")
	}
	if got := in.value(); got != "one\ntwo" {
		t.Fatalf("after Alt+Enter value = %q", got)
	}
}

func TestDraftEditorStaysVerbatimAfterLastStructureDeleted(t *testing.T) {
	in := newTestInput(40)
	in.openDraftEditor("north\neast", len([]rune("north\n")))
	in.setSize(40, in.measureHeight(40, 100))

	if !in.handleEditKey(tea.KeyPressMsg{Code: tea.KeyBackspace}) {
		t.Fatal("Backspace should be handled locally")
	}
	if in.mode != modeDraftEditor {
		t.Fatal("deleting the only newline silently exited verbatim mode")
	}
	if got := in.value(); got != "northeast" {
		t.Fatalf("value = %q, want joined verbatim input", got)
	}
	if plain := inputLabels(in); !strings.Contains(plain, "VERBATIM · 1 line") {
		t.Fatalf("sticky verbatim status missing: %q", plain)
	}
}

func TestSetValueAdmitsAndKeepsVerbatimSticky(t *testing.T) {
	in := newTestInput(40)

	// A command-mode input becomes verbatim when a replacement contains
	// physical structure.
	in.setValue("one\ntwo")
	if in.mode != modeDraftEditor {
		t.Fatal("multiline setValue did not enter verbatim mode")
	}

	// Once admitted, a non-empty plain replacement cannot silently change
	// submission semantics.
	in.setValue("one;two")
	if in.mode != modeDraftEditor || in.value() != "one;two" {
		t.Fatalf("plain draft editor result changed mode/value: mode=%v value=%q", in.mode, in.value())
	}

	// Empty is the explicit reset back to ordinary command input.
	in.setValue("")
	if in.mode == modeDraftEditor || in.value() != "" {
		t.Fatalf("clearing input did not cancel draft editor: mode=%v value=%q", in.mode, in.value())
	}

	// Terminal controls also require verbatim admission even without LF/TAB.
	in.setValue("safe\x1b[31m")
	if in.mode != modeDraftEditor || in.value() != "safe\x1b[31m" {
		t.Fatalf("control setValue was not admitted verbatim: mode=%v value=%q", in.mode, in.value())
	}
}

func TestDraftEditorRenderExpandsTabsWithoutMutatingDraft(t *testing.T) {
	in := newTestInput(50)
	in.openDraftEditor("a\tb\n\tindent", len([]rune("a\tb\n\tindent")))
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))

	view := in.view()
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
	if got := in.value(); got != "a\tb\n\tindent" {
		t.Fatalf("render mutated canonical draft: %q", got)
	}
}

func TestDraftEditorRenderEscapesControlSequences(t *testing.T) {
	in := newTestInput(50)
	raw := "safe\x1b[31mred\x00"
	in.insertPaste(raw)
	if in.mode != modeDraftEditor || in.value() != raw {
		t.Fatalf("one-line control paste was not preserved in draft editor: mode=%v value=%q", in.mode, in.value())
	}

	view := in.view()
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
	in.openDraftEditor("abcdefghijklmnop\nnext", 0)
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))
	plain := text.StripANSI(in.view())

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
	in.openDraftEditor(value, len([]rune(value)))

	if got := in.measureHeight(in.width, 1<<14); got != maxDraftBodyRows {
		t.Fatalf("measureHeight = %d, want capped %d", got, maxDraftBodyRows)
	}
	in.setSize(80, in.measureHeight(in.width, 1<<14))
	view := in.view()
	if got := len(strings.Split(view, "\n")); got != maxDraftBodyRows {
		t.Fatalf("view rows = %d, want %d", got, maxDraftBodyRows)
	}
	if !strings.Contains(text.StripANSI(view), "20 │ line") {
		t.Fatalf("draft editor did not scroll to the cursor's final line: %q", text.StripANSI(view))
	}
}

func TestDraftEditorHonorsAllocatedHeight(t *testing.T) {
	in := newTestInput(40)
	in.openDraftEditor("one\ntwo\nthree\nfour", 0)
	in.setSize(40, 5)

	if got := len(strings.Split(in.view(), "\n")); got != 5 {
		t.Fatalf("view rows = %d, want allocated height 5", got)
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
	in.openDraftEditor("abcd界x", len([]rune("abcd界x")))
	in.setSize(in.width, in.measureHeight(in.width, ui.MaxLayoutCells))
	for n, row := range strings.Split(in.view(), "\n") {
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
	if got, want := c.cursor, len([]rune("123456\nab")); got != want {
		t.Fatalf("first Up cursor = %d, want short-line end %d", got, want)
	}
	c.moveVertical(-1, 40)
	if got, want := c.cursor, 5; got != want {
		t.Fatalf("second Up cursor = %d, want retained column %d", got, want)
	}
}

func TestDraftEditorAltArrowsMoveByWord(t *testing.T) {
	in := newTestInput(40)
	in.openDraftEditor("one two\nthree", len([]rune("one two\nthree")))

	if !in.handleEditKey(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt}) {
		t.Fatal("Alt+Left should be handled locally")
	}
	if got, want := in.cursor(), len([]rune("one two\n")); got != want {
		t.Fatalf("Alt+Left position = %d, want word start %d", got, want)
	}
	if !in.handleEditKey(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModAlt}) {
		t.Fatal("Alt+Right should be handled locally")
	}
	if got, want := in.cursor(), len([]rune("one two\nthree")); got != want {
		t.Fatalf("Alt+Right position = %d, want document end %d", got, want)
	}
}

func TestDraftEditorTinyWidthsDoNotPanicOrLeakTabs(t *testing.T) {
	for width := 0; width <= 8; width++ {
		t.Run(string(rune('0'+width)), func(t *testing.T) {
			in := newTestInput(width)
			in.openDraftEditor("\t界\ntext", len([]rune("\t界\ntext")))
			in.setSize(width, in.measureHeight(width, ui.MaxLayoutCells))
			view := in.view()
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
		{"replace_same_length", func(e *editor) { e.set("XYZ\n123", 3) }, "XYZ\n123"},
		{"insert", func(e *editor) { e.insert("!") }, "abc!\ndef"},
		{"backspace", func(e *editor) { e.update(tea.KeyPressMsg{Code: tea.KeyBackspace}, 80, true) }, "ab\ndef"},
		{"delete", func(e *editor) { e.update(tea.KeyPressMsg{Code: tea.KeyDelete}, 80, true) }, "abcdef"},
		{"delete_word", (*editor).deleteWordBack, "\ndef"},
		{"delete_start", func(e *editor) { e.update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}, 80, true) }, "\ndef"},
		{"delete_end", func(e *editor) { e.update(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}, 80, true) }, "abcdef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEditor("abc\ndef", 3)
			e.layout(80) // measurement before the edit must not freeze its pixels
			tc.edit(e)
			if got, want := e.lines(), strings.Count(tc.want, "\n")+1; got != want {
				t.Fatalf("line count = %d, want %d", got, want)
			}
			var rows []string
			for _, row := range e.layout(80).rows {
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
		e := newEditor(tc.value, 0)
		rows := e.layout(tc.width).rows
		for _, width := range []int{1, 10, 80, 270} {
			e.measureRows(width)
			if &e.layout(tc.width).rows[0] != &rows[0] {
				t.Fatal("measurement evicted the editing layout")
			}
		}
		// Check every source insertion point, including grapheme interiors and
		// empty continuation rows created by tabs at narrow widths.
		for rowIndex, row := range rows {
			for _, point := range row.points {
				e.setCursor(point.offset)
				layout := e.layout(tc.width)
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
			e := newEditor(value, 0)
			for width := 1; width <= 80; width++ {
				got := e.measureRows(width)
				want := min(len(e.layout(width).rows), maxDraftBodyRows)
				if got != want {
					t.Fatalf("width %d, %q: measured %d, want %d", width, value, got, want)
				}
			}
		})
	}
}
