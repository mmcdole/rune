package lua

import "github.com/mmcdole/rune/script"

// registerLogFuncs registers rune._log.* primitives.
// The public rune.log API and the hooks that decide what gets written
// are defined in Lua (log.lua). Go owns the file handle and mode, so an
// active log survives /reload.
func (e *Engine) registerLogFuncs() {
	e.vm.RegisterModule("rune._log", map[string]script.GoFunc{
		// rune._log.start(path, raw): open a log file (append, parents created).
		// Returns the resolved path, or nil + error message.
		"start": func(c *script.Call) error {
			path := c.Str(1)
			resolved, err := e.host.LogStart(path, c.Bool(2))
			if err != nil {
				return fail(c, err)
			}
			c.Return(resolved)
			return nil
		},

		// rune._log.stop(): close the log. Returns true if one was open.
		"stop": func(c *script.Call) error {
			c.Return(e.host.LogStop())
			return nil
		},

		// rune._log.write(text): return true if the line was written.
		"write": func(c *script.Call) error {
			c.Return(e.host.LogWrite(c.Str(1)))
			return nil
		},

		// rune._log.status(): returns path and mode, or nil.
		"status": func(c *script.Call) error {
			path, raw := e.host.ActiveLog()
			switch {
			case path == "":
				c.Return(nil)
			case raw:
				c.Return(path, "raw")
			default:
				c.Return(path, "plain")
			}
			return nil
		},
	}, nil)
}
