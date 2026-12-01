package tui

import (
	"bufio"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestKeyToStringUsesCanonicalV2Names(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.KeyPressMsg
		want string
	}{
		{name: "escape", msg: tea.KeyPressMsg{Code: tea.KeyEsc}, want: "esc"},
		{name: "page up", msg: tea.KeyPressMsg{Code: tea.KeyPgUp}, want: "pgup"},
		{name: "number row", msg: tea.KeyPressMsg{Code: '8', Text: "8"}, want: "8"},
		{name: "modified navigation", msg: tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl}, want: "ctrl+home"},
		{name: "extended function key", msg: tea.KeyPressMsg{Code: tea.KeyF20}, want: "f20"},
		{name: "highest function key", msg: tea.KeyPressMsg{Code: tea.KeyF63}, want: "f63"},
		{name: "shifted printable key", msg: tea.KeyPressMsg{Code: 'a', Text: "A", Mod: tea.ModShift}, want: "shift+a"},
		{name: "modified printable key", msg: tea.KeyPressMsg{Code: 'x', Mod: tea.ModAlt}, want: "alt+x"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := keyToString(tt.msg); got != tt.want {
				t.Fatalf("keyToString(%#v) = %q, want %q", tt.msg, got, tt.want)
			}
		})
	}
}

func TestKeyToStringUsesCanonicalNumpadNames(t *testing.T) {
	tests := []struct {
		code rune
		want string
	}{
		{tea.KeyKp0, "numpad0"},
		{tea.KeyKp1, "numpad1"},
		{tea.KeyKp2, "numpad2"},
		{tea.KeyKp3, "numpad3"},
		{tea.KeyKp4, "numpad4"},
		{tea.KeyKp5, "numpad5"},
		{tea.KeyKp6, "numpad6"},
		{tea.KeyKp7, "numpad7"},
		{tea.KeyKp8, "numpad8"},
		{tea.KeyKp9, "numpad9"},
		{tea.KeyKpDecimal, "numpad_dot"},
		{tea.KeyKpDivide, "numpad_slash"},
		{tea.KeyKpMultiply, "numpad_star"},
		{tea.KeyKpMinus, "numpad_minus"},
		{tea.KeyKpPlus, "numpad_plus"},
		{tea.KeyKpEnter, "numpad_enter"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := keyToString(tea.KeyPressMsg{Code: tt.code}); got != tt.want {
				t.Fatalf("keyToString(Code=%v) = %q, want %q", tt.code, got, tt.want)
			}
		})
	}
}

func TestNumpadNameNormalizesInputEncodingsAndModifiers(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.KeyPressMsg
		want string
	}{
		{name: "DECKPAM", msg: tea.KeyPressMsg{Code: tea.KeyKp8}, want: "numpad8"},
		{name: "kitty", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Text: "8"}, want: "numpad8"},
		{name: "win32", msg: tea.KeyPressMsg{Code: '8', BaseCode: tea.KeyKp8, Text: "8"}, want: "numpad8"},
		{name: "modifier", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Mod: tea.ModCtrl}, want: "ctrl+numpad8"},
		{name: "NumLock", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Text: "8", Mod: tea.ModNumLock}, want: "numpad8"},
		{name: "Enter distinct from minus", msg: tea.KeyPressMsg{Code: tea.KeyKpEnter}, want: "numpad_enter"},
		{name: "minus distinct from Enter", msg: tea.KeyPressMsg{Code: tea.KeyKpMinus}, want: "numpad_minus"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := keyToString(tt.msg); got != tt.want {
				t.Fatalf("keyToString(%#v) = %q, want %q", tt.msg, got, tt.want)
			}
		})
	}
}

