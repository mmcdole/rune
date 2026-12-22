package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
)

func (s *Session) startup() {
	// During startup, quitting the UI frees scripts blocked on a full output
	// queue. Later, the event loop must let an active editor restore the terminal.
	stop := context.AfterFunc(s.ctx, s.ui.Quit)
	defer stop()

	for _, err := range s.storeErrs {
		if err != nil {
			s.printLocal(text.Red("[System] " + err.Error()))
		}
	}
	err := s.loadScripts()
	s.flushPresentation()
	if err != nil {
		s.printLocal(text.Red(fmt.Sprintf("[System] Boot Error: %v", err)))
	}

	// The ready hook can change bindings. Queue input behind those changes.
	if display, ok := s.ui.(interface{ EnableInput() }); ok && s.ctx.Err() == nil {
		display.EnableInput()
	}
}

func (s *Session) loadScripts() error {
	if err := s.engine.Init(); err != nil {
		return err
	}
	// Even a partial load must replace snapshots from the old VM.
	s.presentation.bindsDirty = true
	s.presentation.layoutDirty = true
	s.presentation.barsDirty = true

	// Restore dimensions and connection state before init.lua without firing hooks.
	s.engine.UpdateState(s.clientState)
	if err := s.engine.LoadCore(); err != nil {
		return err
	}
	s.loadUserScript()
	s.engine.NotifyReady()

	// A failed core load leaves startup pending for the first successful reload.
	if !s.started {
		s.started = true
		s.checkUpdatesAtStartup()
		s.connectStartupTarget()
	}
	return nil
}

func (s *Session) connectStartupTarget() {
	if s.config.ConnectTarget == "" {
		return
	}
	// Use /connect so world names and addresses resolve just as they do at the prompt.
	line := input.Line{Text: "/connect " + s.config.ConnectTarget, Mode: input.ModeCommand}
	if err := s.engine.ExecuteInputLine(line, false); err != nil {
		s.printLocal(text.Red("[Error] " + err.Error()))
	}
}

// A broken init.lua must leave the client usable so the user can /reload.
func (s *Session) loadUserScript() {
	initPath := filepath.Join(s.config.ConfigDir, "init.lua")
	if _, err := os.Stat(initPath); err != nil {
		return
	}
	if err := s.engine.DoFile(initPath); err != nil {
		// The script may have broken the error hook itself.
		s.printLocal(text.Red(fmt.Sprintf("[Script Error] init.lua: %v", err)))
		s.printLocal(text.Red("  the rest of the client loaded normally - fix the script and /reload"))
	}
}

// requestReload marks a VM reload pending so the event loop rebuilds once the
// current event finishes. Several requests in one event rebuild once.
func (s *Session) requestReload() {
	s.reloadPending = true
}

// applyPendingReload rebuilds the VM as its own presentation transaction.
func (s *Session) applyPendingReload() {
	if !s.reloadPending {
		return
	}
	defer s.flushPresentation()
	s.engine.NotifyReloading()
	s.reloadPending = false // a request from the hook joins this reload
	if err := s.loadScripts(); err != nil {
		s.printLocal(text.Red(fmt.Sprintf("Reload Failed: %v", err)))
	} else {
		s.engine.NotifyReloaded()
	}
}
