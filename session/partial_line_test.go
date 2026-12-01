package session

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPartialLineBufferExtractsLinesAndPromptBoundaryTail(t *testing.T) {
	var partialLine partialLineBuffer

	lines := partialLine.appendData([]byte("line1\r\nline2\nline3"))
	if len(lines) != 2 || lines[0] != "line1" || lines[1] != "line2" {
		t.Fatalf("lines = %q, want [line1 line2]", lines)
	}
	if got := partialLine.peek(); got != "line3" {
		t.Fatalf("partial = %q, want line3", got)
	}

	if text := partialLine.take(); text != "line3" {
		t.Fatalf("prompt boundary = %q, want line3", text)
	}
	if got := partialLine.peek(); got != "" {
		t.Fatalf("partial after consume = %q, want empty", got)
	}
}

func TestPartialLineBufferDelimitersAcrossChunks(t *testing.T) {
	tests := []struct {
		name    string
		chunks  []string
		lines   []string
		partial string
	}{
		{"CRLF", []string{"a\r\nb\r\n"}, []string{"a", "b"}, ""},
		{"LF", []string{"a\nb\n"}, []string{"a", "b"}, ""},
		{"LFCR", []string{"a\n\rb\n\r"}, []string{"a", "b"}, ""},
		{"Mixed", []string{"a\r\nb\nc\n\r"}, []string{"a", "b", "c"}, ""},
		{"BareCR", []string{"prompt> \rline\r\n"}, []string{"prompt> ", "line"}, ""},
		{"BareCRRun", []string{"a\r\rb\n"}, []string{"a", "", "b"}, ""},
		{"BlankLines", []string{"a\r\n\r\nb\r\n"}, []string{"a", "", "b"}, ""},
		{"CRLFSplit", []string{"abc\r", "\ndef\r\n"}, []string{"abc", "def"}, ""},
		{"LFCRSplit", []string{"abc\n", "\rdef\n"}, []string{"abc", "def"}, ""},
		{"BareCRThenText", []string{"abc\r", "def\r\n"}, []string{"abc", "def"}, ""},
		{"TrailingCRCompletesLine", []string{"abc\r"}, []string{"abc"}, ""},
		{"CRLFBytewise", []string{"a", "\r", "\n", "b", "\r", "\n"}, []string{"a", "b"}, ""},
		{"LFCRBytewise", []string{"a", "\n", "\r", "b", "\n"}, []string{"a", "b"}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var partialLine partialLineBuffer
			var lines []string
			for _, chunk := range tt.chunks {
				lines = append(lines, partialLine.appendData([]byte(chunk))...)
			}
			if !slices.Equal(lines, tt.lines) {
				t.Fatalf("lines = %q, want %q", lines, tt.lines)
			}
			if got := partialLine.peek(); got != tt.partial {
				t.Fatalf("partial = %q, want %q", got, tt.partial)
			}
		})
	}
}

func TestPartialLinePromptBoundaryAfterCRHasNoPrompt(t *testing.T) {
	var partialLine partialLineBuffer
	if lines := partialLine.appendData([]byte("complete line\r")); len(lines) != 1 || lines[0] != "complete line" {
		t.Fatalf("lines before boundary = %q, want [complete line]", lines)
	}
	if got := partialLine.take(); got != "" {
		t.Fatalf("boundary = %q, want empty", got)
	}
	if lines := partialLine.appendData([]byte("\nnext line\r\n")); len(lines) != 1 || lines[0] != "next line" {
		t.Fatalf("lines after boundary = %q, want [next line]", lines)
	}
}

func TestPartialLineBufferDiscard(t *testing.T) {
	var partialLine partialLineBuffer
	if lines := partialLine.appendData([]byte("prompt>")); len(lines) != 0 {
		t.Fatalf("lines before discard = %q, want none", lines)
	}
	if got := partialLine.peek(); got != "prompt>" {
		t.Fatalf("partial = %q, want prompt>", got)
	}

	partialLine.discard()

	if got := partialLine.peek(); got != "" {
		t.Fatalf("partial after discard = %q, want empty", got)
	}
	if lines := partialLine.appendData([]byte("next\r\n")); len(lines) != 1 || lines[0] != "next" {
		t.Fatalf("lines after discard = %q, want [next]", lines)
	}
}

// Bytes without content are not a partial line: prompt boundaries and local
// boundaries leave them to begin the next line.
func TestPartialLineBufferKeepsContentlessTailForNextLine(t *testing.T) {
	var partialLine partialLineBuffer
	partialLine.appendData([]byte("done\r\n\x1b[0m\x1b["))

	if got := partialLine.peek(); got != "" {
		t.Fatalf("peek = %q, want no partial line", got)
	}
	if got := partialLine.take(); got != "" {
		t.Fatalf("take = %q, want no partial line", got)
	}
	partialLine.discard()

	if lines := partialLine.appendData([]byte("1mnext\r\n")); len(lines) != 1 || lines[0] != "\x1b[0m\x1b[1mnext" {
		t.Fatalf("next line = %q, want escapes kept at its start", lines)
	}
}

func TestPartialLineBufferResetClearsDelimiterState(t *testing.T) {
	var partialLine partialLineBuffer
	partialLine.appendData([]byte("old\r"))
	partialLine.reset()

	if lines := partialLine.appendData([]byte("\nnew\n")); len(lines) != 2 || lines[0] != "" || lines[1] != "new" {
		t.Fatalf("new connection lines = %q, want [\"\" new]", lines)
	}
}

// FuzzPartialLineChunking: completed lines and the remaining partial line do
// not depend on how server data is split into events.
//
//	go test ./session -run '^$' -fuzz FuzzPartialLineChunking -fuzztime 2m
func FuzzPartialLineChunking(f *testing.F) {
	data, err := os.ReadFile(filepath.Join("..", "test", "replay", "testdata", "session.bin"))
	if err != nil {
		f.Fatal(err)
	}
	for start := 0; start < len(data) && start < 40000; start += 1999 {
		seed := data[start:min(len(data), start+400)]
		f.Add(seed, uint16(len(seed)/2))
	}
	f.Add([]byte("a\r\r\nb\n\r\rc"), uint16(2))
	f.Add([]byte("x\n\ry\r"), uint16(2))
	f.Fuzz(func(t *testing.T, data []byte, at uint16) {
		i := int(at) % (len(data) + 1)
		run := func(parts ...[]byte) string {
			var b partialLineBuffer
			var lines []string
			for _, p := range parts {
				lines = append(lines, b.appendData(bytes.Clone(p))...)
			}
			return strings.Join(lines, "\x00") + "\x01" + b.peek()
		}
		if whole, split := run(data), run(data[:i], data[i:]); whole != split {
			t.Fatalf("split at %d changed lines:\nwhole %q\nsplit %q", i, whole, split)
		}
	})
}
