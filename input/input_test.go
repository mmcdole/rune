package input

import (
	"slices"
	"testing"
)

func TestDraftNormalization(t *testing.T) {
	const raw = "café\r\nnext\r\xff\xff"
	const want = "café\nnext\n\uFFFD\uFFFD"
	if got := NormalizeDraftText(raw); got != want {
		t.Fatalf("draft text = %q, want %q", got, want)
	}
	if got := string(DraftRunes(raw)); got != want {
		t.Fatalf("editor text = %q, want %q", got, want)
	}
}

func TestSubmissionPhysicalLines(t *testing.T) {
	tests := []struct {
		name       string
		submission Submission
		want       []string
	}{
		{name: "command physical lines", submission: Command("one\ntwo"), want: []string{"one", "two"}},
		{name: "verbatim line endings", submission: Verbatim("one\r\ntwo\rthree\n"), want: []string{"one", "two", "three", ""}},
		{name: "verbatim empty", submission: Verbatim(""), want: []string{""}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.submission.physicalLines(); !slices.Equal(got, tt.want) {
				t.Fatalf("physicalLines() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSubmissionProcessingLines(t *testing.T) {
	for _, tc := range []struct {
		submission Submission
		want       []string
	}{
		{Command("north\r\n\t\rlook\n"), []string{"north", "look"}},
		{Verbatim("north\r\n\t\rlook\n"), []string{"north", "\t", "look", ""}},
		{Command(""), []string{""}},
		{Command("\n\t\n"), []string{}},
	} {
		if got := tc.submission.Lines(); !slices.Equal(got, tc.want) {
			t.Errorf("%+v: lines = %q, want %q", tc.submission, got, tc.want)
		}
	}
}

func TestRequiresDraftEditor(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "empty", value: "", want: false},
		{name: "plain command", value: "say hello;look", want: false},
		{name: "ordinary unicode", value: "café e\u0301 👩‍💻", want: false},
		{name: "carriage return", value: "one\rtwo", want: true},
		{name: "line feed", value: "one\ntwo", want: true},
		{name: "tab", value: "one\ttwo", want: true},
		{name: "C0 control", value: "one\x1btwo", want: true},
		{name: "C1 control", value: "one\u0085two", want: true},
		{name: "line separator", value: "one\u2028two", want: true},
		{name: "paragraph separator", value: "one\u2029two", want: true},
		{name: "bidi mark", value: "one\u200ftwo", want: true},
		{name: "bidi override", value: "one\u202etwo", want: true},
		{name: "bidi isolate", value: "one\u2067two", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RequiresDraftEditor(tt.value); got != tt.want {
				t.Fatalf("RequiresDraftEditor(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestValidCommandTextRejectsInvalidUTF8(t *testing.T) {
	if !ValidCommandText("look") {
		t.Fatal("ordinary command text was rejected")
	}
	if !ValidCommandText("one\ntwo") {
		t.Fatal("multiline command text was rejected")
	}
	if ValidCommandText(string([]byte{'l', 0xff, 'k'})) {
		t.Fatal("invalid UTF-8 command text was accepted")
	}
}

func TestCommandAdmissionAllowsLinesAndTabs(t *testing.T) {
	for _, tc := range []struct {
		text  string
		valid bool
	}{
		{"/lua -- comment\n\trune.echo('hello')", true},
		{"/lua\r\nrune.echo('hello')", true},
		{"/echo first\n/quit", true},
		{"look\neast", true},
		{"say\thello", true},
		{"/\nquit", true},
		{" /lua\nprint('hello')", true},
		{"/lua print('\x1b')", false},
		{"/lua --\u202e\nprint('hello')", false},
	} {
		if got := ValidCommandText(tc.text); got != tc.valid {
			t.Errorf("ValidCommandText(%q) = %v", tc.text, got)
		}
	}
}

func TestClampByteCursor(t *testing.T) {
	text := "café"
	tests := []struct {
		pos  int
		want int
	}{
		{-1, 0},
		{0, 0},
		{3, 3},
		{4, 3},
		{5, 5},
		{6, 5},
	}

	for _, tt := range tests {
		if got := ClampByteCursor(text, tt.pos); got != tt.want {
			t.Errorf("ClampByteCursor(%q, %d) = %d, want %d", text, tt.pos, got, tt.want)
		}
	}
}

func TestRuneCursorToByte(t *testing.T) {
	text := "café"
	tests := []struct {
		pos  int
		want int
	}{
		{-1, 0},
		{0, 0},
		{1, 1},
		{3, 3},
		{4, 5},
		{5, 5},
	}

	for _, tt := range tests {
		if got := RuneCursorToByte(text, tt.pos); got != tt.want {
			t.Errorf("RuneCursorToByte(%q, %d) = %d, want %d", text, tt.pos, got, tt.want)
		}
	}
}

func TestByteCursorToRune(t *testing.T) {
	text := "café"
	tests := []struct {
		pos  int
		want int
	}{
		{-1, 0},
		{0, 0},
		{3, 3},
		{4, 3},
		{5, 4},
		{6, 4},
	}

	for _, tt := range tests {
		if got := ByteCursorToRune(text, tt.pos); got != tt.want {
			t.Errorf("ByteCursorToRune(%q, %d) = %d, want %d", text, tt.pos, got, tt.want)
		}
	}
}
