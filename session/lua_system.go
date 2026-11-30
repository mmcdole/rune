package session

import (
	"fmt"

	"github.com/mmcdole/rune/text"
)

// Quit implements lua.Host.
func (s *Session) Quit() {
	s.cancelBackgroundWork()
	s.ui.Quit()
}

// Reload implements lua.Host. It runs inside a Lua dispatch, which the
// rebuild would destroy, so it only marks the reload pending; the event loop
// applies it once the current event finishes. Several requests in one event
// rebuild once.
func (s *Session) Reload() {
	if s.reloadPending {
		return
	}
	s.reloadPending = true
	s.engine.NotifyReloading()
}

// applyPendingReload rebuilds the VM as its own presentation transaction.
func (s *Session) applyPendingReload() {
	if !s.reloadPending {
		return
	}
	defer s.flushPresentation()
	s.reloadPending = false
	if err := s.boot(); err != nil {
		s.ui.Print(text.Red(fmt.Sprintf("Reload Failed: %v", err)))
	} else {
		s.engine.NotifyReloaded()
	}
}
