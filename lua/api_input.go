package lua

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/ui"
)

// ProcessSubmittedLine expands history and runs input hooks for one submitted
// line. keep=false means the line was consumed. Errors are separate so Session
// can report a rejected line or stop an exhausted submission without retrying it.
// The interpretation mode cannot be changed by scripts.
func (e *Engine) ProcessSubmittedLine(line input.Line, hidden bool) (input.Line, bool, error) {
	var keep, broken bool
	found, err := e.callModule("rune.input", "_process_submitted_line", 1,
		[]any{line.Text, line.Mode.String(), hidden},
		func(vals []script.Value) error {
			value := vals[0]
			switch {
			case value.False():
				return nil
			case value.Kind() == script.KindString:
				s := value.Str()
				if err := validateRewrite(s, line.Mode == input.ModeCommand); err != nil {
					return err
				}
				line.Text = s
				keep = true
				return nil
			default:
				broken = true
				return fmt.Errorf("expected a string or false, got %s", value.Kind())
			}
		})
	if broken {
		e.reportCoreBroken()
		return line, false, err
	}
	if err != nil {
		return line, false, err
	}
	if !found {
		e.reportCoreBroken()
		return line, true, nil
	}
	return line, keep, nil
}

// Check each hook's rewrite and the final result, which can come from
// a script that replaced the core dispatcher.
func validateRewrite(text string, command bool) error {
	if strings.ContainsAny(text, "\r\n") {
		return fmt.Errorf("input rewrite must stay on one line")
	}
	if command && !input.ValidCommandText(text) {
		return fmt.Errorf("command rewrite must be valid command text; terminal controls are not allowed")
	}
	return nil
}

// ExecuteInputLine executes one physical line without hooks, history, or echo.
// Ordinary command errors are handled by Lua. An internal dispatcher failure
// is returned to Session and must never be retried after possible side effects.
func (e *Engine) ExecuteInputLine(line input.Line, hidden bool) error {
	found, err := e.callModule("rune.input", "_execute_input_line", 0, []any{line.Text, line.Mode.String(), hidden}, nil)
	// An error can happen after Lua sends something. Only use the fallback
	// when the Lua function is missing, so we cannot send the same text twice.
	if err != nil {
		return err
	}
	if !found {
		e.reportCoreBroken()
		e.executeInputLineFallback(line)
	}
	return nil
}

// registerInputFuncs registers rune._input.* primitives.
// The public rune.input API is defined in Lua (input.lua).
func (e *Engine) registerInputFuncs() {
	e.vm.RegisterModule("rune._input", map[string]script.GoFunc{
		"rewrite_error": func(c *script.Call) error {
			if err := validateRewrite(c.Str(1), c.Str(2) == "command"); err != nil {
				c.Return(err.Error())
			}
			return nil
		},

		"get": func(c *script.Call) error {
			c.Return(e.host.InputGet())
			return nil
		},

		"set": func(c *script.Call) error {
			e.host.InputSet(c.Str(1))
			return nil
		},

		// rune._input.restore(text, mode) restores both content and submission
		// interpretation. This is intentionally separate from set(): ordinary
		// script edits preserve the current UI mode, while history recall needs
		// to distinguish equal command and verbatim entries.
		"restore": func(c *script.Call) error {
			text := c.Str(1)
			modeName := c.Str(2)
			mode := input.ModeCommand
			switch modeName {
			case "command":
			case "verbatim":
				mode = input.ModeVerbatim
			default:
				return c.Errorf("bad argument #2 (mode must be 'command' or 'verbatim')")
			}
			e.host.InputSetSubmission(input.Submission{Text: text, Mode: mode})
			return nil
		},

		// rune._input.echo(text) echoes text the way Rune echoes a typed
		// line: OnEcho (control characters made visible, then the echo
		// hooks: core styling, log-echo, user rewrites or hiding), then a
		// sanitized print, as Session does for submissions. Unconditional, like
		// rune.history.add: an input hook checks ctx.hidden before calling it.
		"echo": func(c *script.Call) error {
			if styled, show := e.OnEcho(c.Str(1)); show {
				e.host.Print(styled)
			}
			return nil
		},

		// Cursor primitives
		"get_cursor": func(c *script.Call) error {
			c.Return(e.host.InputGetCursor())
			return nil
		},

		"set_cursor": func(c *script.Call) error {
			pos := c.Int(1)
			e.host.InputSetCursor(pos)
			return nil
		},

		// Editor mode primitive. The host call blocks in $EDITOR for as
		// long as the user edits, so it runs outside the watchdog deadline.
		"open_editor": func(c *script.Call) error {
			initial := c.OptStr(1, "")
			var result string
			var ok bool
			if err := e.pauseWatchdog(func() {
				result, ok = e.host.OpenEditor(initial)
			}); err != nil {
				return err
			}
			c.Return(result, ok)
			return nil
		},
	}, nil)
}

