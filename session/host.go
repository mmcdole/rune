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
func (h luaHost) GMCPActive() bool                { return h.s.protocol.GMCPActive() }

// UI

// Print sanitizes display egress because scripts routinely re-print captured
// server text (issue #69); rune.style output is SGR and passes through untouched.
func (h luaHost) Print(msg string) {
	h.s.printLocal(msg)
}

// PaneWrite sanitizes like Print: pane content is often trigger-captured server text.
func (h luaHost) PaneWrite(name, msg string) {
	h.s.ui.WritePane(name, text.SanitizeDisplay(msg))
}

func (h luaHost) PaneReplace(name, msg string) {
	h.s.ui.ReplacePane(name, text.SanitizeDisplay(msg))
}

func (h luaHost) PaneClear(name string) { h.s.ui.ClearPane(name) }
func (h luaHost) PaneScroll(name string, op ui.PaneScrollOp, lines int) {
	h.s.ui.ScrollPane(name, op, lines)
}
func (h luaHost) ShowPicker(opts ui.PickerOptions)         { h.s.ui.ShowPicker(opts) }
func (h luaHost) ShowSearch(opts ui.SearchOptions)         { h.s.ui.ShowSearch(opts) }
func (h luaHost) ClipboardSet(value string)                { h.s.ui.SetClipboard(value) }
func (h luaHost) InputGet() string                         { return h.s.draft.text }
func (h luaHost) InputSet(value string)                    { h.s.setInput(value, nil) }
func (h luaHost) InputSetSubmission(sub input.Submission)  { h.s.setInput(sub.Text, &sub.Mode) }
func (h luaHost) InputGetCursor() int                      { return h.s.draft.cursor }
func (h luaHost) InputSetCursor(pos int)                   { h.s.setInputCursor(pos) }
func (h luaHost) OpenEditor(initial string) (string, bool) { return h.s.ui.OpenEditor(initial) }

// Clock & timers

func (h luaHost) Now() time.Time                      { return time.Now() }
func (h luaHost) TimerAfter(d time.Duration) int      { return h.s.timer.After(d) }
func (h luaHost) TimerEvery(d time.Duration) int      { return h.s.timer.Every(d) }
func (h luaHost) TimerRemaining(id int) time.Duration { return h.s.timer.Remaining(id) }
func (h luaHost) TimerCancel(id int)                  { h.s.timer.Cancel(id) }
func (h luaHost) TimerCancelAll()                     { h.s.timer.CancelAll() }

// System

func (h luaHost) Quit() {
	h.s.cancel()
	h.s.ui.Quit()
}

// Reload runs inside a Lua dispatch, which the rebuild would destroy, so it
// only marks the reload pending; the event loop applies it after the event.
func (h luaHost) Reload() {
	h.s.requestReload()
}

// History

func (h luaHost) HistoryEntries() []input.Submission {
	return slices.Clip(h.s.history)
}

// HistoryAdd records text-only rune.history.add entries as ordinary commands.
func (h luaHost) HistoryAdd(cmd string) {
	h.s.addHistorySubmission(input.Command(cmd))
}

// Durable store

func (h luaHost) StoreSet(key, rawJSON string) error { return h.s.store.Set(key, rawJSON) }
func (h luaHost) StoreGet(key string) (string, bool) { return h.s.store.Get(key) }
func (h luaHost) StoreDelete(key string) error       { return h.s.store.Delete(key) }

// Logging

func (h luaHost) LogStart(path string, raw bool) (string, error) { return h.s.log.Start(path, raw) }
func (h luaHost) LogStop() bool                                  { return h.s.log.Stop() }
func (h luaHost) LogWrite(line string) bool                      { return h.s.logWrite(line) }
func (h luaHost) ActiveLog() (string, bool)                      { return h.s.log.Status() }

func (s *Session) logWrite(line string) bool {
	written, err := s.log.WriteLine(line)
	if err != nil {
		s.printLocal(text.Red("[Log] " + err.Error()))
	}
	return written
}

// Profile snapshots

func (h luaHost) ProfileSave(name, rawJSON string) error  { return h.s.profiles.Save(name, rawJSON) }
func (h luaHost) ProfileList() ([]string, error)          { return h.s.profiles.List() }
func (h luaHost) ProfileDelete(name string) (bool, error) { return h.s.profiles.Delete(name) }

func (h luaHost) ProfileLoad(name string) (string, bool, error) {
	return h.s.profiles.Load(name)
}

// HTTP

func (h luaHost) HTTPRequest(req lua.HTTPRequest) { h.s.httpRequest(req) }

// State notifications

func (h luaHost) OnBindsChange()  { h.s.presentation.bindsDirty = true }
func (h luaHost) OnLayoutChange() { h.s.presentation.layoutDirty = true }
func (h luaHost) OnBarsChange()   { h.s.presentation.barsDirty = true }
