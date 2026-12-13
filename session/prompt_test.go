package session

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	runetext "github.com/mmcdole/rune/text"
)

// --- Partial-line buffer ---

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

// --- Prompt display and submission ---

func TestFragmentedLineUsesCumulativePromptUpdatesThenOneOutput(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	if err := s.engine.DoString("observe line lifecycle", `
		updates = {}
		outputs = {}
		rune.hooks.on("prompt", function(line, confirmed)
			updates[#updates + 1] = { text = line:clean(), confirmed = confirmed }
		end)
		rune.hooks.on("output", function(line)
			outputs[#outputs + 1] = line:clean()
		end)
	`); err != nil {
		t.Fatal(err)
	}

	serverData(s, "User")
	serverData(s, "name:")
	serverData(s, " accepted\r\n")

	assertSessionLua(t, s.engine, `
		assert(#updates == 2, "updates: " .. #updates)
		assert(updates[1].text == "User" and updates[1].confirmed == false)
		assert(updates[2].text == "Username:" and updates[2].confirmed == false)
		assert(#outputs == 1 and outputs[1] == "Username: accepted")
	`)
	if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"Username: accepted"}) {
		t.Fatalf("printed = %q, want completed line once", printed)
	}
	if s.prompt.active || s.partialLine.peek() != "" {
		t.Fatalf("completed line left current state: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
	}
}

func TestSubmissionCommitsLatestPartialLineBeforeLocalOutput(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	serverData(s, "What is your ")
	if prompts := uiMock.drainPrompts(); len(prompts) != 1 || prompts[0] != "What is your " {
		t.Fatalf("first prompt update = %q", prompts)
	}

	serverData(s, "name:")
	if prompts := uiMock.drainPrompts(); len(prompts) != 1 || prompts[0] != "What is your name:" {
		t.Fatalf("expected updated prompt overlay, got %v", prompts)
	}
	uiMock.drainDisplayEvents()
	userInput(s, "/help")

	events := uiMock.drainDisplayEvents()
	if len(events) == 0 || events[0] != "commit:What is your name:" {
		t.Fatalf("first submission display event = %q, want prompt commit", events)
	}
	plainEvents := make([]string, len(events))
	for i, event := range events {
		plainEvents[i] = runetext.StripANSI(event)
	}
	if !contains(plainEvents, "print:> /help") || !contains(plainEvents, "print:[Commands]") {
		t.Fatalf("submission output missing after commit: %q", events)
	}
	if sent := net.drainSent(); len(sent) != 0 {
		t.Fatalf("local /help sent game data: %q", sent)
	}
	if s.prompt.active || s.partialLine.peek() != "" {
		t.Fatalf("submission left partial line: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
	}

	completeLine(s, "Welcome")
	if printed := uiMock.drainPrinted(); !contains(printed, "Welcome") || contains(printed, "What is your name:Welcome") {
		t.Fatalf("post-submission output reused committed prefix: %q", printed)
	}
}

func TestEverySubmissionFinishesPartialLine(t *testing.T) {
	tests := []struct {
		name      string
		connected bool
		localEcho bool
		setupLua  string
		input     string
		wantError bool
	}{
		{
			name:      "echo disabled",
			connected: true,
			input:     "/help",
		},
		{
			name:      "input hook consumes submission",
			connected: true,
			localEcho: true,
			setupLua: `
				rune.hooks.on("input", function()
					return false
				end, { priority = 1 })
			`,
			input: "consumed",
		},
		{
			name:      "eventual game send fails",
			localEcho: true,
			input:     "look",
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, net, uiMock := newTestSession(t)
			net.connected = tt.connected
			if !tt.localEcho {
				serverWire(s, []byte{bIAC, bWILL, optEcho})
			}
			if tt.setupLua != "" {
				if err := s.engine.DoString("consume input", tt.setupLua); err != nil {
					t.Fatal(err)
				}
			}

			serverData(s, "Question:")
			uiMock.drainPrinted()
			uiMock.drainPrompts()
			userInput(s, tt.input)

			if s.prompt.active || s.partialLine.peek() != "" {
				t.Fatalf("submission left partial line: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
			}
			printed := uiMock.drainPrinted()
			if !contains(printed, "Question:") {
				t.Fatalf("submission did not commit partial line: %q", printed)
			} else if tt.wantError && !contains(printed, "not connected") {
				t.Fatalf("failed game send did not report error: %q", printed)
			}
			if !tt.localEcho {
				for _, line := range printed {
					if runetext.StripANSI(line) == "> "+tt.input {
						t.Fatalf("echo-disabled submission was displayed: %q", printed)
					}
				}
			}
		})
	}
}

func TestGAAndEORConfirmAndConsumeCurrentPrompt(t *testing.T) {
	for _, tt := range []struct {
		name     string
		boundary func(*Session)
	}{
		{"GA", serverGA},
		{"EOR", serverEOR},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _, uiMock := newTestSession(t)
			if err := s.engine.DoString("observe confirmation", `
				flags = {}
				rune.hooks.on("prompt", function(line, confirmed)
					flags[#flags + 1] = confirmed
				end)
			`); err != nil {
				t.Fatal(err)
			}

			serverData(s, "HP:100>")
			tt.boundary(s)
			assertSessionLua(t, s.engine, `
				assert(#flags == 2, "flags: " .. #flags)
				assert(flags[1] == false and flags[2] == true)
			`)
			if s.partialLine.peek() != "" || !s.prompt.active || !s.prompt.confirmed {
				t.Fatalf("confirmed prompt state = prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
			}

			uiMock.drainPrinted()
			completeLine(s, "A bell rings.")
			if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"HP:100>", "A bell rings."}) {
				t.Fatalf("printed = %q", printed)
			}
		})
	}
}

