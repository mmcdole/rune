package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestTerminalCellWidths(t *testing.T) {
	for _, value := range []string{"❤️", "1️⃣", "👩‍💻", "🇺🇸", "界", "\x1b[31m❤️\x1b[0m"} {
		if got := ansi.StringWidth(value); got != 2 {
			t.Errorf("ansi.StringWidth(%q) = %d, want 2", value, got)
		}
		if got := expandTabs(value + "\tx"); got != value+"      x" {
			t.Errorf("tab after %q: %q", value, got)
		}
		for _, row := range wrapLine(value+value+"x", 3) {
			if ansi.StringWidth(row) > 3 {
				t.Errorf("wrapped row exceeds renderer width: %q", row)
			}
		}
	}
}

func TestExpandTabs(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"NoTab", "plain line", "plain line"},
		{"LeadingTab", "\tindented", "        indented"},
		{"MidLine", "ab\tcd", "ab      cd"},
		{"AtStop", "12345678\tx", "12345678        x"},
		{"Consecutive", "\t\tx", "                x"},
		{"MultiStops", "a\tb\tc", "a       b       c"},
		// ANSI sequences are zero-width: the tab stop is computed from
		// visible cells, not byte position.
		{"ANSIColored", "\x1b[31mab\x1b[0m\tc", "\x1b[31mab\x1b[0m      c"},
		{"TabOnly", "\t", "        "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := expandTabs(tt.in); got != tt.want {
				t.Errorf("ExpandTabs(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSplitLines(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"Single", "abc", []string{"abc"}},
		{"LF", "a\nb", []string{"a", "b"}},
		{"CRLF", "a\r\nb", []string{"a", "b"}},
		{"LoneCR", "a\rb", []string{"a", "b"}},
		{"Mixed", "a\rb\r\nc\nd", []string{"a", "b", "c", "d"}},
		{"TrailingLF", "a\n", []string{"a", ""}},
		{"Empty", "", []string{""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := splitLines(tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("SplitLines(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestWrapLine(t *testing.T) {
	// 10 visible columns in 19 bytes: the byte-length fast path must
	// not decide for a styled line, only the visible width may.
	styled := "\x1b[31mxxxxxxxxxx\x1b[0m"
	tests := []struct {
		name  string
		line  string
		width int
		want  []string
	}{
		{"Fits", "abc", 10, []string{"abc"}},
		{"ExactFit", "abcde", 5, []string{"abcde"}},
		{"WidthUnknown", "aaaaaaaaaa", 0, []string{"aaaaaaaaaa"}},
		{"StyledFitsDespiteBytes", styled, 12, []string{styled}},
		{"WrapsAtSpace", "aaaa bbb", 5, []string{"aaaa", "bbb"}},
		{"HardBreaksWord", "aaaaaa", 4, []string{"aaaa", "aa"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wrapLine(tt.line, tt.width); !slices.Equal(got, tt.want) {
				t.Errorf("WrapLine(%q, %d) = %q, want %q", tt.line, tt.width, got, tt.want)
			}
		})
	}

	t.Run("StyledOverlongWrapsWithinWidth", func(t *testing.T) {
		rows := wrapLine("\x1b[31maaaa bbb\x1b[0m", 5)
		if len(rows) != 2 {
			t.Fatalf("expected 2 rows, got %d: %q", len(rows), rows)
		}
		for i, r := range rows {
			if ansi.StringWidth(r) > 5 {
				t.Errorf("row %d exceeds width: %q (%d cols)", i, r, ansi.StringWidth(r))
			}
		}
	})
}

func TestWrapSpans(t *testing.T) {
	tests := []struct {
		name  string
		line  string
		width int
		want  []colRange
	}{
		{"Fits", "short", 10, []colRange{{0, 5}}},
		{"DropsBreakSpace", "hello world", 6, []colRange{{0, 5}, {6, 11}}},
		{"DropsSpaceRun", "aaaa    bbbb", 6, []colRange{{0, 4}, {8, 12}}},
		{"HardBreak", "abcdefghij", 4, []colRange{{0, 4}, {4, 8}, {8, 10}}},
		{"Styled", "\x1b[31mhello \x1b[1mworld\x1b[0m", 6, []colRange{{0, 5}, {6, 11}}},
		{"Wide", "界界界界", 4, []colRange{{0, 4}, {4, 8}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := wrapSpans(tt.line, wrapLine(tt.line, tt.width))
			if !slices.Equal(got, tt.want) {
				t.Fatalf("WrapSpans(%q, %d) = %v, want %v", tt.line, tt.width, got, tt.want)
			}
			// Each span cut from the line holds the same visible text as
			// the wrapLine row it describes.
			rows := wrapLine(tt.line, tt.width)
			for i, span := range got {
				cut := ansi.Strip(ansi.Cut(tt.line, span.start, span.end))
				if want := ansi.Strip(rows[i]); cut != want {
					t.Errorf("span %d cuts %q, row is %q", i, cut, want)
				}
			}
		})
	}
}

func TestCarrySGR(t *testing.T) {
	rows := carrySGR([]string{"\x1b[31maaa", "bb\x1b[1mb", "ccc\x1b[0m", "ddd"})
	want := []string{"\x1b[31maaa", "\x1b[31mbb\x1b[1mb", "\x1b[31m\x1b[1mccc\x1b[0m", "ddd"}
	if !slices.Equal(rows, want) {
		t.Fatalf("CarrySGR = %q, want %q", rows, want)
	}
}

func TestWrapLineCarriesStyleOntoContinuationRows(t *testing.T) {
	rows := wrapLine("\x1b[31maaaaabbbbb\x1b[0m", 5)
	if len(rows) != 2 || !strings.HasPrefix(rows[1], "\x1b[31m") {
		t.Fatalf("rows = %q, want the second row to re-emit red", rows)
	}
}

func TestClipRowTruncatesOverlongRows(t *testing.T) {
	long := strings.Repeat("x", 50)
	clipped := clipRow(long, 20)
	if ansi.StringWidth(clipped) != 20 {
		t.Errorf("clipped to %d cols, want 20", ansi.StringWidth(clipped))
	}
	if clipRow("short", 20) != "short" {
		t.Error("short rows must pass through untouched")
	}
	styled := "\x1b[1;32m" + strings.Repeat("y", 50) + "\x1b[m"
	if got := ansi.StringWidth(clipRow(styled, 20)); got != 20 {
		t.Errorf("ANSI row clipped to %d cols, want 20", got)
	}
}

// tag makes expectations readable: the "style" wraps the match in
// visible markers instead of escape codes.
func tag(s string) string {
	return "<H>" + s + "</H>"
}

func TestHighlightRange(t *testing.T) {
	tests := []struct {
		name       string
		row        string
		start, end int
		want       string
	}{
		{
			name:  "plain ascii",
			row:   "the thief runs",
			start: 4, end: 9,
			want: "the \x1b[0m<H>thief</H> runs",
		},
		{
			name:  "match at column zero",
			row:   "thief!",
			start: 0, end: 5,
			want: "\x1b[0m<H>thief</H>!",
		},
		{
			name:  "match at end of row",
			row:   "a thief",
			start: 2, end: 7,
			want: "a \x1b[0m<H>thief</H>",
		},
		{
			// The suffix must re-emit the ambient red so text after the
			// match keeps its original color. ansi.Truncate also carries
			// every later escape into the prefix (the row's trailing
			// reset here) - a harmless doubled reset, encoded exactly.
			name:  "match inside ambient sgr span",
			row:   "\x1b[31mred thief red\x1b[0m",
			start: 4, end: 9,
			want: "\x1b[31mred \x1b[0m\x1b[0m<H>thief</H>\x1b[31m red\x1b[0m",
		},
		{
			// The match's own styling is stripped for render; the suffix
			// replays the escapes seen so far (net reset), so " here"
			// stays unstyled as in the original.
			name:  "styled match text",
			row:   "a \x1b[32mthief\x1b[0m here",
			start: 2, end: 7,
			want: "a \x1b[32m\x1b[0m\x1b[0m<H>thief</H>\x1b[32m\x1b[0m here",
		},
		{
			// Wide runes before the match: columns, not bytes or runes.
			name:  "wide runes before match",
			row:   "日本 thief",
			start: 5, end: 10,
			want: "日本 \x1b[0m<H>thief</H>",
		},
		{
			name:  "range clamped past row width",
			row:   "short",
			start: 2, end: 99,
			want: "sh\x1b[0m<H>ort</H>",
		},
		{
			name:  "empty range is a no-op",
			row:   "unchanged",
			start: 3, end: 3,
			want: "unchanged",
		},
		{
			name:  "inverted range is a no-op",
			row:   "unchanged",
			start: 5, end: 2,
			want: "unchanged",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := highlightRange(tt.row, tt.start, tt.end, tag)
			if got != tt.want {
				t.Errorf("HighlightRange(%q, %d, %d)\n got %q\nwant %q",
					tt.row, tt.start, tt.end, got, tt.want)
			}
		})
	}
}

func TestHighlightRanges(t *testing.T) {
	tests := []struct {
		name   string
		row    string
		ranges []colRange
		want   string
	}{
		{
			// The doubled reset before the first match is the rightmost
			// splice's injected reset carried into the second splice's
			// prefix by ansi.Truncate.
			name:   "two occurrences in one row",
			row:    "The thief robbed another thief.",
			ranges: []colRange{{4, 9}, {25, 30}},
			want:   "The \x1b[0m\x1b[0m<H>thief</H> robbed another \x1b[0m<H>thief</H>.",
		},
		{
			// Matches at the exact row edges: ansi.Cut drops the escapes
			// outside the cut (the leading 31m and trailing reset). Safe
			// because the real render (lipgloss) always ends in its own
			// reset; the text between matches keeps its ambient red.
			name:   "two occurrences inside ambient sgr span",
			row:    "\x1b[31mthief and thief\x1b[0m",
			ranges: []colRange{{0, 5}, {10, 15}},
			want:   "\x1b[0m<H>thief</H>\x1b[31m and \x1b[0m\x1b[0m<H>thief</H>",
		},
		{
			name:   "adjacent ranges",
			row:    "aabb",
			ranges: []colRange{{0, 2}, {2, 4}},
			want:   "\x1b[0m<H>aa</H>\x1b[0m<H>bb</H>",
		},
		{
			name:   "no ranges is a no-op",
			row:    "unchanged",
			ranges: nil,
			want:   "unchanged",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := highlightRanges(tt.row, tt.ranges, tag)
			if got != tt.want {
				t.Errorf("HighlightRanges(%q, %v)\n got %q\nwant %q",
					tt.row, tt.ranges, got, tt.want)
			}
		})
	}
}
