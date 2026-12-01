package text

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func corpusLines(f *testing.F) []string {
	f.Helper()
	data, err := os.ReadFile(filepath.Join("..", "test", "replay", "testdata", "session.bin"))
	if err != nil {
		f.Fatal(err)
	}
	var seeds []string
	for i, line := range strings.Split(string(data), "\r\n") {
		if i%37 == 0 {
			seeds = append(seeds, line)
		}
	}
	return append(seeds,
		"\x1b]0;title\x07after", "\x1b[38;2;255;0;0mred\x1b[0m", "\x1b[?25l\x1b[2J\x1b[Hcleared",
		"\x1bP1;2q\x1b\\dcs", "\x1b(Bcharset", "tab\there\x08bs")
}

// FuzzSanitizeDisplay: display output keeps only printable text, tab/CR/LF,
// and plain SGR sequences, sanitizing twice changes nothing, and it keeps
// exactly the printable text StripANSI keeps.
//
//	go test ./text -run '^$' -fuzz FuzzSanitizeDisplay -fuzztime 2m
func FuzzSanitizeDisplay(f *testing.F) {
	for _, s := range corpusLines(f) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := SanitizeDisplay(s)
		if again := SanitizeDisplay(out); again != out {
			t.Fatalf("not idempotent: %q -> %q -> %q", s, out, again)
		}
		if got, want := printable(StripANSI(out)), printable(StripANSI(s)); got != want {
			t.Fatalf("printable text of %q is %q, want StripANSI's %q", s, got, want)
		}
		for i := 0; i < len(out); i++ {
			c := out[i]
			if c == 0x1b {
				j := i + 1
				if j >= len(out) || out[j] != '[' {
					t.Fatalf("non-CSI escape survived in %q (from %q)", out, s)
				}
				j++
				for j < len(out) && (out[j] >= '0' && out[j] <= '9' || out[j] == ';' || out[j] == ':') {
					j++
				}
				if j >= len(out) || out[j] != 'm' {
					t.Fatalf("non-SGR CSI survived in %q (from %q)", out, s)
				}
				i = j
				continue
			}
			if (c < 0x20 && c != '\t' && c != '\r' && c != '\n') || c == 0x7f {
				t.Fatalf("control %#x survived in %q (from %q)", c, out, s)
			}
		}
	})
}

// FuzzStripANSI: trigger text contains no ESC, stripping is idempotent, and
// HasContent agrees with the stripped text.
//
//	go test ./text -run '^$' -fuzz FuzzStripANSI -fuzztime 2m
func FuzzStripANSI(f *testing.F) {
	for _, s := range corpusLines(f) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := StripANSI(s)
		if strings.IndexByte(out, 0x1b) >= 0 {
			t.Fatalf("ESC survived: %q -> %q", s, out)
		}
		if again := StripANSI(out); again != out {
			t.Fatalf("not idempotent: %q -> %q -> %q", s, out, again)
		}
		want := strings.IndexFunc(out, func(r rune) bool {
			return r == '\t' || r >= 0x20 && r != 0x7f
		}) >= 0
		if got := HasContent(s); got != want {
			t.Fatalf("HasContent(%q) = %v, but StripANSI gives %q", s, got, out)
		}
	})
}

// printable drops C0 controls and DEL.
func printable(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 0x20 && c != 0x7f {
			b.WriteByte(c)
		}
	}
	return b.String()
}