func TestNormalizeNumpadTextFillsOnlyPrintableUnmodifiedKeys(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.KeyPressMsg
		want string
	}{
		{name: "digit", msg: tea.KeyPressMsg{Code: tea.KeyKp8}, want: "8"},
		{name: "operator", msg: tea.KeyPressMsg{Code: tea.KeyKpMinus}, want: "-"},
		{name: "equal", msg: tea.KeyPressMsg{Code: tea.KeyKpEqual}, want: "="},
		{name: "comma", msg: tea.KeyPressMsg{Code: tea.KeyKpComma}, want: ","},
		{name: "separator", msg: tea.KeyPressMsg{Code: tea.KeyKpSep}, want: ","},
		{name: "Shift", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Mod: tea.ModShift}, want: "8"},
		{name: "NumLock", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Mod: tea.ModNumLock}, want: "8"},
		{name: "existing text", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Text: "existing"}, want: "existing"},
		{name: "Enter", msg: tea.KeyPressMsg{Code: tea.KeyKpEnter}, want: ""},
		{name: "Ctrl chord", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Mod: tea.ModCtrl}, want: ""},
		{name: "Alt chord", msg: tea.KeyPressMsg{Code: tea.KeyKp8, Mod: tea.ModAlt}, want: ""},
		{name: "win32 Ctrl chord", msg: tea.KeyPressMsg{Code: '8', BaseCode: tea.KeyKp8, Text: "8", Mod: tea.ModCtrl}, want: ""},
		{name: "AltGr text", msg: tea.KeyPressMsg{Code: '@', BaseCode: tea.KeyKp8, Text: "@", Mod: tea.ModCtrl | tea.ModAlt}, want: "@"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeNumpadText(tt.msg).Text; got != tt.want {
				t.Fatalf("normalized Text = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestKpNavigationKeysShareDigitBindNames covers the NumLock-off keypad
// reported by the kitty keyboard protocol: the physical key keeps its
// numpad bind name but must not type a digit.
func TestKpNavigationKeysShareDigitBindNames(t *testing.T) {
	tests := []struct {
		code rune
		name string
		nav  rune
	}{
		{tea.KeyKpInsert, "numpad0", tea.KeyInsert},
		{tea.KeyKpEnd, "numpad1", tea.KeyEnd},
		{tea.KeyKpDown, "numpad2", tea.KeyDown},
		{tea.KeyKpPgDown, "numpad3", tea.KeyPgDown},
		{tea.KeyKpLeft, "numpad4", tea.KeyLeft},
		{tea.KeyKpBegin, "numpad5", tea.KeyBegin},
		{tea.KeyKpRight, "numpad6", tea.KeyRight},
		{tea.KeyKpHome, "numpad7", tea.KeyHome},
		{tea.KeyKpUp, "numpad8", tea.KeyUp},
		{tea.KeyKpPgUp, "numpad9", tea.KeyPgUp},
		{tea.KeyKpDelete, "numpad_dot", tea.KeyDelete},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := tea.KeyPressMsg{Code: tt.code, Mod: tea.ModCtrl}
			if got := keyToString(msg); got != "ctrl+"+tt.name {
				t.Fatalf("keyToString(Code=%v) = %q, want %q", tt.code, got, "ctrl+"+tt.name)
			}
			if got := normalizeNumpadText(msg).Text; got != "" {
				t.Fatalf("NumLock-off keypad key produced text %q", got)
			}

			info, ok := numpadNavigation(msg)
			if !ok || info.name != tt.name || info.nav != tt.nav || info.text != "" {
				t.Fatalf("numpadNavigation(Code=%v) = %+v, %v", tt.code, info, ok)
			}
			routeMsg := tea.KeyPressMsg{Code: tt.code, BaseCode: 'q', Mod: tea.ModCtrl, Text: "preserved"}
			fallback := info.navigationFallback(routeMsg)
			if fallback.Code != tt.nav || fallback.BaseCode != 0 {
				t.Fatalf("fallback = %#v, want Code=%v and no BaseCode", fallback, tt.nav)
			}
			if fallback.Mod != routeMsg.Mod || fallback.Text != routeMsg.Text {
				t.Fatalf("fallback lost event metadata: got %#v, started %#v", fallback, routeMsg)
			}
		})
	}
}

func TestUndocumentedNumpadKeysDoNotCollideWithOrdinaryBinds(t *testing.T) {
	for _, code := range []rune{tea.KeyKpEqual, tea.KeyKpComma, tea.KeyKpSep} {
		if got := keyToString(tea.KeyPressMsg{Code: code}); got != "" {
			t.Fatalf("keyToString(Code=%v) = %q, want no bind name", code, got)
		}
	}
}

// TestHomeEndEditInputWhileCtrlVariantsScroll pins the default key
// split: with no binds registered, bare Home/End fall through to the
// input widget as cursor movement, while Ctrl+Home/Ctrl+End hit the Go
// scroll fallback (the path that keeps degraded mode navigable).
func TestHomeEndEditInputWhileCtrlVariantsScroll(t *testing.T) {
	m := newTestModel(t)

	typed := "say hello"
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: typed})
	m = next.(*model)

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyHome})
	m = next.(*model)
	if !m.output.live {
		t.Fatal("Home scrolled the output window instead of reaching the input")
	}
	if pos := m.input.cursor(); pos != 0 {
		t.Fatalf("Home left cursor at %d, want 0", pos)
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	m = next.(*model)
	if !m.output.live {
		t.Fatal("End scrolled the output window instead of reaching the input")
	}
	if pos := m.input.cursor(); pos != len(typed) {
		t.Fatalf("End left cursor at %d, want %d", pos, len(typed))
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl})
	m = next.(*model)
	if m.output.live {
		t.Fatal("Ctrl+Home did not scroll the output window to the top")
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	m = next.(*model)
	if !m.output.live {
		t.Fatal("Ctrl+End did not return the output window to live")
	}
	if got := m.input.value(); got != typed {
		t.Fatalf("input draft = %q, want %q", got, typed)
	}
}

