package session

import (
	"slices"
	"time"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/lua"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// luaHost adapts *Session to lua.Host without exporting host methods on Session.
type luaHost struct {
	s *Session
}

var _ lua.Host = luaHost{}

// Network

func (h luaHost) Send(data string) error          { return h.s.send(data) }
func (h luaHost) Connect(addr string)             { h.s.connect(addr) }
func (h luaHost) Disconnect()                     { h.s.disconnect() }
func (h luaHost) GMCPSend(pkg, data string) error { return h.s.gmcpSend(pkg, data) }
func (h luaHost) GMCPActive() bool                { return h.s.gmcpActive() }

// UI

// Print sanitizes display egress because scripts routinely re-print captured
// server text (issue #69); rune.style output is SGR and passes through untouched.
func (h luaHost) Print(msg string) {
	h.s.ui.Print(text.SanitizeDisplay(msg))
}

// PaneWrite sanitizes like Print: pane content is often trigger-captured server text.
func (h luaHost) PaneWrite(name, msg string) {
	h.s.ui.WritePane(name, text.SanitizeDisplay(msg))
}

func (h luaHost) PaneReplace(name, msg string) {
	h.s.ui.ReplacePane(name, text.SanitizeDisplay(msg))
}

func (h luaHost) PaneClear(name string)            { h.s.ui.ClearPane(name) }
func (h luaHost) ShowPicker(opts ui.PickerOptions) { h.s.ui.ShowPicker(opts) }
func (h luaHost) ShowSearch(opts ui.SearchOptions) { h.s.ui.ShowSearch(opts) }
func (h luaHost) ClipboardSet(value string)        { h.s.ui.SetClipboard(value) }
func (h luaHost) GetInput() string                 { return h.s.currentInput }
func (h luaHost) SetInput(value string)            { h.s.setInput(value) }
func (h luaHost) SetInputSubmission(sub input.Submission) {
	h.s.setInputSubmission(sub)
}
func (h luaHost) InputGetCursor() int                      { return h.s.currentCursor }
func (h luaHost) InputSetCursor(pos int)                   { h.s.setInputCursor(pos) }
func (h luaHost) OpenEditor(initial string) (string, bool) { return h.s.ui.OpenEditor(initial) }
func (h luaHost) ScrollPane(name string, op ui.PaneScrollOp, lines int) {
	h.s.ui.ScrollPane(name, op, lines)
}

// Clock & timers

func (h luaHost) Now() time.Time                      { return time.Now() }
func (h luaHost) TimerAfter(d time.Duration) int      { return h.s.timer.After(d) }
func (h luaHost) TimerEvery(d time.Duration) int      { return h.s.timer.Every(d) }
func (h luaHost) TimerRemaining(id int) time.Duration { return h.s.timer.Remaining(id) }
func (h luaHost) TimerCancel(id int)                  { h.s.timer.Cancel(id) }
func (h luaHost) TimerCancelAll()                     { h.s.timer.CancelAll() }

// System

func (h luaHost) Quit() {
	h.s.cancelBackgroundWork()
	h.s.ui.Quit()
}

// Reload runs inside a Lua dispatch, which the rebuild would destroy, so it
// only marks the reload pending; the event loop applies it after the event.
func (h luaHost) Reload() {
	h.s.requestReload()
}

// History

func (h luaHost) GetHistoryEntries() []input.Submission {
	return slices.Clone(h.s.historyEntries)
}

// AddToHistory records text-only rune.history.add entries as ordinary commands.
func (h luaHost) AddToHistory(cmd string) {
	h.s.addHistorySubmission(input.Command(cmd))
}

// Durable store

func (h luaHost) StoreSet(key, rawJSON string) error { return h.s.storeSet(key, rawJSON) }
func (h luaHost) StoreGet(key string) (string, bool) { return h.s.storeGet(key) }
func (h luaHost) StoreDelete(key string) error       { return h.s.storeDelete(key) }

// Logging

func (h luaHost) LogStart(path string) (string, error) { return h.s.logStart(path) }
func (h luaHost) LogStop() bool                        { return h.s.logStop() }
func (h luaHost) LogWrite(line string)                 { h.s.logWrite(line) }
func (h luaHost) LogStatus() (string, bool)            { return h.s.logStatus() }

// HTTP

func (h luaHost) HTTPRequest(id int, req lua.HTTPRequest) { h.s.httpRequest(id, req) }

// State notifications

func (h luaHost) OnConfigChange() { h.s.configDirty = true }
func (h luaHost) OnBindsChange()  { h.s.bindsDirty = true }
func (h luaHost) OnLayoutChange() { h.s.layoutDirty = true }
func (h luaHost) OnBarsChange()   { h.s.barsDirty = true }