// --- Prompt triggers and rewrites ---

func TestOncePromptTriggerUsesFirstMatchingObservation(t *testing.T) {
	for _, tt := range []struct {
		name          string
		deliver       func(*Session)
		wantConfirmed bool
	}{
		{
			name: "same batch is confirmed",
			deliver: func(s *Session) {
				serverWire(s, append([]byte("Username:"), bIAC, bGA))
			},
			wantConfirmed: true,
		},
		{
			name: "later boundary follows partial match",
			deliver: func(s *Session) {
				serverData(s, "Username:")
				serverGA(s)
			},
			wantConfirmed: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _, _ := newTestSession(t)
			if err := s.engine.DoString("once prompt trigger", `
				trigger_flags = {}
				hook_flags = {}
				rune.trigger.exact("Username:", function(_, ctx)
					trigger_flags[#trigger_flags + 1] = ctx.confirmed
				end, { on = "prompt", once = true })
				rune.hooks.on("prompt", function(_, confirmed)
					hook_flags[#hook_flags + 1] = confirmed
				end, { priority = 200 })
			`); err != nil {
				t.Fatal(err)
			}

			tt.deliver(s)
			want := "false"
			if tt.wantConfirmed {
				want = "true"
			}
			assertSessionLua(t, s.engine, `
				assert(#trigger_flags == 1, "once trigger fires: " .. #trigger_flags)
				assert(trigger_flags[1] == `+want+`, "unexpected first observation")
				assert(#rune.trigger.list() == 0, "once trigger remained registered")
				assert(hook_flags[#hook_flags] == true, "independent hook missed confirmation")
			`)
		})
	}
}

