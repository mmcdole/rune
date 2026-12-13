package session

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
)

// startup boots the first VM as one presentation transaction, like the event
// handlers that run afterwards. A /reload boots inside applyPendingReload,
// which flushes the same way.
func (s *Session) startup() error {
	defer s.flushPresentation()
	return s.boot()
}

// boot loads the VM state.
func (s *Session) boot() error {
	if s.storeLoadErr != nil {
		s.printLocal(text.Red("[System] " + s.storeLoadErr.Error()))
		s.storeLoadErr = nil
	}
	if err := s.engine.Init(); err != nil {
		return err
	}
	// A rebuilt VM always republishes every snapshot, even one no script
	// changed, and even if the rest of boot fails.
	s.bindsDirty = true
	s.layoutDirty = true
	s.barsDirty = true
	// A rebuilt VM starts from default state; restore the live client
	// state before any script runs so init.lua reads real dimensions
	// and connection status from rune.state. No hook fires for this -
	// scripts apply their initial layout from state, not from a
	// synthetic resize event.
	s.engine.UpdateState(s.clientState)
	if err := s.engine.LoadCore(); err != nil {
		return err
	}
	// User scripts must never abort boot: a syntax error in a new
	// user's first init.lua would otherwise skip the ready hook and
	// the binds/layout push, leaving a half-dead client. Each failure
	// is reported individually and the rest of boot proceeds.
	s.loadUserScript()
	s.engine.NotifyReady()
	s.checkUpdatesAtStartup()

	// CLI connect target: routed through the /connect command so a
	// world name, "host port", or address all resolve identically.
	// Consumed on the first boot only - /reload must not reconnect.
	if s.config.ConnectTarget != "" {
		target := s.config.ConnectTarget
		s.config.ConnectTarget = ""
		if err := s.engine.ExecuteInputLine(input.Line{Text: "/connect " + target, Mode: input.ModeCommand}, false); err != nil {
			s.printLocal(text.Red("[Error] " + err.Error()))
		}
	}
	return nil
}

// loadUserScript loads init.lua. A failure never propagates: the client must come
// up fully functional (binds, bars, ready hook) around a broken user
// script, so the user can fix it and /reload.
func (s *Session) loadUserScript() {
	initPath := filepath.Join(s.config.ConfigDir, "init.lua")
	if _, err := os.Stat(initPath); err == nil {
		if err := s.engine.DoFile(initPath); err != nil {
			// Printed directly (not via the "error" hook) so it is visible even
			// when the failed script broke the hook system.
			s.printLocal(text.Red(fmt.Sprintf("[Script Error] init.lua: %v", err)))
			s.printLocal(text.Red("  the rest of the client loaded normally - fix the script and /reload"))
		}
	}
}

// requestReload marks a VM reload pending so the event loop rebuilds once the
// current event finishes. Several requests in one event rebuild once.
func (s *Session) requestReload() {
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
		s.printLocal(text.Red(fmt.Sprintf("Reload Failed: %v", err)))
	} else {
		s.engine.NotifyReloaded()
	}
}
