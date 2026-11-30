package text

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
