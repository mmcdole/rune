// Package paths resolves the filesystem paths users give Rune: the config
// and state directories, and script or log paths that may start with ~.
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
		return expandHome(cliDir)
	}
	if envDir := os.Getenv("RUNE_CONFIG_DIR"); envDir != "" {
		return expandHome(envDir)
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

// StateDir applies the precedence for Rune's state directory, where it
// keeps files it writes while running (session logs): a non-empty CLI value
// wins, followed by RUNE_STATE_DIR, then the platform default. It does not
// follow ConfigDir, so a config directory kept elsewhere (a dotfiles repo)
// still leaves its logs out of it.
func StateDir(cliDir string) string {
	if cliDir != "" {
		return expandHome(cliDir)
	}
	if envDir := os.Getenv("RUNE_STATE_DIR"); envDir != "" {
		return expandHome(envDir)
	}

	var base string

	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
		}
	} else {
		base = os.Getenv("XDG_STATE_HOME")
		if base == "" {
			home, _ := os.UserHomeDir()
			base = filepath.Join(home, ".local", "state")
		}
	}

	return filepath.Join(base, "rune")
}

// Resolve expands a leading ~ and returns the absolute path.
func Resolve(path string) (string, error) {
	return filepath.Abs(expandHome(path))
}

// ResolveUnder is Resolve for paths named relative to base: a leading ~ is
// expanded, an absolute path is kept, and a relative path is joined onto base
// instead of the working directory. Returns the absolute path.
func ResolveUnder(base, path string) (string, error) {
	p := expandHome(path)
	if !filepath.IsAbs(p) {
		p = filepath.Join(expandHome(base), p)
	}
	return filepath.Abs(p)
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
