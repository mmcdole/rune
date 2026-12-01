// Package paths resolves the filesystem paths users give Rune: the config
// directory and script or log paths that may start with ~.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

// ConfigDir applies the precedence for Rune's configuration directory: a
// non-empty CLI value wins, followed by RUNE_CONFIG_DIR, then the platform
// default.
func ConfigDir(cliDir string) string {
	if cliDir != "" {
		return cliDir
	}
	if envDir := os.Getenv("RUNE_CONFIG_DIR"); envDir != "" {
		return envDir
	}

	var base string

	if runtime.GOOS == "windows" {
		base = os.Getenv("APPDATA")
		if base == "" {
			base = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Roaming")
		}
	} else {
		base = os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			home, _ := os.UserHomeDir()
			base = filepath.Join(home, ".config")
		}
	}

	return filepath.Join(base, "rune")
}

// Resolve expands a leading ~ and returns the absolute path.
func Resolve(path string) (string, error) {
	return filepath.Abs(expandHome(path))
}

// expandHome expands ~ and paths beginning with ~/ to the current user's
// home directory. It also accepts the native path separator. Named-user paths
// such as ~user/x are left unchanged, as are paths when no home is available.
func expandHome(path string) string {
	if path != "~" && (len(path) < 2 || path[0] != '~' || !os.IsPathSeparator(path[1])) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}
