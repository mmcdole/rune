// Package text handles server text lines, ANSI escape stripping and display
// sanitization, terminal control visualization, and degraded-path styling.
package text

import "strings"

// Line represents a server line with both raw (ANSI) and clean (stripped) versions.
type Line struct {
	Raw   string // Original line with ANSI codes
	Clean string // ANSI-stripped version
}

// NewLine creates a Line from raw text, automatically stripping ANSI codes.
func NewLine(raw string) Line {
	return Line{Raw: raw, Clean: StripANSI(raw)}
}

// StripANSI removes escape sequences, keeping C0 controls embedded in a CSI,
// which terminals execute. The result is the clean text triggers match
// against.
func StripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	stripANSI(s, func(part string) { b.WriteString(part) })
	return b.String()
}

// AppendStrippedANSI appends the same text as StripANSI to a reusable buffer.
func AppendStrippedANSI(dst []byte, s string) []byte {
	stripANSI(s, func(part string) { dst = append(dst, part...) })
	return dst
}

func stripANSI(s string, emit func(string)) {
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], 0x1b)
		if j < 0 {
			emit(s[i:])
			break
		}
		if j > 0 {
			emit(s[i : i+j])
		}
		end, params, _ := scanEscape(s, i+j)
		for k := 0; k < len(params); k++ {
			if params[k] < 0x20 {
				emit(params[k : k+1])
			}
		}
		i = end
	}
}

// HasContent reports whether s contains text a terminal would print: a byte
// outside every escape sequence that is not a terminal-control character.
// Whitespace, including tab, is content. A string of only escape sequences
// and controls, including an unterminated escape, has none.
//
// HasContent(s) is equivalent to StripANSI(s) containing a tab or a byte
// >= 0x20 other than DEL, but stops at the first such byte without
// allocating.
func HasContent[S ~string | ~[]byte](s S) bool {
	for i := 0; i < len(s); {
		c := s[i]
		if c != 0x1b {
			if c == '\t' || c >= 0x20 && c != 0x7f {
				return true
			}
			i++
			continue
		}
		end, params, _ := scanEscape(s, i)
		for k := 0; k < len(params); k++ {
			if params[k] == '\t' {
				return true
			}
		}
		i = end
	}
	return false
}

// SanitizeDisplay makes server text safe for a row-based display: it
// keeps printable text and SGR color sequences (CSI ... 'm' with plain
// numeric parameters) and drops every other escape sequence and
// terminal-active control character.
//
// MUD-side editors (e.g. Aardwolf's OLC editor) send clear-screen and
// cursor-addressing sequences. Rune's scrollback is an append-only row
// model, so replaying such a sequence from inside a rendered row would
// erase separators, the input line, or bars instead of "clearing
// the screen"; like CMUD and MUSHclient, Rune ignores them. Tabs, CR,
// and LF pass through - later display stages own tab expansion and
// line splitting.
func SanitizeDisplay(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], 0x1b)
		text := s[i:]
		if j >= 0 {
			text = s[i : i+j]
		}
		writeDisplayText(&b, text)
		if j < 0 {
			break
		}
		// Only a plain SGR survives: private-mode markers, intermediates,
		// and embedded controls all disqualify (e.g. "CSI > 4 m" is
		// XTMODKEYS, not color).
		end, params, final := scanEscape(s, i+j)
		if final == 'm' && sgrParams(params) {
			b.WriteString("\x1b[")
			b.WriteString(params)
			b.WriteByte('m')
		}
		i = end
	}
	return b.String()
}

// Degraded-path styling. Presentation belongs to Lua (rune.style);
// these helpers exist for the few messages Go must print itself -
// boot failures, degraded-mode warnings, the local-echo prefix - so
// raw escape codes live in exactly one Go file.

// Red wraps s in red ANSI codes. Used for Go-side error fallbacks.
func Red(s string) string { return "\x1b[31m" + s + "\x1b[0m" }

// Green wraps s in green ANSI codes. Used for the local-echo prefix.
func Green(s string) string { return "\x1b[32m" + s + "\x1b[0m" }

// scanEscape reads the escape sequence that starts at s[i], which must be
// ESC. It returns the sequence's end (exclusive), and for a CSI its parameter
// and intermediate bytes and its final byte. Other sequences have no params,
// and a CSI interrupted by ESC or the end of input has final 0. An
// interrupted sequence ends where the interrupting ESC starts, so the caller
// resumes there.
//
// More than color codes must be handled: CSI sequences whose final byte is
// not a letter ("ESC[1~"), string sequences such as OSC window titles (ended
// by BEL or ESC \), and charset designations ("ESC ( B"). A stripper that
// consumes until a letter swallows the real text after any of those.
// Sequences are pure ASCII, so the scan works on bytes; UTF-8 continuation
// bytes never appear inside one.
func scanEscape[S ~string | ~[]byte](s S, i int) (end int, params S, final byte) {
	j := i + 1
	for j < len(s) {
		c := s[j]
		switch {
		case c == '[':
			for k := j + 1; k < len(s); k++ {
				switch c := s[k]; {
				case c >= 0x40 && c <= 0x7e:
					return k + 1, s[j+1 : k], c
				case c == 0x1b:
					return k, s[j+1 : k], 0
				}
			}
			return len(s), s[j+1:], 0
		case c == ']' || c == 'P' || c == 'X' || c == '^' || c == '_':
			// OSC, DCS, SOS, PM, APC: a string ended by BEL or ST (ESC \).
			// Inside it, an ESC not followed by '\' is part of the string.
			for k := j + 1; k < len(s); k++ {
				switch s[k] {
				case 0x07:
					return k + 1, s[:0], 0
				case 0x1b:
					m := k + 1
					for m < len(s) && s[m] == 0x1b {
						m++
					}
					if m == len(s) {
						return len(s), s[:0], 0
					}
					if s[m] == '\\' {
						return m + 1, s[:0], 0
					}
					k = m
				}
			}
			return len(s), s[:0], 0
		case c == 0x1b:
			return j, s[:0], 0
		case c >= 0x20 && c <= 0x2f:
			j++ // intermediate byte: the final byte is still to come
		default:
			return j + 1, s[:0], 0
		}
	}
	return len(s), s[:0], 0
}

// writeDisplayText copies text outside escape sequences, dropping
// terminal-active C0 controls (BEL, BS, FF, ...) and DEL.
func writeDisplayText(b *strings.Builder, text string) {
	start := 0
	for k := 0; k < len(text); k++ {
		c := text[k]
		if c < 0x20 && c != '\t' && c != '\r' && c != '\n' || c == 0x7f {
			b.WriteString(text[start:k])
			start = k + 1
		}
	}
	b.WriteString(text[start:])
}

func sgrParams(p string) bool {
	for k := 0; k < len(p); k++ {
		if c := p[k]; !(c >= '0' && c <= '9' || c == ';' || c == ':') {
			return false
		}
	}
	return true
}