// historySnapshot keeps picker positions stable even if the host records
// more submissions before selection. Position 1 is newest, as in history.find.
type historySnapshot []input.Submission

func (h historySnapshot) pickerItems() []ui.PickerItem {
	items := make([]ui.PickerItem, len(h))
	for i := range items {
		entry := h[len(h)-1-i]
		items[i] = ui.PickerItem{Text: entry.Text, Value: strconv.Itoa(i + 1)}
		if entry.Mode == input.ModeVerbatim {
			items[i].Description = "verbatim"
		}
	}
	return items
}

// registerHistoryFuncs registers rune._history.* primitives.
// The public rune.history API is defined in Lua (history.lua).
func (e *Engine) registerHistoryFuncs() {
	e.vm.RegisterType("HistorySnapshot", map[string]script.GoFunc{
		"at": func(c *script.Call) error {
			h, ok := c.Payload(1).(historySnapshot)
			if !ok {
				return c.Errorf("history snapshot expected")
			}
			pos := c.Int(2)
			if pos >= 1 && pos <= len(h) {
				entry := h[len(h)-pos]
				c.Return(entry.Text, entry.Mode.String())
			}
			return nil
		},
	})

	e.vm.RegisterModule("rune._history", map[string]script.GoFunc{
		// Public history exposes only the text of each submission, oldest first.
		"get": func(c *script.Call) error {
			history := e.host.HistoryEntries()
			texts := make([]any, len(history))
			for i, entry := range history {
				texts[i] = entry.Text
			}
			c.Return(script.Tree{V: texts})
			return nil
		},

		"snapshot": func(c *script.Call) error {
			h := historySnapshot(e.host.HistoryEntries())
			c.Return(script.Obj{Type: "HistorySnapshot", Payload: h})
			return nil
		},

		// rune._history.find(prefix, from, step) - Walk history from position
		// from (1 = newest) by step (1 = older, -1 = newer) and return the
		// first entry whose text starts with prefix as position, text, mode,
		// or nothing. An empty prefix matches the entry at from. Lets Up and
		// Down move one entry without copying the whole history into Lua.
		"find": func(c *script.Call) error {
			prefix, from, step := c.Str(1), c.Int(2), c.Int(3)
			if step != 1 && step != -1 {
				return c.Errorf("rune._history.find: step must be 1 or -1")
			}
			history := e.host.HistoryEntries()
			for pos := from; pos >= 1 && pos <= len(history); pos += step {
				entry := history[len(history)-pos]
				if strings.HasPrefix(entry.Text, prefix) {
					c.Return(pos, entry.Text, entry.Mode.String())
					return nil
				}
			}
			return nil
		},

		// Expansion may match a later line or skip leading whitespace.
		// Only rule out impossible blocks here. Lua checks the actual prefix
		// and command syntax before replaying a physical line.
		"candidate": func(c *script.Call) error {
			prefix, from := c.Str(1), c.Int(2)
			history := e.host.HistoryEntries()
			for pos := from; pos >= 1 && pos <= len(history); pos++ {
				entry := history[len(history)-pos]
				if entry.Mode == input.ModeCommand && strings.Contains(entry.Text, prefix) {
					c.Return(pos, entry.Text)
					break
				}
			}
			return nil
		},

		// rune._history.add(cmd) - Add a command to history
		"add": func(c *script.Call) error {
			cmd := c.Str(1)
			if !input.ValidCommandText(cmd) {
				return c.Errorf("rune.history.add only accepts valid command text; terminal controls are not allowed")
			}
			e.host.HistoryAdd(cmd)
			return nil
		},
	}, nil)
}

// The caller has already split physical lines for both modes.
func (e *Engine) executeInputLineFallback(line input.Line) {
	if line.Mode == input.ModeCommand && strings.HasPrefix(line.Text, "/") {
		switch strings.TrimRight(line.Text, " \t") {
		case "/quit":
			e.host.Quit()
			return
		case "/reload":
			e.host.Reload()
			return
		}
		// Without the dispatcher we cannot distinguish a local command
		// from a slash-prefixed password. Verbatim mode stays literal.
		if len(line.Text) > 1 && line.Text[1] != ' ' && line.Text[1] != '\t' {
			e.host.Print("Slash command withheld while Lua is unavailable. Use /reload or verbatim mode.")
			return
		}
	}
	if err := e.host.Send(line.Text); err != nil {
		e.reportError("input fallback", err)
	}
}
