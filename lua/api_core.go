package lua

import (
	"math"

	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/text"
)

// fail returns nil plus err's message to the script. Primitives use it for
// recoverable runtime failures (not connected, file not found); raising is
// reserved for programmer errors like wrong argument types (c.Str and friends).
func fail(c *script.Call, err error) error {
	c.Return(nil, err.Error())
	return nil
}

// nonEmptyStringArg reads argument 1 as a non-empty string or returns a
// caller-attributed error naming api and argName.
func nonEmptyStringArg(c *script.Call, api, argName string) (string, error) {
	if v := c.Arg(1); v.Kind() == script.KindString && v.Str() != "" {
		return v.Str(), nil
	}
	return "", c.Errorf("%s: %s must be a non-empty string", api, argName)
}

// finiteInt returns v's integer value when v is a finite whole number in [min, max].
func finiteInt(v script.Value, min, max int) (int, bool) {
	if v.Kind() != script.KindNumber {
		return 0, false
	}
	n := v.Num()
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n ||
		n < float64(min) || n > float64(max) {
		return 0, false
	}
	return int(n), true
}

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

		// rune._echo(text): Outputs text to the local game window
		"_echo": func(c *script.Call) error {
			msg := c.Str(1)
			e.host.Print(msg)
			return nil
		},

		// rune._watchdog_expired(): true once the current Lua entry has
		// passed its watchdog deadline.
		"_watchdog_expired": func(c *script.Call) error {
			c.Return(e.deadlineExceeded())
			return nil
		},

		// rune._time(): Wall-clock seconds since the Unix epoch, with
		// sub-second precision.
		"_time": func(c *script.Call) error {
			c.Return(float64(e.host.Now().UnixNano()) / 1e9)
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
