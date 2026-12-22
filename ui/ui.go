// Package ui defines the Session-facing UI contract, layout tree, and UI event messages.
package ui

import "github.com/mmcdole/rune/input"

// UI is the Session-facing display and input contract.
// Run drains output while scripts load.
// Quit may be called concurrently and must unblock pending writes.
type UI interface {
	Run() error
	Quit()
	// EnableInput is called at most once, after startup publishes its bindings.
	// Keys typed before then must wait for them.
	EnableInput()

	// Input/Output
	Events() <-chan UIEvent
	Print(text string)
	SetPrompt(text string)
	CommitPrompt(text string)
	// Draft edits carry Session's revision for that edit. The UI echoes the
	// latest revision it has applied in InputChangedMsg and CursorMovedMsg.
	// Cursor positions are zero-based rune offsets.
	SetInput(text string, rev uint64)
	SetInputSubmission(submission input.Submission, rev uint64)
	SetInputCursor(pos int, rev uint64)
	OpenEditor(initial string) (string, bool)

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
	// ScrollPane moves a named pane's scroll position. Lines applies to
	// PaneScrollUp and PaneScrollDown only.
	ScrollPane(name string, op PaneScrollOp, lines int)
}

// Config carries the UI-facing subset of Rune's typed configuration.
type Config struct {
	// KeepInput keeps a submitted command selected in the input line, so Enter
	// resends it and typing replaces it.
	KeepInput bool
	// Numpad enables terminal modes that preserve physical numpad keys. Rune
	// still accepts an already-distinct numpad event when this is false.
	Numpad bool
	// Mouse captures terminal mouse events so the wheel can scroll Rune's
	// viewport. When disabled, the terminal retains native text selection.
	Mouse bool
}

// BarContent holds the rendered content of a bar.
type BarContent struct {
	Left   string
	Center string
	Right  string
}

// PickerOptions configures a picker overlay opened by UI.ShowPicker.
type PickerOptions struct {
	Title      string       // Optional title/header for the picker (modal mode only)
	Items      []PickerItem // Items to display
	CallbackID int          // Opaque ID to track which Lua callback to run
	// Inline mode: picker filters based on input content, doesn't trap keys.
	// Modal mode (default): picker captures keyboard and has its own search field.
	Inline bool
	// DismissOnSpace closes an inline picker as soon as the input contains
	// a space - for pickers over single-token items (slash commands) where
	// a space means the user has committed and is typing arguments.
	DismissOnSpace bool
	// A delayed completion applies only while the draft still starts with this prefix.
	Prefix string
	// MatchDesc includes item descriptions in fuzzy matching.
	MatchDesc bool
}

// PickerItem represents an item for picker/selection UI. Text and Description
// are unstyled presentation text and are made terminal-safe by the renderer;
// Value is an opaque payload returned byte-for-byte on selection.
type PickerItem struct {
	Text        string
	Description string
	Value       string // ID or Value passed back to caller
}

// SearchOptions configures the scrollback-search overlay opened by UI.ShowSearch.
// Search is self-contained in the UI; interaction and viewport changes are
// reported through UIEvent.
type SearchOptions struct {
	Query string // initial query; empty keeps the previous search's query
}

// PaneScrollOp is one way to move a pane's scroll position.
type PaneScrollOp uint8

const (
	PaneScrollUp       PaneScrollOp = iota // back toward older rows
	PaneScrollDown                         // forward toward newer rows
	PaneScrollToTop                        // to the oldest row
	PaneScrollToBottom                     // back to live tailing
	PanePageUp                             // one page toward older rows
	PanePageDown                           // one page toward newer rows
)
