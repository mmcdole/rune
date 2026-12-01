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