// Encodings Rune can receive for one key press. Bubble Tea requests xterm
// modifyOtherKeys 2 and kitty flag 1 (disambiguate); numpad mode adds kitty
// flags 8 and 16 (report all keys, associated text) and DECKPAM. Windows
// Terminal sets the Num Lock bit (+128) on every key under flag 8. win32 is
// the record form ultraviolet serializes from the Windows console API
// (terminal_reader_windows.go).
const (
	encLegacy    = "legacy"
	encMOK2      = "mok2"
	encKitty1    = "kitty1"
	encKitty25   = "kitty25"
	encKitty25NL = "kitty25+numlock"
	encWin32     = "win32"
)

// keyEncodingCases lists one key press per row with the bytes each encoding
// sends for it. Every encoding of a row must decode to the same name.
//
// Sources: "spec" is the kitty keyboard protocol document; "WT test" is
// Windows Terminal's kittyKeyboardProtocol.cpp table (French AZERTY), with
// the flag 16 text and Num Lock bits added as its encoder does; "WT" is
// derived from Windows Terminal 1.25.2733's encoder (terminalInput.cpp,
// _encodeKitty); "xterm" is xterm's documented CSI 27;mod;code~ form;
// "inferred" follows a documented format, but no source shows a terminal
// sending it. Legacy and kitty1 text rows are the typed UTF-8 text, which
// both protocols send for unmodified and Shift-only text keys. The win32
// row is ultraviolet's own serialization of a console input record.
var keyEncodingCases = []struct {
	name, want string
	enc        map[string]string
}{
	{"norwegian shift+| types §", "§", map[string]string{
		encLegacy: "§", encKitty1: "§",
		encKitty25: "\x1b[124;2;167u", encKitty25NL: "\x1b[124;130;167u", // WT
		encMOK2: "\x1b[27;2;167~", // inferred
	}},
	{"us shift+1 types !", "!", map[string]string{
		encLegacy: "!", encKitty1: "!",
		encKitty25: "\x1b[49;2;33u", encKitty25NL: "\x1b[49;130;33u", // WT
		encMOK2: "\x1b[27;2;33~", // inferred
	}},
	{"french shift+1 types !", "!", map[string]string{
		encLegacy: "!", encKitty25: "\x1b[224;2;33u", // WT test "K|T Shift+1"
	}},
	{"shift+a", "shift+a", map[string]string{
		encLegacy: "A", encKitty1: "A",
		encKitty25: "\x1b[97;2;65u", encKitty25NL: "\x1b[97;130;65u", // spec, WT test "K|T Shift+a"
		encMOK2: "\x1b[27;2;65~", // inferred
	}},
	{"caps lock a", "shift+a", map[string]string{
		encLegacy: "A", encKitty1: "A",
		encKitty25: "\x1b[97;65;65u", encKitty25NL: "\x1b[97;193;65u", // WT test "K CapsLock+NumLock+a"
	}},
	{"shift+ø", "shift+ø", map[string]string{
		encLegacy: "Ø", encKitty1: "Ø", encKitty25NL: "\x1b[248;130;216u", // WT
	}},
	{"cyrillic letter", "ф", map[string]string{
		encLegacy: "ф", encKitty1: "ф", encKitty25NL: "\x1b[1092;129;1092u", // WT
	}},
	{"altgr+2 types @", "@", map[string]string{
		encLegacy: "@", encKitty1: "@",
		encKitty25: "\x1b[64;;64u", encKitty25NL: "\x1b[64;129;64u", // WT: AltGr is a layer, not Ctrl+Alt
		encWin32: "\x1b[50;3;64;1;41;1_", // Left Ctrl, Right Alt, Num Lock
	}},
	{"dead key ¨ then e types ë", "ë", map[string]string{
		// WT: the dead key itself sends nothing. Whether its base key is
		// reported as "e" or "ë" is inferred; either names the press "ë".
		encLegacy: "ë", encKitty1: "ë", encKitty25NL: "\x1b[101;129;235u",
	}},
	{"space", "space", map[string]string{
		encLegacy: " ", encKitty1: " ", encKitty25NL: "\x1b[32;129;32u", // WT
	}},
	{"shift+space", "space", map[string]string{
		encLegacy: " ", encKitty1: " ", encKitty25NL: "\x1b[32;130;32u", // WT
	}},
	{"ctrl+a", "ctrl+a", map[string]string{
		encLegacy: "\x01", encKitty1: "\x1b[97;5u", // spec, WT test "D Ctrl+a"
		encKitty25NL: "\x1b[97;133u",  // WT test "K|T Ctrl+a"
		encMOK2:      "\x1b[27;5;97~", // xterm
	}},
	{"alt+a", "alt+a", map[string]string{
		encLegacy: "\x1ba", encKitty1: "\x1b[97;3u", // spec
		encKitty25NL: "\x1b[97;131;97u", // WT test "K Alt+a"
		encMOK2:      "\x1b[27;3;97~",   // xterm
	}},
	{"shift+tab", "shift+tab", map[string]string{
		encLegacy: "\x1b[Z", encKitty1: "\x1b[9;2u", encKitty25NL: "\x1b[9;130u", // WT test "K Shift+Tab"
	}},
	{"numpad 8", "numpad8", map[string]string{
		// Legacy is DECKPAM; kitty follows WT test "D Numpad5" with Num Lock.
		encLegacy: "\x1bOx", encKitty1: "\x1b[57407;129u", encKitty25NL: "\x1b[57407;129;56u",
	}},
}

