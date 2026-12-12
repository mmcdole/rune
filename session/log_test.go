package session

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestLogCapturesSessionToFile drives a logged session end-to-end and
// verifies the file reads like the screen: ANSI-stripped output, the locally
// echoed command, no gagged lines, start/stop stamps.
func TestLogCapturesSessionToFile(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	path := filepath.Join(s.config.ConfigDir, "session.log")
	userInput(s, "/log start "+path)
	if path, _ := s.log.Status(); path == "" {
		t.Fatal("log not active after /log start")
	}

	if err := s.engine.DoString("gag",
		`rune.trigger.contains("secret", function() end, {gag=true})`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Hello \x1b[31mred\x1b[0m world")
	completeLine(s, "a secret line")
	userInput(s, "kill rat")
	userInput(s, "/log stop")

	if path, _ := s.log.Status(); path != "" {
		t.Fatal("log still active after /log stop")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}
	content := string(data)

	if !strings.Contains(content, "Hello red world") {
		t.Errorf("expected ANSI-stripped output line in log, got:\n%s", content)
	}
	if strings.Contains(content, "\x1b") {
		t.Errorf("log contains raw ANSI escapes:\n%q", content)
	}
	if !strings.Contains(content, "> kill rat") {
		t.Errorf("expected echoed input in log, got:\n%s", content)
	}
	if strings.Contains(content, "secret") {
		t.Errorf("gagged line leaked into log:\n%s", content)
	}
	if !strings.Contains(content, "--- Log started") ||
		!strings.Contains(content, "--- Log stopped") {
		t.Errorf("expected start/stop stamps, got:\n%s", content)
	}
}

// TestLogDefaultPathUnderStateDir verifies /log start with no argument
// creates a timestamped file under <state>/logs/, leaving the config
// directory untouched, and that rune.state_dir survives /reload.
func TestLogDefaultPathUnderStateDir(t *testing.T) {
	configDir, stateDir := t.TempDir(), t.TempDir()
	s, _, uiMock := bootTestSession(t, Config{ConfigDir: configDir, StateDir: stateDir})
	uiMock.drainPrinted()

	reloadNow(s)
	assertSessionLua(t, s.engine, fmt.Sprintf(
		`assert(rune.state_dir == %q, "state_dir " .. tostring(rune.state_dir))
		 assert(rune.config_dir == %q, "config_dir " .. tostring(rune.config_dir))`,
		stateDir, configDir))

	userInput(s, "/log start")
	path, _ := s.log.Status()
	if path == "" {
		t.Fatal("log not active after /log start")
	}
	wantPrefix := filepath.Join(stateDir, "logs") + string(filepath.Separator)
	if !strings.HasPrefix(path, wantPrefix) {
		t.Errorf("default log path = %q, want under %q", path, wantPrefix)
	}
	if _, err := os.Stat(filepath.Join(configDir, "logs")); !os.IsNotExist(err) {
		t.Errorf("config dir must not get a logs directory (stat err %v)", err)
	}
}

// TestLogRelativePathUnderStateDir verifies a relative /log path lands in
// <state>/logs/ whatever the working directory, and an absolute path is
// used as given.
func TestLogRelativePathUnderStateDir(t *testing.T) {
	stateDir := t.TempDir()
	s, _, uiMock := bootTestSession(t, Config{ConfigDir: t.TempDir(), StateDir: stateDir})
	uiMock.drainPrinted()
	t.Chdir(t.TempDir())

	userInput(s, "/log start quest.log")
	path, _ := s.log.Status()
	if want := filepath.Join(stateDir, "logs", "quest.log"); path != want {
		t.Errorf("relative log path = %q, want %q", path, want)
	}
	if _, err := os.Stat("quest.log"); !os.IsNotExist(err) {
		t.Errorf("relative log must not land in the working directory (stat err %v)", err)
	}

	userInput(s, "/log stop")
	abs := filepath.Join(t.TempDir(), "elsewhere.log")
	userInput(s, "/log start "+abs)
	if path, _ := s.log.Status(); path != abs {
		t.Errorf("absolute log path = %q, want %q", path, abs)
	}
}

// TestLogDefaultPathWithRelativeStateDir verifies a relative StateDir does not
// double the state/logs prefix when /log start uses the default timestamp path.
func TestLogDefaultPathWithRelativeStateDir(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	s, _, uiMock := bootTestSession(t, Config{ConfigDir: t.TempDir(), StateDir: "rel-state"})
	uiMock.drainPrinted()

	userInput(s, "/log start")
	path, _ := s.log.Status()
	if path == "" {
		t.Fatal("log not active after /log start")
	}
	wantDir := filepath.Join(cwd, "rel-state", "logs")
	if filepath.Dir(path) != wantDir {
		t.Errorf("default log dir = %q, want %q (full path: %q)", filepath.Dir(path), wantDir, path)
	}
}

// TestLogCreatesPrivateDirsAndFiles verifies the directories /log start
// creates are 0700 and a new log file is 0600.
func TestLogCreatesPrivateDirsAndFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	s, _, uiMock := bootTestSession(t, Config{ConfigDir: t.TempDir(), StateDir: stateDir})
	uiMock.drainPrinted()

	userInput(s, "/log start")
	path, _ := s.log.Status()
	if path == "" {
		t.Fatal("log not active after /log start")
	}
	for _, dir := range []string{stateDir, filepath.Join(stateDir, "logs")} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o700 {
			t.Errorf("%s mode = %o, want 700", dir, mode)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("log file mode = %o, want 600", mode)
	}
}

// TestLogDefaultPathUnderConfigDir verifies that a session given only a
// config directory (StateDir empty) logs under <config>/logs/.
func TestLogDefaultPathUnderConfigDir(t *testing.T) {
	s, _, _ := newTestSession(t)

	userInput(s, "/log start")
	path, _ := s.log.Status()
	if path == "" {
		t.Fatal("log not active after /log start")
	}
	wantPrefix := filepath.Join(s.config.ConfigDir, "logs") + string(filepath.Separator)
	if !strings.HasPrefix(path, wantPrefix) {
		t.Errorf("default log path = %q, want under %q", path, wantPrefix)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("default log file not created: %v", err)
	}
}

// TestLogSurvivesReload verifies the Go-owned file handle keeps
// logging across the Lua VM teardown of /reload.
func TestLogSurvivesReload(t *testing.T) {
	s, _, _ := newTestSession(t)

	path := filepath.Join(s.config.ConfigDir, "reload.log")
	userInput(s, "/log start "+path)

	reloadNow(s)

	if got, _ := s.log.Status(); got != path {
		t.Fatalf("log did not survive reload: path=%q, want %q", got, path)
	}

	completeLine(s, "after reload")
	userInput(s, "/log stop")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading log: %v", err)
	}
	if !strings.Contains(string(data), "after reload") {
		t.Errorf("line after reload missing from log:\n%s", data)
	}
}

func TestLogModeBelongsToOpenFile(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
		rune.session.set("log_raw", "mine")
		assert(rune.log.start("plain.log"))
		assert(rune.session.get("log_raw") == "mine")
		assert(select("#", rune.log.status()) == 1)
		assert(select("#", rune.log.write("direct")) == 0)
	`)
	reloadNow(s)
	completeLine(s, "\x1b[31mplain\x1b[0m")
	assertSessionLua(t, s.engine, `
		assert(rune.log.start("raw.log", {raw = true}))
		assert(not rune.log.start("raw.log/invalid"))
		rune.session.delete("log_raw")
	`)
	reloadNow(s)
	completeLine(s, "\x1b[31mraw\x1b[0m")
	assertSessionLua(t, s.engine, `assert(rune.log.stop())`)
	for _, name := range []string{"plain", "raw"} {
		data, err := os.ReadFile(filepath.Join(s.config.StateDir, "logs", name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		want := "\nplain\n"
		if name == "raw" {
			want = "\n\x1b[31mraw\x1b[0m\n"
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s log missing %q in %q", name, want, data)
		}
	}
}

func TestLogHooksStopAfterHostClosesLog(t *testing.T) {
	s, _, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `assert(rune.log.start("closed.log"))`)
	s.log.Stop()
	completeLine(s, "discover closed log")
	assertSessionLua(t, s.engine, `
		writes = 0
		rune._log.write = function() writes = writes + 1 end
	`)
	completeLine(s, "no retry")
	assertSessionLua(t, s.engine, `
		rune.input.echo("no retry")
		assert(writes == 0, "hooks still writing")
	`)
}

func TestLogStartTildePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("home", home)
	cwd := t.TempDir()
	t.Chdir(cwd)
	s, _, _ := newTestSession(t)
	for _, tc := range []struct{ path, want string }{
		{"~/session.log", filepath.Join(home, "session.log")},
		// not this user's home: a relative path, so under <state>/logs
		{"~user/session.log", filepath.Join(s.config.StateDir, "logs", "~user", "session.log")},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got, err := s.log.Start(tc.path, false)
			if err != nil {
				t.Fatal(err)
			}
			defer s.log.Stop()
			if got != tc.want {
				t.Fatalf("logStart(%q) = %q, want %q", tc.path, got, tc.want)
			}
			if _, err := s.log.WriteLine("test line"); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if string(content) != "test line\n" {
				t.Fatalf("log content = %q", content)
			}
		})
	}
}
