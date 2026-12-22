package lua

import (
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/ui"
)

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
