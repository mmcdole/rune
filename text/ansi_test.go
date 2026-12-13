package text

import "testing"

func TestStripANSI(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text", "hello world", "hello world"},
		{"sgr color", "\x1b[31mred\x1b[0m text", "red text"},
		{"multi-param sgr", "\x1b[1;32;40mbold green\x1b[0m", "bold green"},
		{"cursor movement", "a\x1b[2Ab", "ab"},
		{"private-mode csi", "\x1b[?25htext", "text"},

		// Sequences a naive letter-terminated stripper gets wrong:
		{"csi tilde final", "\x1b[1~after", "after"},
		{"csi at-sign final", "\x1b[4@after", "after"},
		{"osc title bel", "\x1b]0;window title\x07visible", "visible"},
		{"osc title st", "\x1b]0;window title\x1b\\visible", "visible"},
		{"dcs string", "\x1bPsome payload\x1b\\visible", "visible"},
		{"charset designation", "\x1b(Btext", "text"},
		{"two-char escape", "\x1b7saved\x1b8", "saved"},

		{"c0 inside csi executes", "\x1b[31\tmtext", "\ttext"},
		{"bare esc at end", "text\x1b", "text"},
		{"unterminated csi at end", "text\x1b[31", "text"},
		{"esc restarts esc", "\x1b\x1b[31mred", "red"},
		{"utf8 preserved", "\x1b[36m→ östlich\x1b[0m", "→ östlich"},
		{"empty", "", ""},
		{"only escape", "\x1b[0m", ""},
		{"back to back", "\x1b[1m\x1b[31mX\x1b[0m", "X"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AppendStrippedANSI([]byte("prefix:"), tc.in); string(got) != "prefix:"+tc.want {
				t.Errorf("AppendStrippedANSI(%q) = %q", tc.in, got)
			}
			if got := StripANSI(tc.in); got != tc.want {
				t.Errorf("StripANSI(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestHasContent(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"empty", "", false},
		{"text", "HP> ", true},
		{"space", " ", true},
		{"tab", "\t", true},
		{"sgr reset", "\x1b[0m", false},
		{"sgr run", "\x1b[0m\x1b[1;31m", false},
		{"text after sgr", "\x1b[31mred", true},
		{"cursor and clear", "\x1b[2J\x1b[H", false},
		{"osc title", "\x1b]0;title\x07", false},
		{"unterminated csi", "\x1b[0", false},
		{"bare esc", "\x1b", false},
		{"bell", "\x07", false},
		{"utf8 after sgr", "\x1b[0m→", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasContent(tc.in); got != tc.want {
				t.Errorf("HasContent(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestNewLine(t *testing.T) {
	l := NewLine("\x1b[32mYou see a rat.\x1b[0m")
	if l.Raw != "\x1b[32mYou see a rat.\x1b[0m" {
		t.Errorf("Raw altered: %q", l.Raw)
	}
	if l.Clean != "You see a rat." {
		t.Errorf("Clean = %q", l.Clean)
	}
}

func TestSanitizeDisplay(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text", "hello world", "hello world"},
		{"sgr kept", "\x1b[31mred\x1b[0m text", "\x1b[31mred\x1b[0m text"},
		{"multi-param sgr kept", "\x1b[1;32;40mbold green\x1b[0m", "\x1b[1;32;40mbold green\x1b[0m"},
		{"empty sgr kept", "\x1b[mreset", "\x1b[mreset"},
		{"colon sgr kept", "\x1b[38:2::255:0:0mtruecolor\x1b[0m", "\x1b[38:2::255:0:0mtruecolor\x1b[0m"},

		// The Aardwolf editor-clear repertoire and friends.
		{"clear screen", "\x1b[2Jtext", "text"},
		{"cursor home", "\x1b[Htext", "text"},
		{"home then clear", "\x1b[H\x1b[2Jtext", "text"},
		{"erase below", "before\x1b[Jafter", "beforeafter"},
		{"erase line", "before\x1b[Kafter", "beforeafter"},
		{"cursor addressing", "\x1b[3;1Htext", "text"},
		{"scrollback clear", "\x1b[3Jtext", "text"},
		{"full reset", "text\x1bcmore", "textmore"},
		{"cursor movement", "a\x1b[2Ab", "ab"},
		{"private-mode csi", "\x1b[?25htext", "text"},

		// Non-color sequences that end in 'm' must not slip through.
		{"xtmodkeys not sgr", "\x1b[>4;1mtext", "text"},
		{"private marker with m final", "\x1b[?4mtext", "text"},
		{"intermediate with m final", "\x1b[0 mtext", "text"},

		// String sequences and charset designations drop cleanly.
		{"osc title bel", "\x1b]0;window title\x07visible", "visible"},
		{"osc title st", "\x1b]0;window title\x1b\\visible", "visible"},
		{"dcs string", "\x1bPsome payload\x1b\\visible", "visible"},
		{"charset designation", "\x1b(Btext", "text"},
		{"two-char escape", "\x1b7saved\x1b8", "saved"},

		// C0 policy: structural whitespace passes, terminal-active drops.
		{"tab kept", "a\tb", "a\tb"},
		{"crlf kept", "a\r\nb", "a\r\nb"},
		{"bel dropped", "ding\x07dong", "dingdong"},
		{"backspace dropped", "ab\x08c", "abc"},
		{"form feed dropped", "a\x0cb", "ab"},
		{"del dropped", "a\x7fb", "ab"},
		{"c0 inside csi dropped with sequence", "\x1b[31\x07mtext", "text"},

		// Malformed input stays inert.
		{"bare esc at end", "text\x1b", "text"},
		{"unterminated csi at end", "text\x1b[31", "text"},
		{"esc restarts esc", "\x1b\x1b[31mred", "\x1b[31mred"},
		{"esc inside csi restarts", "\x1b[3\x1b[32mgreen", "\x1b[32mgreen"},
		{"utf8 preserved", "\x1b[36m→ östlich\x1b[0m", "\x1b[36m→ östlich\x1b[0m"},
		{"empty", "", ""},

		{"editor burst", "\x1b[H\x1b[2J\x1b[3;1H\x1b[Jedit \x1b[31mred\x1b[0m\x1b[K done", "edit \x1b[31mred\x1b[0m done"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SanitizeDisplay(tc.in); got != tc.want {
				t.Errorf("SanitizeDisplay(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