func TestConfirmedPromptBatchFinishesAfterRewriteOrGag(t *testing.T) {
	tests := []struct {
		name        string
		setup       string
		prompt      string
		wantSend    string
		wantCommit  string
		wantPrinted []string
	}{
		{
			name: "rewrite",
			setup: `
				rune.trigger.exact("Username:", "player", { on = "prompt" })
				rune.hooks.on("prompt", function(line, confirmed)
					assert(confirmed == true)
					return "Final login prompt"
				end, { priority = 200 })
			`,
			prompt:      "Username:",
			wantSend:    "player",
			wantCommit:  "commit:Final login prompt",
			wantPrinted: []string{"Final login prompt"},
		},
		{
			name: "gag",
			setup: `
				rune.trigger.exact("Password:", "secret", {
					on = "prompt",
					gag = true,
				})
			`,
			prompt:     "Password:",
			wantSend:   "secret",
			wantCommit: "commit:",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, net, uiMock := newTestSession(t)
			net.connected = true
			if err := s.engine.DoString("confirmed prompt action", tt.setup); err != nil {
				t.Fatal(err)
			}
			uiMock.drainDisplayEvents()

			serverWire(s, append([]byte(tt.prompt), bIAC, bGA))

			if sent := net.drainSent(); !slices.Equal(sent, []string{tt.wantSend}) {
				t.Fatalf("sent = %q", sent)
			}
			if printed := uiMock.drainPrinted(); !slices.Equal(printed, tt.wantPrinted) {
				t.Fatalf("printed = %q, want %q", printed, tt.wantPrinted)
			}
			commits := 0
			for _, event := range uiMock.drainDisplayEvents() {
				if event == tt.wantCommit {
					commits++
				}
			}
			if commits != 1 {
				t.Fatalf("final prompt committed %d times, want once", commits)
			}
			if s.prompt.active || s.partialLine.peek() != "" {
				t.Fatalf("finished prompt remained active: prompt=%+v line=%q", s.prompt, s.partialLine.peek())
			}
		})
	}
}

// --- Delimiters and contentless lines ---

func TestTrailingBareCRIsImmediateOutputNotPrompt(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	uiMock.drainPrompts()
	if err := s.engine.DoString("observe trailing bare CR", `
		prompts = 0
		outputs = {}
		rune.hooks.on("prompt", function() prompts = prompts + 1 end)
		rune.hooks.on("output", function(line) outputs[#outputs + 1] = line:clean() end)
	`); err != nil {
		t.Fatal(err)
	}

	serverData(s, "complete\r")
	serverData(s, "\nnext\r")

	assertSessionLua(t, s.engine, `
		assert(prompts == 0, "prompt callbacks: " .. prompts)
		assert(#outputs == 2 and outputs[1] == "complete" and outputs[2] == "next")
	`)
	if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"complete", "next"}) {
		t.Fatalf("printed = %q", printed)
	}
	if prompts := uiMock.drainPrompts(); len(prompts) != 0 {
		t.Fatalf("ordinary lines produced prompt updates: %q", prompts)
	}
}

func TestEmptyPromptBoundaryDoesNothing(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	serverGA(s)
	serverEOR(s)
	if s.prompt.active || s.partialLine.peek() != "" {
		t.Fatalf("empty boundaries changed partial line: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
	}
	if printed := uiMock.drainPrinted(); len(printed) != 0 {
		t.Fatalf("empty boundaries printed %q", printed)
	}
}

func TestCRBeforePromptBoundaryIsAlwaysAnOrdinaryLine(t *testing.T) {
	for _, tt := range []struct {
		name    string
		deliver func(*Session)
	}{
		{
			name: "same batch",
			deliver: func(s *Session) {
				serverWire(s, append([]byte("complete\r"), bIAC, bGA))
			},
		},
		{
			name: "separate batches",
			deliver: func(s *Session) {
				serverData(s, "complete\r")
				serverGA(s)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _, uiMock := newTestSession(t)
			if err := s.engine.DoString("observe CR classification", `
				prompt_count = 0
				rune.hooks.on("prompt", function() prompt_count = prompt_count + 1 end)
			`); err != nil {
				t.Fatal(err)
			}

			tt.deliver(s)
			serverData(s, "\nnext\r\n")
			if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"complete", "next"}) {
				t.Fatalf("printed = %q, want complete and next", printed)
			}
			assertSessionLua(t, s.engine, `assert(prompt_count == 0)`)
		})
	}
}

