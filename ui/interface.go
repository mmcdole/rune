package ui

import "github.com/mmcdole/rune/input"

// UI is the Session-facing display and input contract.
type UI interface {
	Run() error
	Quit()

	// Input/Output
	Events() <-chan UIEvent
	Print(text string)
	Echo(text string)
	SetPrompt(text string)
	CommitPrompt(text string)
	// Draft edits carry Session's revision for that edit. The UI echoes the
	// latest revision it has applied in InputChangedMsg and CursorMovedMsg.
	SetInput(text string, rev uint64)
	SetInputSubmission(submission input.Submission, rev uint64)

	// Updates
	UpdateBars(content map[string]BarContent)
	UpdateBinds(keys input.Bindings)
	// UpdateLayout takes a tree produced by NormalizeLayoutTree: valid, with
	// every child's size resolved.
	UpdateLayout(layout LayoutTree)
	UpdateConfig(cfg Config)

	// Components
	ShowPicker(opts PickerOptions)
	ShowSearch(opts SearchOptions)
	SetClipboard(text string)
	WritePane(name, text string)
	ReplacePane(name, text string)
	ClearPane(name string)

	// Input primitives. Cursor positions are zero-based rune offsets.
	InputSetCursor(pos int, rev uint64)
	OpenEditor(initial string) (string, bool)

	// ScrollPane moves a named pane's scroll position. Lines applies to
	// PaneScrollUp and PaneScrollDown only.
	ScrollPane(name string, op PaneScrollOp, lines int)
}

// PaneScrollOp is one way to move a pane's scroll position.
type PaneScrollOp uint8

const (
	PaneScrollUp       PaneScrollOp = iota // back toward older rows
	PaneScrollDown                         // forward toward newer rows
	PaneScrollToTop                        // to the oldest row
	PaneScrollToBottom                     // back to live tailing
)
