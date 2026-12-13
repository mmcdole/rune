package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/network"
	"github.com/mmcdole/rune/session"
	"github.com/mmcdole/rune/ui"
)

func TestQuitBeforeRunDoesNotStartProgram(t *testing.T) {
	b := NewBubbleTeaUI()
	b.output = io.Discard
	b.Print("queued during boot")
	b.Quit()

	if err := b.Run(); err != nil {
		t.Fatalf("Run after Quit: %v", err)
	}
	if b.program != nil {
		t.Fatal("Run started a program after Quit")
	}
}

func TestKeypadModeSequence(t *testing.T) {
	if got := keypadModeSequence(true); got != ansi.KeypadApplicationMode {
		t.Fatalf("enabled keypad sequence = %q, want %q", got, ansi.KeypadApplicationMode)
	}
	if got := keypadModeSequence(false); got != ansi.KeypadNumericMode {
		t.Fatalf("disabled keypad sequence = %q, want %q", got, ansi.KeypadNumericMode)
	}
}

func TestUpdateConfigQueuesKeypadModeOnlyWhenItChanges(t *testing.T) {
	b := NewBubbleTeaUI()

	b.UpdateConfig(ui.Config{Numpad: false})
	if msg := <-b.msgQueue; msg != (ui.Config{Numpad: false}) {
		t.Fatalf("first queued message = %#v, want disabled config", msg)
	}
	if msg := <-b.msgQueue; msg != (tea.RawMsg{Msg: ansi.KeypadNumericMode}) {
		t.Fatalf("second queued message = %#v, want numeric keypad mode", msg)
	}

	b.UpdateConfig(ui.Config{KeepInput: true, Numpad: false})
	if msg := <-b.msgQueue; msg != (ui.Config{KeepInput: true, Numpad: false}) {
		t.Fatalf("unchanged keypad config message = %#v", msg)
	}
	if got := len(b.msgQueue); got != 0 {
		t.Fatalf("unchanged keypad mode queued %d extra messages", got)
	}

	b.UpdateConfig(ui.Config{KeepInput: true, Numpad: true})
	if msg := <-b.msgQueue; msg != (ui.Config{KeepInput: true, Numpad: true}) {
		t.Fatalf("enabled keypad config message = %#v", msg)
	}
	if msg := <-b.msgQueue; msg != (tea.RawMsg{Msg: ansi.KeypadApplicationMode}) {
		t.Fatalf("enabled keypad raw message = %#v, want application mode", msg)
	}
}

func TestWriteKeypadModeUsesProgramOutput(t *testing.T) {
	b := NewBubbleTeaUI()
	var output bytes.Buffer
	b.output = &output

	if err := b.writeKeypadMode(true); err != nil {
		t.Fatal(err)
	}
	if err := b.writeKeypadMode(false); err != nil {
		t.Fatal(err)
	}

	want := ansi.KeypadApplicationMode + ansi.KeypadNumericMode
	if got := output.String(); got != want {
		t.Fatalf("keypad lifecycle output = %q, want %q", got, want)
	}
}

func TestNormalizeEditorTextPreservesWhitespace(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "indentation and trailing spaces", in: "  first  \n\tsecond \n", want: "  first  \n\tsecond "},
		{name: "one blank line remains", in: "first\n\n", want: "first\n"},
		{name: "CRLF", in: "first\r\n\tsecond\r\n", want: "first\n\tsecond"},
		{name: "bare CR", in: "first\rsecond\r", want: "first\nsecond"},
		{name: "empty", in: "", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeEditorText(tt.in); got != tt.want {
				t.Fatalf("normalizeEditorText(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestReplacePaneQueuesOneMessage is the structural guarantee behind
// rune.pane.replace: the clear and the write cannot be split by a frame
// because they travel as one message.
func TestReplacePaneQueuesOneMessage(t *testing.T) {
	b := NewBubbleTeaUI()
	b.ReplacePane("status", "HP 10\nMP 5")
	if msg := <-b.msgQueue; msg != (paneReplaceMsg{name: "status", text: "HP 10\nMP 5"}) {
		t.Fatalf("queued %#v, want one paneReplaceMsg", msg)
	}
	if got := len(b.msgQueue); got != 0 {
		t.Fatalf("ReplacePane queued %d extra messages", got+1)
	}
}

// Exercise the real Session, bounded queue and Bubble Tea model without a TTY.
func TestStartupDrainsOutputBeforeEnablingInput(t *testing.T) {
	// Exceed the queue capacity, then fail. Both the diagnostic and the
	// ready hook's binding should reach the model before it accepts keys.
	const script = `
		for i = 1, 10000 do rune.echo("startup-" .. i) end
		rune.hooks.on("ready", function() rune.bind("f9", "input.submit") end)
		error("broken init")
	`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "init.lua"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	display := &replayUI{BubbleTeaUI: NewBubbleTeaUI(), term: newTerminalRecorder(), width: 80, height: 24}
	s := session.New(network.NewTCPClient(), display, session.Config{ConfigDir: dir})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	select {
	case <-display.inputReady:
	case err := <-done:
		t.Fatalf("session stopped before enabling input: %v", err)
	case <-ctx.Done():
		t.Fatal("startup stalled")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown stalled")
	}
	m := display.probe.model
	sb := m.output.scrollback
	if m.input.keys["f9"].Action != "input.submit" {
		t.Fatal("ready hook binding missing")
	}
	var diagnostic bool
	count := 0
	for i := 0; i < sb.len(); i++ {
		line := sb.at(i)
		if strings.Contains(line, "[Script Error]") {
			diagnostic = true
		}
		if strings.HasPrefix(line, "startup-") {
			count++
			if line != fmt.Sprintf("startup-%d", count) {
				t.Fatalf("unexpected line %d: %q", count, line)
			}
		}
	}
	if count != 10000 {
		t.Fatalf("received %d startup lines", count)
	}
	if !diagnostic {
		t.Fatal("missing startup diagnostic")
	}
}