// Known gaps:
//   - Alt with a shifted symbol is "alt+§" in legacy input (ESC §) but
//     "alt+shift+|" under kitty, which sends no text for Alt chords. Naming
//     it by the symbol needs the shifted key from ultraviolet.
//   - Kitty key number 0 ("CSI 0;;229u", text with no known key) decodes as
//     Ctrl+Space carrying the text and is named "ctrl+space".

func TestKeyNamesMatchAcrossEncodings(t *testing.T) {
	for _, tc := range keyEncodingCases {
		for _, enc := range slices.Sorted(maps.Keys(tc.enc)) {
			raw := tc.enc[enc]
			if names := decodedKeyNames(t, raw); !slices.Equal(names, []string{tc.want}) {
				t.Errorf("%s/%s: %q names %q, want %q", tc.name, enc, raw, names, tc.want)
			}
		}
	}
}

// decodedKeyNames runs raw terminal input through ultraviolet's decoder and
// returns the name of each key press. Modifier and lock key presses, which
// kitty flag 8 reports, are omitted.
func decodedKeyNames(t *testing.T, raw string) []string {
	t.Helper()
	var d uv.EventDecoder
	var names []string
	for buf := []byte(raw); len(buf) > 0; {
		n, ev := d.Decode(buf)
		if n == 0 {
			t.Fatalf("decoder stalled on %q", buf)
		}
		buf = buf[n:]
		key, ok := ev.(uv.KeyPressEvent)
		if !ok || (key.Code >= tea.KeyLeftShift && key.Code <= tea.KeyIsoLevel5Shift) ||
			key.Code == tea.KeyCapsLock || key.Code == tea.KeyNumLock || key.Code == tea.KeyScrollLock {
			continue
		}
		names = append(names, keyToString(tea.KeyPressMsg(key)))
	}
	return names
}

