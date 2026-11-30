package lua

import (
	"math"

	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/ui"
)

// registerUIFuncs registers all UI-related API functions
func (e *Engine) registerUIFuncs() {
	e.registerPaneFuncs()
	e.registerUIInternalFuncs()
}

// registerUIInternalFuncs registers rune._ui.* primitives used by the
// core modules (not part of the public API).
func (e *Engine) registerUIInternalFuncs() {
	e.vm.RegisterModule("rune._ui", map[string]script.GoFunc{
		// rune._ui.set_clipboard(text): ask the terminal to set the
		// system clipboard (OSC 52).
		"set_clipboard": func(c *script.Call) error {
			e.host.ClipboardSet(c.Str(1))
			return nil
		},

		// rune._ui.search_show(opts): open the scrollback-search
		// overlay. opts = { query = "..." } (optional; empty keeps the
		// previous search's query). Fire-and-forget - unlike the picker
		// there is no callback: the search is self-contained in the UI.
		"search_show": func(c *script.Call) error {
			query := ""
			if c.Arg(1).Kind() == script.KindTable {
				query = c.Arg(1).Table().Field("query").Str()
			}
			e.host.ShowSearch(ui.SearchOptions{Query: query})
			return nil
		},
	}, nil)
}

// registerPaneFuncs registers internal rune._pane.* primitives (wrapped by Lua)
func (e *Engine) registerPaneFuncs() {
	e.vm.RegisterModule("rune._pane", map[string]script.GoFunc{
		// rune._pane.create(name): Validate a pane name. Buffers are created
		// on first write or layout placement, so there is nothing to create.
		"create": func(c *script.Call) error {
			_, err := paneName(c, "create")
			return err
		},

		// rune._pane.write(name, text): Write to a pane
		"write": func(c *script.Call) error {
			name, err := paneName(c, "write")
			if err != nil {
				return err
			}
			text := c.Str(2)
			e.host.PaneWrite(name, text)
			return nil
		},

		// rune._pane.replace(name, text): Replace the pane's contents in one
		// UI update.
		"replace": func(c *script.Call) error {
			name, err := paneName(c, "replace")
			if err != nil {
				return err
			}
			e.host.PaneReplace(name, c.Str(2))
			return nil
		},

		// rune._pane.toggle(name): Toggle the pane's placement in the active
		// layout. Returns whether the layout places the pane at all.
		"toggle": func(c *script.Call) error {
			name, err := paneName(c, "toggle")
			if err != nil {
				return err
			}
			hidden, found := e.layout.PaneHidden(name)
			if !found {
				c.Return(false)
				return nil
			}
			updated, _, changed := e.layout.WithPaneVisibility(name, hidden)
			e.layout = updated
			c.Return(true)
			if changed {
				e.host.OnLayoutChange()
			}
			return nil
		},

		// rune._pane.show(name): Show the pane's placement in the active layout.
		"show": func(c *script.Call) error {
			return e.setPaneVisible(c, "show", true)
		},

		// rune._pane.hide(name): Hide the pane's placement in the active layout.
		"hide": func(c *script.Call) error {
			return e.setPaneVisible(c, "hide", false)
		},

		// rune._pane.is_hidden(name): Report the pane's local hidden state,
		// or nil when the layout does not place the pane.
		"is_hidden": func(c *script.Call) error {
			name, err := paneName(c, "is_hidden")
			if err != nil {
				return err
			}
			hidden, found := e.layout.PaneHidden(name)
			if !found {
				c.Return(nil)
				return nil
			}
			c.Return(hidden)
			return nil
		},

		// rune._pane.clear(name): Clear pane contents
		"clear": func(c *script.Call) error {
			name, err := paneName(c, "clear")
			if err != nil {
				return err
			}
			e.host.PaneClear(name)
			return nil
		},

		// rune._pane.scroll_*(name[, lines]): move a pane's scroll position
		"scroll_up":        e.paneScroll("scroll_up", ui.PaneScrollUp, true),
		"scroll_down":      e.paneScroll("scroll_down", ui.PaneScrollDown, true),
		"scroll_to_top":    e.paneScroll("scroll_to_top", ui.PaneScrollToTop, false),
		"scroll_to_bottom": e.paneScroll("scroll_to_bottom", ui.PaneScrollToBottom, false),
	}, nil)
}

// paneScroll builds rune._pane.<operation>(name[, lines]).
func (e *Engine) paneScroll(operation string, op ui.PaneScrollOp, takesLines bool) script.GoFunc {
	return func(c *script.Call) error {
		name, err := paneName(c, operation)
		if err != nil {
			return err
		}
		lines := 0
		if takesLines {
			if lines, err = paneScrollLines(c, operation); err != nil {
				return err
			}
		}
		e.host.ScrollPane(name, op, lines)
		return nil
	}
}

// nonEmptyArg returns argument 1 as a non-empty string, or raises
// "<api>: <what> must be a non-empty string".
func nonEmptyArg(c *script.Call, api, what string) (string, error) {
	if v := c.Arg(1); v.Kind() == script.KindString && v.Str() != "" {
		return v.Str(), nil
	}
	return "", c.Errorf("%s: %s must be a non-empty string", api, what)
}

func paneName(c *script.Call, operation string) (string, error) {
	return nonEmptyArg(c, "rune.pane."+operation, "name")
}

func paneScrollLines(c *script.Call, operation string) (int, error) {
	if c.Arg(2).Kind() == script.KindNil {
		return 1, nil
	}
	value := c.Arg(2)
	if value.Kind() != script.KindNumber {
		return 0, c.Errorf("rune.pane.%s: lines must be a positive integer", operation)
	}
	n := value.Num()
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n ||
		n < 1 || n > math.MaxInt {
		return 0, c.Errorf("rune.pane.%s: lines must be a positive integer", operation)
	}
	return int(n), nil
}
