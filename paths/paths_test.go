package paths

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestConfigDirPrecedence(t *testing.T) {
	t.Setenv("RUNE_CONFIG_DIR", "/env/rune")

	if got := ConfigDir(""); got != "/env/rune" {
		t.Errorf("environment directory = %q, want /env/rune", got)
	}
	if got := ConfigDir("/flag/rune"); got != "/flag/rune" {
		t.Errorf("flag directory = %q, want /flag/rune", got)
	}
}

func TestStateDirPrecedence(t *testing.T) {
	t.Setenv("RUNE_STATE_DIR", "/env/state")
	t.Setenv("RUNE_CONFIG_DIR", "/env/config")

	if got := StateDir(""); got != "/env/state" {
		t.Errorf("environment directory = %q, want /env/state", got)
	}
	if got := StateDir("/flag/state"); got != "/flag/state" {
		t.Errorf("flag directory = %q, want /flag/state", got)
	}
}

func TestStateDirDefault(t *testing.T) {
	t.Setenv("RUNE_STATE_DIR", "")
	// The config directory never moves the state directory.
	t.Setenv("RUNE_CONFIG_DIR", "/env/config")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("home", home)

	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "Local"))
		if got, want := StateDir(""), filepath.Join(home, "Local", "rune"); got != want {
			t.Errorf("LOCALAPPDATA default = %q, want %q", got, want)
		}
		t.Setenv("LOCALAPPDATA", "")
		if got, want := StateDir(""), filepath.Join(home, "AppData", "Local", "rune"); got != want {
			t.Errorf("USERPROFILE fallback = %q, want %q", got, want)
		}
		return
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "xdg-state"))
	if got, want := StateDir(""), filepath.Join(home, "xdg-state", "rune"); got != want {
		t.Errorf("XDG_STATE_HOME default = %q, want %q", got, want)
	}
	t.Setenv("XDG_STATE_HOME", "")
	if got, want := StateDir(""), filepath.Join(home, ".local", "state", "rune"); got != want {
		t.Errorf("home fallback = %q, want %q", got, want)
	}
}

func TestResolveUnder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("home", home)
	base := filepath.Join(t.TempDir(), "logs")
	abs := filepath.Join(t.TempDir(), "elsewhere.log")
	tests := []struct{ path, want string }{
		{"quest.log", filepath.Join(base, "quest.log")},
		{filepath.Join("sub", "quest.log"), filepath.Join(base, "sub", "quest.log")},
		{abs, abs},
		{"~/home.log", filepath.Join(home, "home.log")},
	}
	for _, tc := range tests {
		got, err := ResolveUnder(base, tc.path)
		if err != nil || got != tc.want {
			t.Errorf("ResolveUnder(%q) = %q, %v; want %q", tc.path, got, err, tc.want)
		}
	}
	if got, err := ResolveUnder("~/state/logs", "quest.log"); err != nil || got != filepath.Join(home, "state", "logs", "quest.log") {
		t.Errorf("ResolveUnder(~/state/logs, quest.log) = %q, %v", got, err)
	}
}

func TestDirOverridesExpandTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("home", home)

	t.Setenv("RUNE_CONFIG_DIR", "~/cfg")
	if got, want := ConfigDir(""), filepath.Join(home, "cfg"); got != want {
		t.Errorf("RUNE_CONFIG_DIR tilde = %q, want %q", got, want)
	}
	if got, want := ConfigDir("~/flag-cfg"), filepath.Join(home, "flag-cfg"); got != want {
		t.Errorf("ConfigDir flag tilde = %q, want %q", got, want)
	}

	t.Setenv("RUNE_STATE_DIR", "~/state")
	if got, want := StateDir(""), filepath.Join(home, "state"); got != want {
		t.Errorf("RUNE_STATE_DIR tilde = %q, want %q", got, want)
	}
	if got, want := StateDir("~/flag-state"), filepath.Join(home, "flag-state"); got != want {
		t.Errorf("StateDir flag tilde = %q, want %q", got, want)
	}
}

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("home", home)
	tests := []struct{ path, want string }{
		{"", ""},
		{"~", home},
		{"~/", home},
		{"~/dir/file", filepath.Join(home, "dir", "file")},
		{"~user", "~user"},
		{"~user/x", "~user/x"},
		{"~other/x", "~other/x"},
		{"relative/file", "relative/file"},
		{"dir/~/file", "dir/~/file"},
		{home, home},
	}
	backslash := `~\dir\file`
	wantBackslash := backslash
	if runtime.GOOS == "windows" {
		wantBackslash = filepath.Join(home, "dir", "file")
	}
	tests = append(tests, struct{ path, want string }{backslash, wantBackslash})
	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			if got := expandHome(tc.path); got != tc.want {
				t.Errorf("expandHome(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestExpandHomeWithoutHome(t *testing.T) {
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		t.Skip("platform provides a default home")
	}
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("home", "")
	for _, path := range []string{"~", "~/x", "~user/x"} {
		if got := expandHome(path); got != path {
			t.Errorf("expandHome(%q) = %q without a home", path, got)
		}
	}
}