// TestCapturedKeyNamesMatch checks real captures written by keymatrix.py into
// testdata/keycaptures/*.jsonl, one object per line: {"mode", "layout",
// "label", "reads": [{"bytes": raw bytes as latin-1}]}. A label must name the
// same keys with numpad mode off and on. Numpad labels ("np...") are exempt:
// numpad mode exists to tell those keys apart.
func TestCapturedKeyNamesMatch(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "keycaptures", "*.jsonl"))
	if len(files) == 0 {
		t.Skip("no captures in testdata/keycaptures")
	}
	names := map[string]map[string][]string{} // layout/label -> mode -> names
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(strings.NewReader(string(data)))
		for lines.Scan() {
			var rec struct {
				Mode, Layout, Label string
				Reads               []struct{ Bytes string }
			}
			if err := json.Unmarshal(lines.Bytes(), &rec); err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			if (rec.Mode != "off" && rec.Mode != "on") || strings.HasPrefix(rec.Label, "_") ||
				strings.HasPrefix(rec.Label, "np") {
				continue
			}
			var raw []byte
			for _, read := range rec.Reads {
				for _, r := range read.Bytes {
					raw = append(raw, byte(r))
				}
			}
			key := rec.Layout + "/" + rec.Label
			if names[key] == nil {
				names[key] = map[string][]string{}
			}
			names[key][rec.Mode] = decodedKeyNames(t, string(raw))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(names)) {
		off, on := names[key]["off"], names[key]["on"]
		t.Logf("%s: off %q, on %q", key, off, on)
		if off != nil && on != nil && !slices.Equal(off, on) {
			t.Errorf("%s: numpad mode off names %q, on names %q", key, off, on)
		}
	}
}

// A Norwegian bind on "§" fires whether the press arrives as text (numpad
// mode off) or as kitty flag 25's layout key, Shift, and text (numpad mode
// on). The decoded name was "shift+|" in the second case.
func TestTextBindFiresInBothNumpadModes(t *testing.T) {
	for _, raw := range []string{"§", "\x1b[124;130;167u"} {
		h := newControllerHarness()
		h.in.setBindings(input.Bindings{"§": {Enabled: true}})
		h.in.handleKey(decodeKeyPress(t, raw))
		if binds := h.executeBinds(); !slices.Equal(binds, []ui.ExecuteBindMsg{"§"}) || h.in.value() != "" {
			t.Fatalf("%q: binds %v, draft %q", raw, binds, h.in.value())
		}
	}
}

func TestTextInputActionFiresInBothNumpadModes(t *testing.T) {
	for _, raw := range []string{"!", "\x1b[49;130;33u"} {
		h := newControllerHarness()
		h.in.setBindings(input.Bindings{"!": {Action: "input.toggle_mode", Enabled: true}})
		before := h.in.submissionMode
		h.in.handleKey(decodeKeyPress(t, raw))
		if h.in.submissionMode == before || h.in.value() != "" {
			t.Fatalf("%q: mode stayed %v, draft %q", raw, before, h.in.value())
		}
	}
}

// One name per press: the layout key and Shift do not also name a text key,
// or the bind would again depend on numpad mode.
func TestTextKeyHasNoPhysicalActionName(t *testing.T) {
	h := newControllerHarness()
	h.in.setBindings(input.Bindings{"shift+1": {Action: "input.toggle_mode", Enabled: true}})
	before := h.in.submissionMode
	h.in.handleKey(decodeKeyPress(t, "\x1b[49;130;33u"))
	if h.in.submissionMode != before || h.in.value() != "!" {
		t.Fatalf("shift+1 action ran: mode %v, draft %q", h.in.submissionMode, h.in.value())
	}
}

func decodeKeyPress(t *testing.T, raw string) tea.KeyPressMsg {
	t.Helper()
	var d uv.EventDecoder
	n, ev := d.Decode([]byte(raw))
	key, ok := ev.(uv.KeyPressEvent)
	if !ok || n != len(raw) {
		t.Fatalf("%q decodes to %#v after %d bytes", raw, ev, n)
	}
	return tea.KeyPressMsg(key)
}
