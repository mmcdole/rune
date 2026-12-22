package lua

import (
	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/text"
)

// registerCoreFuncs registers the line object type and internal rune._*
// primitives (wrapped by Lua).
func (e *Engine) registerCoreFuncs() {
	// Line objects arrive in output and prompt hooks: :raw() keeps ANSI
	// codes, :clean() strips them.
	e.vm.RegisterType("line", map[string]script.GoFunc{
		"raw": func(c *script.Call) error {
			line, ok := c.Payload(1).(*text.Line)
			if !ok {
				return c.Errorf("line expected")
			}
			c.Return(line.Raw)
			return nil
		},
		"clean": func(c *script.Call) error {
			line, ok := c.Payload(1).(*text.Line)
			if !ok {
				return c.Errorf("line expected")
			}
			c.Return(line.Clean)
			return nil
		},
	})

	e.vm.RegisterModule("rune", map[string]script.GoFunc{
		// rune._send_raw(text): Bypasses alias processing, writes directly to socket.
		// Returns true, or nil + error message.
		"_send_raw": func(c *script.Call) error {
			cmd := c.Str(1)
			if err := e.host.Send(cmd); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},

		// rune._echo(text): Outputs text to the local game window and
		// returns the string printed (numbers are formatted here).
		"_echo": func(c *script.Call) error {
			msg := c.Str(1)
			e.host.Print(msg)
			c.Return(msg)
			return nil
		},

		// rune._watchdog_expired(): true once the current Lua entry has
		// used up its watchdog budget.
		"_watchdog_expired": func(c *script.Call) error {
			c.Return(e.budgetExhausted())
			return nil
		},

		// rune._time(): Wall-clock seconds since the Unix epoch, with
		// sub-second precision.
		"_time": func(c *script.Call) error {
			c.Return(float64(e.host.Now().UnixNano()) / 1e9)
			return nil
		},

		// rune._clock(): Monotonic seconds elapsed since the engine started,
		// with nanosecond float64 precision.
		"_clock": func(c *script.Call) error {
			c.Return(e.host.Now().Sub(e.startTime).Seconds())
			return nil
		},

		// rune._quit(): Exit the client
		"_quit": func(c *script.Call) error {
			e.host.Quit()
			return nil
		},

		// rune._connect(address): Connect to server
		"_connect": func(c *script.Call) error {
			addr := c.Str(1)
			e.host.Connect(addr)
			return nil
		},

		// rune._disconnect(): Disconnect from server
		"_disconnect": func(c *script.Call) error {
			e.host.Disconnect()
			return nil
		},

		// rune._reload(): Reload all scripts
		"_reload": func(c *script.Call) error {
			e.host.Reload()
			return nil
		},

		// rune._strip_ansi(text): Remove ANSI escape sequences.
		// Used by rune.line.new so Lua-built line objects get the same
		// clean text as lines arriving from the server.
		"_strip_ansi": func(c *script.Call) error {
			s := c.Str(1)
			c.Return(text.StripANSI(s))
			return nil
		},

		// rune._load(path): Load a Lua script (runs immediately, no round-trip).
		// Returns true, or nil + error message.
		"_load": func(c *script.Call) error {
			path := c.Str(1)
			if err := e.DoFile(path); err != nil {
				return fail(c, err)
			}
			e.notify("loaded", path)
			c.Return(true)
			return nil
		},
	}, nil)
}
