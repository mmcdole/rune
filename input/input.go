// Package input defines command and verbatim submissions shared by the UI,
// Session, and scripting layers.
package input

import (
	"strings"
	"unicode/utf8"

	"github.com/mmcdole/rune/text"
)

// SubmissionMode controls whether Rune interprets text as a command or sends
// each physical line without command processing.
type SubmissionMode uint8

const (
	ModeCommand SubmissionMode = iota
	ModeVerbatim
)

// Submission is a whole authored input block or a saved history entry.
// Session processes its physical lines individually; hooks never receive a block.
type Submission struct {
	Text string
	Mode SubmissionMode
}

// Line is one physical input line, before or after input hooks. Command syntax
// may expand it into several sends, but Text cannot contain physical newlines.
// Mode stays unchanged when hooks rewrite Text.
type Line struct {
	Text string
	Mode SubmissionMode
}

// String returns "command" or "verbatim".
func (m SubmissionMode) String() string {
	if m == ModeVerbatim {
		return "verbatim"
	}
	return "command"
}

// Command creates a normal Rune command submission.
func Command(text string) Submission {
	return Submission{Text: text, Mode: ModeCommand}
}

// Verbatim creates a submission that bypasses command processing.
func Verbatim(text string) Submission {
	return Submission{Text: text, Mode: ModeVerbatim}
}

// Lines selects physical lines for processing. Blank command-batch lines are
// ignored; Verbatim preserves them. An empty single-line Enter still runs.
func (s Submission) Lines() []string {
	lines := s.physicalLines()
	if s.Mode == ModeCommand && len(lines) > 1 {
		kept := lines[:0]
		for _, line := range lines {
			if strings.TrimSpace(line) != "" {
				kept = append(kept, line)
			}
		}
		return kept
	}
	return lines
}

// ValidCommandText accepts command lines separated by newlines, with tabs
// allowed in arguments. Invalid UTF-8 and terminal controls are rejected.
func ValidCommandText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if text.RequiresTerminalProjection(r) {
			return false
		}
	}
	return true
}

// RequiresDraftEditor reports whether value contains text that the ordinary
// single-line command input cannot admit without losing data or rendering
// terminal-active controls. The canonical value remains unchanged; callers
// use this to choose the draft editor, independently of submission mode.
func RequiresDraftEditor(value string) bool {
	return strings.ContainsFunc(value, text.RequiresTerminalProjection)
}

// NormalizeDraftText gives editor text one newline convention and replaces
// invalid UTF-8 as the rune-based widgets do. Session and UI share this rule
// so script observers see the same canonical text that the UI will display.
func NormalizeDraftText(value string) string {
	return string(DraftRunes(value))
}

// DraftRunes applies the same normalization directly to the editor's buffer.
func DraftRunes(value string) []rune {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return []rune(value)
}

// ClampByteCursor clamps pos to text and snaps it to a UTF-8 rune boundary.
func ClampByteCursor(text string, pos int) int {
	if pos < 0 {
		return 0
	}
	if pos > len(text) {
		return len(text)
	}
	for pos > 0 && pos < len(text) && !utf8.RuneStart(text[pos]) {
		pos--
	}
	return pos
}

// RuneCursorToByte converts a zero-based rune offset to a byte offset.
func RuneCursorToByte(text string, pos int) int {
	if pos <= 0 {
		return 0
	}
	for bytePos := range text {
		if pos == 0 {
			return bytePos
		}
		pos--
	}
	return len(text)
}

// ByteCursorToRune converts a zero-based byte offset to a rune offset.
// Positions inside a UTF-8 sequence snap to the preceding rune boundary.
func ByteCursorToRune(text string, pos int) int {
	pos = ClampByteCursor(text, pos)
	return utf8.RuneCountInString(text[:pos])
}

// physicalLines splits either mode on LF, CRLF, and bare CR.
// Visual wrapping is not part of the submitted text.
func (s Submission) physicalLines() []string {
	if !strings.ContainsAny(s.Text, "\r\n") {
		return []string{s.Text}
	}
	text := strings.ReplaceAll(s.Text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}
