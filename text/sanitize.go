package text

import "strings"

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
		end, kind, params := scanEscape(s, i+j)
		if kind == escCSI && s[end-1] == 'm' && sgrParams(csiParams(s, end, kind, params)) {
			b.WriteString("\x1b[")
			b.WriteString(s[params:end])
		}
		i = end
	}
	return b.String()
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
