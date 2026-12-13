package tui

import (
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// BubbleTeaUI implements ui.UI with Bubble Tea.
type BubbleTeaUI struct {
	program    *tea.Program // Available to the editor after the model closes inputReady.
	inputReady chan struct{}
	output     io.Writer

	// Message queue - buffered channel drained by a single goroutine.
	// This decouples callers from tea.Program.Send() which can block.
	msgQueue chan tea.Msg

	// Events from UI to Session. One bounded queue preserves the order of
	// draft changes, submissions, binds, picker results, and window changes.
	events chan ui.UIEvent

	// Shutdown coordination
	done     chan struct{}
	doneOnce sync.Once

	keypadMu         sync.Mutex
	keypadConfigured bool
	keypadEnabled    bool
}

// Private Bubble Tea messages for Session -> UI updates that do not already
// have a distinct public payload type.

// printLineMsg carries text to append to scrollback: server lines, Lua
// output, and local echoes alike. It may contain newlines; the TUI splits
// and wraps it into rows.
type printLineMsg string

// setPromptMsg replaces the prompt overlay with a partial line or confirmed prompt.
type setPromptMsg string

// commitPromptMsg moves the prompt overlay to scrollback in one update.
type commitPromptMsg string

// paneWriteMsg appends a line to a named pane.
type paneWriteMsg struct {
	name string
	text string
}

// paneReplaceMsg empties a named pane and writes text in one update, so a
// redrawn status pane never renders an intermediate empty frame.
type paneReplaceMsg struct {
	name string
	text string
}

// paneClearMsg clears the contents of a named pane.
type paneClearMsg struct {
	name string
}

// paneScrollMsg moves a named pane's scroll position.
type paneScrollMsg struct {
	name  string
	op    ui.PaneScrollOp
	lines int
}

// updateBarsMsg pushes rendered bar content from Session to UI.
// Session runs Lua bar renderers and sends the result; UI just displays it.
type updateBarsMsg map[string]ui.BarContent

// setClipboardMsg asks the terminal to set the system clipboard
// (OSC 52). Sent from Session when Lua calls rune.clipboard.set().
type setClipboardMsg string

// setInputMsg sets the input line content.
// Sent from Session when Lua calls rune.input.set().
type setInputMsg struct {
	text string
	rev  uint64
}

// setInputSubmissionMsg restores both draft text and interpretation.
// History recall uses this for one-line verbatim entries that have no
// structural character from which the UI could infer draft editor mode.
type setInputSubmissionMsg struct {
	submission input.Submission
	rev        uint64
}

// setInputCursorMsg sets the widget cursor to a zero-based rune offset.
type setInputCursorMsg struct {
	pos int
	rev uint64
}

// NewBubbleTeaUI creates a new Bubble Tea-based UI.
func NewBubbleTeaUI() *BubbleTeaUI {
	return &BubbleTeaUI{
		msgQueue:   make(chan tea.Msg, 4096),
		events:     make(chan ui.UIEvent, 2048),
		inputReady: make(chan struct{}),
		done:       make(chan struct{}),
		output:     os.Stdout,
	}
}

func (b *BubbleTeaUI) newModel() *model {
	m := newModel(b.events)
	m.renderInterval = defaultRenderInterval
	m.loading = b.inputReady
	return m
}

// Run starts the TUI and blocks until exit.
func (b *BubbleTeaUI) Run() (err error) {
	select {
	case <-b.done:
		return nil // Quit won the race with Run.
	default:
	}

	m := b.newModel()
	program := tea.NewProgram(m, tea.WithOutput(b.output), tea.WithFPS(flushFPS))
	b.program = program

	defer func() {
		if resetErr := b.writeKeypadMode(false); err == nil {
			err = resetErr
		}
		// The queue is deliberately never closed: send races the done signal
		// in a select, and closing it would make a late Print panic.
		b.doneOnce.Do(func() {
			close(b.done)
		})
	}()

	// One goroutine owns delivery to Bubble Tea, including shutdown. Send
	// waits for Run to start, so a Quit during setup is delivered then.
	go func() {
		for {
			// Prefer shutdown even when the queue is full.
			select {
			case <-b.done:
				program.Quit()
				return
			default:
			}
			select {
			case <-b.done:
				program.Quit()
				return
			case msg := <-b.msgQueue:
				program.Send(msg)
			}
		}
	}()

	// Run blocks until quit
	_, err = program.Run()
	return err
}

// EnableInput follows the initial settings, bindings, layout and bars in the queue.
func (b *BubbleTeaUI) EnableInput() { b.send(inputReadyMsg{}) }

type inputReadyMsg struct{}

// Quit signals the TUI to exit.
func (b *BubbleTeaUI) Quit() {
	b.doneOnce.Do(func() {
		close(b.done)
	})
}

// Events returns the ordered stream of user actions and UI state changes.
func (b *BubbleTeaUI) Events() <-chan ui.UIEvent {
	return b.events
}

// Print appends server lines, Lua output, and local echoes to scrollback.
func (b *BubbleTeaUI) Print(text string) {
	b.send(printLineMsg(text))
}

// SetPrompt replaces the prompt overlay.
func (b *BubbleTeaUI) SetPrompt(text string) {
	b.send(setPromptMsg(text))
}

// CommitPrompt moves the prompt overlay to scrollback in one update.
func (b *BubbleTeaUI) CommitPrompt(text string) {
	b.send(commitPromptMsg(text))
}

// SetInput sets the input line content.
func (b *BubbleTeaUI) SetInput(text string, rev uint64) {
	b.send(setInputMsg{text: text, rev: rev})
}

// SetInputSubmission restores input text with an explicit interpretation.
func (b *BubbleTeaUI) SetInputSubmission(submission input.Submission, rev uint64) {
	b.send(setInputSubmissionMsg{submission: submission, rev: rev})
}

// SetInputCursor sets the widget cursor to a zero-based rune offset.
func (b *BubbleTeaUI) SetInputCursor(pos int, rev uint64) {
	b.send(setInputCursorMsg{pos: pos, rev: rev})
}

// WritePane writes a line to a named pane.
func (b *BubbleTeaUI) WritePane(name, text string) {
	b.send(paneWriteMsg{name: name, text: text})
}

// ReplacePane empties a named pane and writes text as one update.
func (b *BubbleTeaUI) ReplacePane(name, text string) {
	b.send(paneReplaceMsg{name: name, text: text})
}

// ClearPane clears the contents of a named pane.
func (b *BubbleTeaUI) ClearPane(name string) {
	b.send(paneClearMsg{name: name})
}

// ScrollPane moves a named pane's scroll position.
func (b *BubbleTeaUI) ScrollPane(name string, op ui.PaneScrollOp, lines int) {
	b.send(paneScrollMsg{name: name, op: op, lines: lines})
}

// UpdateBars sends rendered bar content from Session to UI.
func (b *BubbleTeaUI) UpdateBars(content map[string]ui.BarContent) {
	b.send(updateBarsMsg(content))
}

// UpdateBinds sends the current set of bound keys from Session to UI.
func (b *BubbleTeaUI) UpdateBinds(keys input.Bindings) {
	b.send(keys)
}

// UpdateLayout sends the canonical layout tree from Session to UI.
func (b *BubbleTeaUI) UpdateLayout(layout ui.LayoutTree) {
	b.send(layout)
}

// UpdateConfig sends UI-facing configuration from Session to UI.
func (b *BubbleTeaUI) UpdateConfig(cfg ui.Config) {
	keypadChanged := b.updateKeypadMode(cfg.Numpad)
	b.send(cfg)
	if keypadChanged {
		b.send(tea.RawMsg{Msg: keypadModeSequence(cfg.Numpad)})
	}
}

// ShowPicker displays a picker overlay with items.
func (b *BubbleTeaUI) ShowPicker(opts ui.PickerOptions) {
	b.send(opts)
}

// ShowSearch opens the scrollback-search overlay.
func (b *BubbleTeaUI) ShowSearch(opts ui.SearchOptions) {
	b.send(opts)
}

// SetClipboard asks the terminal to set the system clipboard.
func (b *BubbleTeaUI) SetClipboard(text string) {
	b.send(setClipboardMsg(text))
}

// OpenEditor opens $EDITOR with the given initial text.
// Returns the edited content and whether the edit was successful.
func (b *BubbleTeaUI) OpenEditor(initial string) (string, bool) {
	// This is synchronous - we need to suspend the TUI
	select {
	case <-b.inputReady:
	default:
		return "", false
	}
	program := b.program

	// Create temp file
	f, err := os.CreateTemp("", "rune-input-*.txt")
	if err != nil {
		return "", false
	}
	tmpPath := f.Name()
	defer os.Remove(tmpPath)
	if _, err := f.WriteString(initial); err != nil {
		_ = f.Close()
		return "", false
	}
	if err := f.Close(); err != nil {
		return "", false
	}

	// Suspend TUI
	err = program.ReleaseTerminal()
	_ = b.writeKeypadMode(false)
	if err != nil {
		return "", false
	}

	// Run editor. The fallback must exist on the platform: vi ships
	// with effectively every Unix, notepad with every Windows.
	editor := os.Getenv("EDITOR")
	if editor == "" {
		if runtime.GOOS == "windows" {
			editor = "notepad"
		} else {
			editor = "vi"
		}
	}
	cmd := exec.Command(editor, tmpPath)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()

	// Resume TUI
	restoreErr := program.RestoreTerminal()
	if restoreErr == nil {
		_ = b.writeKeypadMode(b.keypadMode())
	}
	if err != nil || restoreErr != nil {
		return "", false
	}

	content, err := os.ReadFile(tmpPath)
	if err != nil {
		return "", false
	}
	return normalizeEditorText(string(content)), true
}

// send queues a message for delivery to the Bubble Tea program.
// Blocks until message is queued - never drops messages.
// For a MUD client, dropping server output is unacceptable.
func (b *BubbleTeaUI) send(msg tea.Msg) {
	select {
	case <-b.done:
		return
	case b.msgQueue <- msg:
	}
}

func (b *BubbleTeaUI) writeKeypadMode(enabled bool) error {
	_, err := io.WriteString(b.output, keypadModeSequence(enabled))
	return err
}

func keypadModeSequence(enabled bool) string {
	if enabled {
		return ansi.KeypadApplicationMode
	}
	return ansi.KeypadNumericMode
}

func (b *BubbleTeaUI) updateKeypadMode(enabled bool) bool {
	b.keypadMu.Lock()
	defer b.keypadMu.Unlock()
	changed := !b.keypadConfigured || b.keypadEnabled != enabled
	b.keypadConfigured = true
	b.keypadEnabled = enabled
	return changed
}

func (b *BubbleTeaUI) keypadMode() bool {
	b.keypadMu.Lock()
	defer b.keypadMu.Unlock()
	return b.keypadEnabled
}

// normalizeEditorText converts platform newlines and removes exactly one
// trailing LF, which text editors conventionally use as the file terminator.
// All user-authored indentation, trailing spaces, tabs, and additional blank
// lines remain intact.
func normalizeEditorText(content string) string {
	return strings.TrimSuffix(input.NormalizeDraftText(content), "\n")
}
