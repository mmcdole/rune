package lua

import (
	"math"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/ui"
)

// HandleKeyBind dispatches a pressed key to the Lua bind module.
// found=false (bind module unavailable, e.g. core failed to load) is
// ignored silently.
func (e *Engine) HandleKeyBind(key string) {
	e.dispatch("keybind '"+key+"'", "rune.binds", "_dispatch", key)
}

// Bindings snapshots the bind registry for local action routing and
// callback transport. Nil means unavailable; an empty non-nil map means all
// keys were unbound.
func (e *Engine) Bindings() input.Bindings {
	var bindings input.Bindings
	_, err := e.callModule("rune.binds", "_bindings", 1, nil, func(vals []script.Value) error {
		tbl := vals[0].Table()
		if tbl == nil {
			return nil
		}
		bindings = input.Bindings{}
		tbl.Each(func(k, v script.Value) bool {
			row := v.Table()
			if row != nil {
				bindings[k.Str()] = input.Binding{
					Action:  row.Field("action").Str(),
					Enabled: row.Field("enabled").Bool(),
					Order:   int(row.Field("order").Num()),
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		e.reportError("bind listing", err)
		return nil
	}
	return bindings
}

// RenderBars asks the Lua bar module to render every active bar at the given
// width. A non-nil empty map is a successful empty snapshot; nil means the
// render pass failed and callers should retain their last good snapshot.
// Must be called from the Session goroutine (single Lua owner).
func (e *Engine) RenderBars(width int) map[string]ui.BarContent {
	result := make(map[string]ui.BarContent)
	_, err := e.callModule("rune.bars", "_render_all", 1, []any{width}, func(vals []script.Value) error {
		tbl := vals[0].Table()
		if tbl == nil {
			return nil
		}
		tbl.Each(func(k, v script.Value) bool {
			name := k.Str()
			switch v.Kind() {
			case script.KindString:
				result[name] = ui.BarContent{Left: v.Str()}
			case script.KindTable:
				t := v.Table()
				result[name] = ui.BarContent{
					Left:   t.Field("left").Str(),
					Center: t.Field("center").Str(),
					Right:  t.Field("right").Str(),
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		e.reportError("bar render", err)
		return nil
	}
	return result
}

// OnPickerResult settles the Lua callback for a closed picker: on_select
// runs with value when accepted, and the callback is dropped otherwise.
func (e *Engine) OnPickerResult(id int, value string, accepted bool) {
	e.dispatch("picker callback", "rune.ui.picker", "_settle", id, accepted, value)
}

// registerUIFuncs registers all UI-related primitive modules: rune._ui and
// rune._pane. Layout installation and visibility state are owned by
// api_layout.go and wired into these tables here.
func (e *Engine) registerUIFuncs() {
	e.vm.RegisterModule("rune._ui", map[string]script.GoFunc{
		// Layout and regions (owned by api_layout.go).
		"layout":           e.setLayout,
		"region_show":      e.setVisibility(regionVisibility, "show", true),
		"region_hide":      e.setVisibility(regionVisibility, "hide", false),
		"region_toggle":    e.toggleVisibility(regionVisibility),
		"region_is_hidden": e.isHidden(regionVisibility),

		// Snapshot invalidation for bind and bar registries.
		"binds_changed": func(c *script.Call) error {
			e.host.OnBindsChange()
			return nil
		},
		"bars_changed": func(c *script.Call) error {
			e.host.OnBarsChange()
			return nil
		},

		// rune._ui.picker_show(opts) -> id: show a picker overlay; its result
		// settles the callback stored in ui.lua under the returned id.
		// opts = {
		//   title = "History",                  -- optional title (modal mode only)
		//   items = {"item1", "item2"} or {{text="...", value="...", desc="..."}},
		//   mode = "inline",                    -- optional: "inline" or "modal" (default)
		//   match_description = true,           -- optional: include description in fuzzy matching
		//   dismiss_on_space = true,            -- optional (inline): close once input contains a space
		// }
		"picker_show": func(c *script.Call) error {
			opts := c.Table(1)

			title := opts.Field("title").Str()
			inline := opts.Field("mode").Str() == "inline"
			matchDesc := opts.Field("match_description").Truthy()
			dismissOnSpace := opts.Field("dismiss_on_space").Truthy()

			source := opts.Field("items")
			var items []ui.PickerItem
			if provider, ok := source.Payload().(pickerSource); ok {
				items = provider.pickerItems()
			} else if table := source.Table(); table != nil {
				items = parsePickerItems(table)
			} else {
				return c.Errorf("picker: items must be a table")
			}

			e.pickerNextID++
			callbackID := e.pickerNextID
			e.host.ShowPicker(ui.PickerOptions{
				Title:          title,
				Items:          items,
				CallbackID:     callbackID,
				Inline:         inline,
				MatchDesc:      matchDesc,
				DismissOnSpace: dismissOnSpace,
				Prefix:         opts.Field("_prefix").Str(),
			})
			c.Return(callbackID)
			return nil
		},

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

	e.registerPaneFuncs()
}

// registerPaneFuncs registers internal rune._pane.* primitives (wrapped by Lua).
func (e *Engine) registerPaneFuncs() {
	e.vm.RegisterModule("rune._pane", map[string]script.GoFunc{
		// rune._pane.create(name): Validate a pane name. Buffers are created
		// on first write or layout placement, so there is nothing to create.
		"create": func(c *script.Call) error {
			_, err := nonEmptyStringArg(c, "rune.pane.create", "name")
			return err
		},

		// rune._pane.write(name, text): Write to a pane
		"write": func(c *script.Call) error {
			name, err := nonEmptyStringArg(c, "rune.pane.write", "name")
			if err != nil {
				return err
			}
			e.host.PaneWrite(name, c.Str(2))
			return nil
		},

		// rune._pane.replace(name, text): Replace the pane's contents in one
		// UI update.
		"replace": func(c *script.Call) error {
			name, err := nonEmptyStringArg(c, "rune.pane.replace", "name")
			if err != nil {
				return err
			}
			e.host.PaneReplace(name, c.Str(2))
			return nil
		},

		// Visibility is placement state on the active layout tree (api_layout.go).
		"show":      e.setVisibility(paneVisibility, "show", true),
		"hide":      e.setVisibility(paneVisibility, "hide", false),
		"toggle":    e.toggleVisibility(paneVisibility),
		"is_hidden": e.isHidden(paneVisibility),

		// rune._pane.clear(name): Clear pane contents
		"clear": func(c *script.Call) error {
			name, err := nonEmptyStringArg(c, "rune.pane.clear", "name")
			if err != nil {
				return err
			}
			e.host.PaneClear(name)
			return nil
		},

		// The TUI knows the current viewport height when the key is handled.
		"page_up":   e.paneScroll("page_up", ui.PanePageUp, false),
		"page_down": e.paneScroll("page_down", ui.PanePageDown, false),

		// rune._pane.scroll_*(name[, lines]): move a pane's scroll position
		"scroll_up":        e.paneScroll("scroll_up", ui.PaneScrollUp, true),
		"scroll_down":      e.paneScroll("scroll_down", ui.PaneScrollDown, true),
		"scroll_to_top":    e.paneScroll("scroll_to_top", ui.PaneScrollToTop, false),
		"scroll_to_bottom": e.paneScroll("scroll_to_bottom", ui.PaneScrollToBottom, false),
	}, nil)
}

// pickerSource lets Go-backed snapshots supply rows without a round trip
// through Lua tables. Script-defined pickers still supply a table.
type pickerSource interface {
	pickerItems() []ui.PickerItem
}

// parsePickerItems parses a script table into []ui.PickerItem.
// Supports both simple strings and tables with text/value/desc fields.
// Item order is semantic, so read the array part by index (Each
// visits in engine-defined order).
func parsePickerItems(tbl script.TableView) []ui.PickerItem {
	var items []ui.PickerItem
	count := tbl.Len()
	for i := 1; i <= count; i++ {
		v := tbl.Index(i)
		switch v.Kind() {
		case script.KindString:
			// Simple string: text and value are the same
			s := v.Str()
			items = append(items, ui.PickerItem{Text: s, Value: s})
		case script.KindTable:
			t := v.Table()
			text := t.Field("text").Str()
			value := t.Field("value").Str()
			desc := t.Field("desc").Str()
			// Default value to text if not specified
			if value == "" {
				value = text
			}
			items = append(items, ui.PickerItem{Text: text, Description: desc, Value: value})
		}
	}
	return items
}

// paneScroll builds rune._pane.<operation>(name[, lines]).
func (e *Engine) paneScroll(operation string, op ui.PaneScrollOp, takesLines bool) script.GoFunc {
	return func(c *script.Call) error {
		name, err := nonEmptyStringArg(c, "rune.pane."+operation, "name")
		if err != nil {
			return err
		}
		lines := 0
		if takesLines {
			if lines, err = paneScrollLines(c, operation); err != nil {
				return err
			}
		}
		e.host.PaneScroll(name, op, lines)
		return nil
	}
}

func paneScrollLines(c *script.Call, operation string) (int, error) {
	if c.Arg(2).Kind() == script.KindNil {
		return 1, nil
	}
	n, ok := finiteInt(c.Arg(2), 1, math.MaxInt)
	if !ok {
		return 0, c.Errorf("rune.pane.%s: lines must be a positive integer", operation)
	}
	return n, nil
}
