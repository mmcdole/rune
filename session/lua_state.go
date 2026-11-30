package session

import (
	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// OnConfigChange implements lua.Host.
func (s *Session) OnConfigChange() {
	s.configDirty = true
}

// OnBindsChange implements lua.Host.
func (s *Session) OnBindsChange() {
	s.bindsDirty = true
}

// OnLayoutChange implements lua.Host. A callback that installs a layout and
// then hides a pane publishes one snapshot with the final visibility, never
// an intermediate one.
func (s *Session) OnLayoutChange() {
	s.layoutDirty = true
}

// OnBarsChange implements lua.Host.
func (s *Session) OnBarsChange() {
	s.barsDirty = true
}

// publishClientState mirrors clientState into rune.state and marks bars
// stale, since renderers commonly display it.
func (s *Session) publishClientState() {
	s.engine.UpdateState(s.clientState)
	s.barsDirty = true
}

// flushPresentation publishes each stale snapshot once. Each flag is cleared
// before its push: a bar renderer that marks a snapshot stale again leaves
// that change for the next event instead of looping here.
func (s *Session) flushPresentation() {
	if s.configDirty {
		s.configDirty = false
		s.pushConfig()
	}
	if s.bindsDirty {
		s.bindsDirty = false
		s.pushBinds()
	}
	if s.layoutDirty {
		s.layoutDirty = false
		s.ui.UpdateLayout(s.engine.GetLayout())
	}
	if s.barsDirty {
		s.barsDirty = false
		s.pushBars()
	}
}

// pushConfig publishes the UI-facing settings when they differ from what the
// UI has. Settings only Session reads, such as the command separator, never
// reach the UI.
func (s *Session) pushConfig() {
	config := s.engine.Config()
	next := ui.Config{KeepInput: config.KeepInput, Numpad: config.Numpad, Mouse: config.Mouse}
	if next == s.uiConfig {
		return
	}
	s.uiConfig = next
	s.ui.UpdateConfig(next)
}

// pushBinds publishes the bind snapshot, falling back to Go's recovery
// defaults when the Lua bind module is unavailable.
func (s *Session) pushBinds() {
	bindings := s.engine.GetBindings()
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
