package lua

import (
	"math"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// ClientState holds the current client state for Lua access.
type ClientState struct {
	Connected    bool
	Address      string
	Scrolled     bool // output is scrolled back from live tailing
	ScrollLines  int  // Lines behind live (when scrolled)
	SearchActive bool // scrollback-search navigator is trapping input
	Width        int  // Terminal width
	Height       int  // Terminal height
}

// engineConfig is Rune's typed application configuration. Go owns the values,
// defaults, and validation; Lua exposes the public rune.config facade.
type engineConfig struct {
	commandSeparator string
	historyCharacter string
	checkForUpdates  bool
	ui               ui.Config
}

func defaultConfig() engineConfig {
	return engineConfig{
		commandSeparator: ";",
		historyCharacter: "!",
		checkForUpdates:  true,
	}
}

// Config returns the current UI-facing configuration.
func (e *Engine) Config() ui.Config { return e.config.ui }

// CheckForUpdates reports whether automatic startup update checks are enabled.
func (e *Engine) CheckForUpdates() bool { return e.config.checkForUpdates }

// UpdateState pushes new client state to the Lua rune._state table.
// Called by Session when connection or scroll state changes.
func (e *Engine) UpdateState(state ClientState) {
	e.vm.SetModuleField("rune._state", "connected", state.Connected)
	e.vm.SetModuleField("rune._state", "address", state.Address)
	scrollMode := "live"
	if state.Scrolled {
		scrollMode = "scrolled"
	}
	e.vm.SetModuleField("rune._state", "scroll_mode", scrollMode)
	e.vm.SetModuleField("rune._state", "scroll_lines", state.ScrollLines)
	e.vm.SetModuleField("rune._state", "search_active", state.SearchActive)
	e.vm.SetModuleField("rune._state", "width", state.Width)
	e.vm.SetModuleField("rune._state", "height", state.Height)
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

// registerConfigFuncs registers the rune._config primitives behind the public
// rune.config.get/set wrappers in base.lua.
func (e *Engine) registerConfigFuncs() {
	e.vm.RegisterModule("rune._config", map[string]script.GoFunc{
		"get": func(c *script.Call) error {
			if c.Arg(1).Kind() != script.KindString {
				return c.Errorf("config key must be a string")
			}
			switch key := c.Str(1); key {
			case "command_separator":
				c.Return(e.config.commandSeparator)
			case "history_character":
				c.Return(e.config.historyCharacter)
			case "keep_input":
				c.Return(e.config.ui.KeepInput)
			case "numpad":
				c.Return(e.config.ui.Numpad)
			case "mouse":
				c.Return(e.config.ui.Mouse)
			case "check_for_updates":
				c.Return(e.config.checkForUpdates)
			default:
				return c.Errorf("unknown config key %q", key)
			}
			return nil
		},

		"set": func(c *script.Call) error {
			if c.Arg(1).Kind() != script.KindString {
				return c.Errorf("config key must be a string")
			}
			switch key := c.Str(1); key {
			case "command_separator":
				if c.Arg(2).Kind() != script.KindString {
					return c.Errorf("config %q must be a string", key)
				}
				separator := c.Str(2)
				if separator == "" {
					return c.Errorf("config %q must not be empty", key)
				}
				e.config.commandSeparator = separator
			case "history_character":
				if c.Arg(2).Kind() != script.KindString {
					return c.Errorf("config %q must be a string", key)
				}
				value := c.Str(2)
				if value == "/" {
					return c.Errorf("config %q cannot use reserved character /", key)
				}
				if !validHistoryCharacter(value) {
					return c.Errorf("config %q must be empty or one visible non-whitespace character", key)
				}
				e.config.historyCharacter = value
			case "keep_input":
				e.config.ui.KeepInput = c.Bool(2)
			case "numpad":
				e.config.ui.Numpad = c.Bool(2)
			case "mouse":
				e.config.ui.Mouse = c.Bool(2)
			case "check_for_updates":
				e.config.checkForUpdates = c.Bool(2)
			default:
				return c.Errorf("unknown config key %q", key)
			}
			return nil
		},
	}, nil)
}

// registerStateFuncs creates the rune._state table that Go pushes
// client state into. Lua exposes it as the read-only rune.state proxy
// (base.lua), so scripts cannot corrupt Go-owned state.
func (e *Engine) registerStateFuncs() {
	// Initialize with defaults
	e.vm.RegisterModule("rune._state", nil, map[string]any{
		"connected":     false,
		"address":       "",
		"scroll_mode":   "live",
		"scroll_lines":  0,
		"search_active": false,
		"width":         0,
		"height":        0,
	})
}

// registerStoreFuncs registers rune._store.* and rune._worlds.* (durable,
// disk-backed) and rune._session.* (in-memory, kept across /reload)
// primitives. The public APIs are defined in Lua (base.lua, connection.lua).
func (e *Engine) registerStoreFuncs() {
	e.vm.RegisterModule("rune._store", jsonStoreFuncs(e.host.Store), nil)
	e.vm.RegisterModule("rune._worlds", jsonStoreFuncs(e.host.Worlds), nil)

	e.vm.RegisterModule("rune._session", map[string]script.GoFunc{
		// rune._session.set(key, value): store a string
		"set": func(c *script.Call) error {
			key := c.Str(1)
			value := c.Str(2)
			e.sessionStore[key] = value
			return nil
		},

		// rune._session.get(key): returns the string, or nil if unset
		"get": func(c *script.Call) error {
			key := c.Str(1)
			if v, ok := e.sessionStore[key]; ok {
				c.Return(v)
			} else {
				c.Return(nil)
			}
			return nil
		},

		// rune._session.delete(key): remove a key
		"delete": func(c *script.Call) error {
			key := c.Str(1)
			delete(e.sessionStore, key)
			return nil
		},
	}, nil)
}

// jsonStoreFuncs returns the script functions for one durable store. They look
// the store up on each call.
func jsonStoreFuncs(store func() JSONStore) map[string]script.GoFunc {
	return map[string]script.GoFunc{
		// set(key, value): value may be a string, number,
		// boolean, or JSON-able table; nil deletes the key.
		// Returns true, or nil + error message.
		"set": func(c *script.Call) error {
			key := c.Str(1)
			value := c.Arg(2)

			if value.IsNil() {
				if err := store().Delete(key); err != nil {
					return fail(c, err)
				}
				c.Return(true)
				return nil
			}

			raw, err := encodeJSONValue(value, nil, boundedJSON)
			if err != nil {
				return fail(c, err)
			}
			if err := store().Set(key, raw); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},

		// get(key): returns the decoded value, or nil.
		"get": func(c *script.Call) error {
			key := c.Str(1)
			raw, ok := store().Get(key)
			if !ok {
				c.Return(nil)
				return nil
			}
			v, err := decodeJSON(raw, compatibleJSON)
			if err != nil {
				return fail(c, err)
			}
			c.Return(script.Tree{V: v})
			return nil
		},

		// keys(): returns the stored keys as a sorted array.
		"keys": func(c *script.Call) error {
			keys := []any{}
			for _, key := range store().Keys() {
				keys = append(keys, key)
			}
			c.Return(script.Tree{V: keys})
			return nil
		},

		// delete(key): returns true, or nil + error message.
		"delete": func(c *script.Call) error {
			key := c.Str(1)
			if err := store().Delete(key); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},
	}
}

// ---------------------------------------------------------------------------
// Call helpers
// ---------------------------------------------------------------------------

func validHistoryCharacter(value string) bool {
	if value == "" {
		return true
	}
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) != 1 {
		return false
	}
	r, _ := utf8.DecodeRuneInString(value)
	return unicode.IsGraphic(r) && !unicode.IsSpace(r) && runewidth.RuneWidth(r) > 0
}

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

// toDuration converts script number seconds to Go duration.
func toDuration(seconds float64) time.Duration {
	return time.Duration(seconds * float64(time.Second))
}
