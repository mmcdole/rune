package session

import (
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

type presentationState struct {
	config      ui.Config // last settings sent to the UI
	bindsDirty  bool
	layoutDirty bool
	barsDirty   bool
}

func (s *Session) resize(width, height int) {
	s.clientState.Width, s.clientState.Height = width, height
	// Resize hooks must see the new dimensions in rune.state.
	s.publishClientState()
	s.engine.NotifyWindowSizeChanged(width, height)
}

// Resizing, typing, and pickers can change the output size in bursts. The
// server is told once it settles.
func (s *Session) resizeOutput(size ui.OutputSizeChangedMsg) {
	s.outputSize = size
	s.protocol.SetWindowSize(size.Width, size.Height)
	s.outputSettled.Reset(outputSettleTime)
}

func (s *Session) reportOutputSize() {
	if frame := s.protocol.WindowSizeReport(); frame != nil {
		_ = s.net.SendFrame(s.connectionID, frame)
	}
}

// publishClientState mirrors clientState into rune.state and marks bars
// stale, since renderers commonly display it.
func (s *Session) publishClientState() {
	s.engine.UpdateState(s.clientState)
	s.presentation.barsDirty = true
}

// flushPresentation publishes each changed snapshot once. Config is compared
// directly against the last pushed value; Lua-only settings, such as
// command_separator, are not part of ui.Config and never reach the UI. Each
// dirty flag is cleared before its push: a bar renderer that marks a snapshot
// stale again leaves that change for the next event instead of looping here.
func (s *Session) flushPresentation() {
	if next := s.engine.Config(); next != s.presentation.config {
		s.presentation.config = next
		s.ui.UpdateConfig(next)
	}
	if s.presentation.bindsDirty {
		s.presentation.bindsDirty = false
		s.pushBinds()
	}
	if s.presentation.layoutDirty {
		s.presentation.layoutDirty = false
		s.ui.UpdateLayout(s.engine.Layout())
	}
	if s.presentation.barsDirty {
		s.presentation.barsDirty = false
		s.pushBars()
	}
}

// pushBinds publishes the bind snapshot, falling back to Go's recovery
// defaults when the Lua bind module is unavailable.
func (s *Session) pushBinds() {
	bindings := s.engine.Bindings()
	if bindings == nil {
		bindings = input.DefaultBindings()
	}
	s.ui.UpdateBinds(bindings)
}

// pushBars renders all Lua bars at the current width and publishes them.
func (s *Session) pushBars() {
	width := s.clientState.Width
	if width <= 0 {
		width = 80
	}
	// An empty successful snapshot is still state: it removes bars that
	// rendered content before and lets layout reclaim them. A failed pass
	// is nil and preserves the last good UI snapshot.
	if content := s.engine.RenderBars(width); content != nil {
		s.ui.UpdateBars(content)
	}
}
