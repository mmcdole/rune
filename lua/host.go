package lua

import (
	"time"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// Host provides all services the Lua engine needs from the host application.
// In production, session provides it through an unexported luaHost adapter.
type Host interface {
	// Network
	Send(data string) error
	Connect(addr string)
	Disconnect()

	// GMCP: send an out-of-band message ("Package.SubPackage" plus
	// optional raw JSON). Fails when disconnected or when the server
	// has not negotiated GMCP.
	GMCPSend(pkg, data string) error

	// GMCPActive reports whether GMCP is negotiated on the current
	// connection (false when disconnected). Negotiation is a
	// connection-lifetime fact, so Lua queries it live instead of
	// caching it in the VM, where it would go stale across /reload.
	GMCPActive() bool

	// UI
	// Print sanitizes local output after script rewrites, preserving SGR styling.
	Print(text string)
	PaneWrite(name, text string)
	PaneReplace(name, text string)
	PaneClear(name string)
	// PaneScroll scrolls a pane. Lines applies to PaneScrollUp and PaneScrollDown only.
	PaneScroll(name string, op ui.PaneScrollOp, lines int)
	ShowPicker(opts ui.PickerOptions)
	ShowSearch(opts ui.SearchOptions)
	ClipboardSet(text string)

	// Input primitives
	InputHidden() bool
	// Cursor positions are zero-based UTF-8 byte offsets.
	InputGet() string
	// Both setters apply the normalized draft before synchronously notifying
	// input_changed observers. A mode-only change does not fire the hook.
	InputSet(text string)
	InputSetSubmission(submission input.Submission)
	InputGetCursor() int
	InputSetCursor(pos int)
	OpenEditor(initial string) (string, bool)

	// Clock
	Now() time.Time

	// Timers
	TimerAfter(d time.Duration) int
	TimerEvery(d time.Duration) int
	TimerRemaining(id int) time.Duration
	TimerCancel(id int)
	TimerCancelAll()

	// System
	Quit()
	// Reload requests a VM reload. The host must defer teardown and Init until
	// control returns from the enclosing Engine call to the host event loop.
	Reload()

	// History
	// HistoryEntries returns a read-only snapshot, oldest first. Callers may
	// retain it. Adding or trimming history must leave earlier snapshots intact.
	HistoryEntries() []input.Submission
	HistoryAdd(cmd string)

	// Durable stores, which survive client exit.
	Store() JSONStore  // values scripts save: <config>/store.json
	Worlds() JSONStore // bookmarks by name: <config>/worlds.json

	// Logging: Go owns the file handle and mode so an active log survives
	// /reload and is flushed/closed on exit. WHAT gets logged (which
	// lines, stripping, headers) is Lua policy (lua/core/log.lua).
	LogStart(path string, raw bool) (string, error) // opens (append); returns resolved path
	LogStop() bool                                  // closes; reports whether a log was open
	LogWrite(text string) bool                      // true if the line was written
	ActiveLog() (path string, raw bool)             // empty path when closed

	// Profile snapshots: one JSON file each under <state dir>/profiles.
	// Go owns names, atomic writes and listing; what a snapshot holds
	// and how it is checked on load is Lua policy (lua/core/profile.lua).
	// Every call checks the name and fails for one that is not allowed.
	ProfileSave(name, rawJSON string) error
	ProfileLoad(name string) (rawJSON string, found bool, err error)
	ProfileList() ([]string, error) // valid names on disk, sorted
	ProfileDelete(name string) (removed bool, err error)

	// HTTP: perform req off the session goroutine. For a nonzero CallbackID,
	// deliver the outcome back on it via Engine.OnHTTPResult with that id.
	// Engine assigns ids that never repeat across /reload, and the id ->
	// callback mapping is Lua state (lua/core/http.lua), so a late result
	// from an earlier VM matches no callback and is dropped there.
	HTTPRequest(req HTTPRequest)

	// State
	// Each notification marks one UI snapshot stale. The host republishes
	// each stale snapshot once, after the current event, so several changes
	// from one callback publish once and never re-enter Lua mid-callback.
	OnBindsChange()  // a bind or its enabled state changed
	OnLayoutChange() // the layout tree or a placement's visibility changed
	OnBarsChange()   // a bar, or state its renderer reads, changed
}

// HTTPRequest describes one request handed to Host.HTTPRequest.
// Timeout <= 0 means the host's default.
type HTTPRequest struct {
	CallbackID int // zero when the caller wants no result
	Method     string
	URL        string
	Body       string
	Headers    map[string]string
	Timeout    time.Duration
}

// HTTPResponse is a completed request's result, delivered back to Lua
// through Engine.OnHTTPResult.
type HTTPResponse struct {
	Status  int
	Body    string
	Headers map[string]string
}

// ClientState holds the current client state for Lua access.
type ClientState struct {
	Connected    bool
	Address      string
	Scrolled     bool // output is scrolled back from live tailing
	ScrollLines  int  // Lines behind live (when scrolled)
	SearchActive bool // scrollback-search navigator is trapping input
	Width        int  // Terminal width
	Height       int  // Terminal height
}

// JSONStore is a Go-owned key→JSON file. Values are raw JSON (the lua package
// converts Lua values). Writes are write-through and atomic; reads are served
// from memory.
type JSONStore interface {
	Get(key string) (string, bool)
	Keys() []string // sorted
	Set(key, rawJSON string) error
	Delete(key string) error
}
