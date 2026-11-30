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
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], 0x1b)
		if j < 0 {
			b.WriteString(s[i:])
			break
		}
		b.WriteString(s[i : i+j])
		end, kind, params := scanEscape(s, i+j)
		if kind != escOther {
			p := csiParams(s, end, kind, params)
			for k := 0; k < len(p); k++ {
				if p[k] < 0x20 {
					b.WriteByte(p[k])
				}
			}
		}
		i = end
	}
	return b.String()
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
		end, kind, params := scanEscape(s, i)
		if kind != escOther {
			p := csiParams(s, end, kind, params)
			for k := 0; k < len(p); k++ {
				if p[k] == '\t' {
					return true
				}
			}
		}
		i = end
	}
	return false
}
