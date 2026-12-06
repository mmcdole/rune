package lua

import (
	"embed"
	"fmt"
)

//go:embed core/*.lua
var coreFS embed.FS

// coreOrder is the boot order of the embedded core (lua/core/<name>.lua).
// A file loads after everything it uses at load time; run-time calls do
// not constrain the order. TestCoreOrderMatchesEmbeddedFiles keeps this
// list and the embedded files in step.
var coreOrder = []string{
	// Foundation: no load-time dependency on other core files.
	"base", "style", "guard", "json", "regex", "registry",
	// Registries: commands first, so every later file can add its own /command.
	"commands", "hooks", "binds", "timers", "aliases", "triggers",
	// Screen: ui creates rune.ui, bars extends it with bar management and the default status bar.
	"ui", "bars",
	// Input
	"input", "history", "completion",
	// Features
	"connection", "gmcp", "http", "log", "profile",
	// Last: the banner prints only once everything above has loaded.
	"notices",
}

// LoadCore runs the embedded core scripts in coreOrder, then seals the
// registries: everything registered so far becomes a core default that
// clear() restores. Each chunk is named by its path (core/<name>.lua) so
// errors and source attribution never read like a user script.
func (e *Engine) LoadCore() error {
	for _, name := range coreOrder {
		path := "core/" + name + ".lua"
		src, err := coreFS.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if err := e.DoString(path, string(src)); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return e.DoString("core/seal", "rune._registry.seal()")
}