// Bytes after the last delimiter that print nothing are the start of the next
// line, not a prompt: no prompt hook, overlay, or commit, and the next line's
// raw text begins with them unchanged.
func TestContentlessTailIsNotAPrompt(t *testing.T) {
	const reset = "\x1b[0m"
	for _, tt := range []struct {
		name    string
		deliver func(*Session) // server bytes after "Hello\r\n", then the local boundary
		wantRaw string         // raw text of the next server line, "Next"
	}{
		{
			name: "submission",
			deliver: func(s *Session) {
				serverData(s, reset)
				userInput(s, "look")
			},
			wantRaw: reset + "Next",
		},
		{
			name: "GA in the same batch",
			deliver: func(s *Session) {
				serverWire(s, append([]byte(reset), bIAC, bGA))
				userInput(s, "look")
			},
			wantRaw: reset + "Next",
		},
		{
			name: "EOR in a later batch",
			deliver: func(s *Session) {
				serverData(s, reset)
				serverEOR(s)
				userInput(s, "look")
			},
			wantRaw: reset + "Next",
		},
		{
			name: "non-SGR escapes",
			deliver: func(s *Session) {
				serverData(s, "\x1b]0;title\x07\x1b[2J")
				userInput(s, "look")
			},
			wantRaw: "\x1b]0;title\x07\x1b[2JNext",
		},
		{
			name: "escape split across reads",
			deliver: func(s *Session) {
				serverData(s, "\x1b[1;3")
				userInput(s, "look")
				serverData(s, "1m")
			},
			wantRaw: "\x1b[1;31mNext",
		},
		{
			name: "accepted send from an output trigger in the same batch",
			deliver: func(s *Session) {
				serverData(s, "E2E-SEND\r\n"+reset)
			},
			wantRaw: reset + "Next",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, net, uiMock := newTestSession(t)
			net.connected = true
			if err := s.engine.DoString("observe", `
				prompts = 0
				raws = {}
				rune.hooks.on("prompt", function() prompts = prompts + 1 end)
				rune.hooks.on("output", function(line) raws[#raws + 1] = line:raw() end)
				rune.trigger.exact("E2E-SEND", "look")
			`); err != nil {
				t.Fatal(err)
			}

			uiMock.drainDisplayEvents()
			completeLine(s, "Hello")
			tt.deliver(s)
			for _, event := range uiMock.drainDisplayEvents() {
				if event != "print:Hello" && event != "print:E2E-SEND" && runetext.StripANSI(event) != "print:> look" {
					t.Fatalf("contentless tail reached the display: %q", event)
				}
			}
			if sent := net.drainSent(); !contains(sent, "look") {
				t.Fatalf("sent = %q, want look", sent)
			}

			completeLine(s, "Next")
			assertSessionLua(t, s.engine, `
				assert(prompts == 0, "prompt hook ran " .. prompts)
				assert(raws[#raws] == `+luaString(tt.wantRaw)+`, raws[#raws])
			`)
		})
	}
}

// luaString renders s as a Lua string literal that every backend reads back
// byte for byte.
func luaString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		fmt.Fprintf(&b, "\\%d", s[i])
	}
	b.WriteByte('"')
	return b.String()
}

// A server-delimited line is a line even when it prints nothing.
func TestDelimitedContentlessLineIsABlankLine(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	serverData(s, "\x1b[0m\r\n")
	if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"\x1b[0m"}) {
		t.Fatalf("printed = %q, want one blank row", printed)
	}
}

// A prompt rewritten to text with no content is gagged in scrollback.
func TestPromptRewrittenWithoutContentCommitsNoRow(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("rewrite", `
		rune.hooks.on("prompt", function() return "\27[0m" end, { priority = 1 })
	`); err != nil {
		t.Fatal(err)
	}
	serverData(s, "HP> ")
	uiMock.drainPrinted()
	userInput(s, "look")
	if printed := uiMock.drainPrinted(); len(printed) != 1 || runetext.StripANSI(printed[0]) != "> look" {
		t.Fatalf("printed = %q, want only local echo (no committed prompt row)", printed)
	}
}
