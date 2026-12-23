package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// --- Durable store ---

// TestStoreSurvivesRestart writes through rune.store in one session
// and reads it back in a fresh session sharing the config dir - the
// disk round trip that rune.session state deliberately lacks.
func TestStoreSurvivesRestart(t *testing.T) {
	dir := t.TempDir()

	s1, _, _ := bootTestSession(t, Config{ConfigDir: dir})
	if err := s1.engine.DoString("write",
		`assert(rune.store.set("prefs", { greet = { text = "Hail" } }))`); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(dir, "store.json")); err != nil {
		t.Fatalf("store.json not written: %v", err)
	}

	s2, _, _ := bootTestSession(t, Config{ConfigDir: dir})
	if err := s2.engine.DoString("read", `
		local prefs = rune.store.get("prefs")
		assert(prefs and prefs.greet, "prefs missing after restart")
		assert(prefs.greet.text == "Hail")
	`); err != nil {
		t.Fatalf("store did not survive restart: %v", err)
	}
}

// Bookmarks go to worlds.json, extra fields included, and not to store.json.
func TestWorldsSurviveRestartInTheirOwnFile(t *testing.T) {
	dir := t.TempDir()
	s1, _, _ := bootTestSession(t, Config{ConfigDir: dir})
	assertSessionLua(t, s1.engine, `
		assert(rune.world.add("viking", "vikingmud.org:2001", { character = "Ragnar" }))
		assert(rune.world.add("arctic", "mud.arcticmud.org:2700"))
		assert(rune.world.add("gone", "example.com:1"))
		assert(rune.world.remove("gone") == true)
		assert(rune.world.remove("gone") == false)
	`)
	if _, err := os.Stat(filepath.Join(dir, "store.json")); !os.IsNotExist(err) {
		t.Errorf("bookmarks touched store.json (stat err %v)", err)
	}
	s2, _, _ := bootTestSession(t, Config{ConfigDir: dir})
	assertSessionLua(t, s2.engine, `
		local list = rune.world.list()
		assert(#list == 2 and list[1].name == "arctic" and list[2].name == "viking")
		assert(rune.world.get("viking").character == "Ragnar")
		assert(rune.world.get("gone") == nil)
	`)
}

// TestCorruptStoreBackedUpNotDiscarded verifies a corrupt store.json
// is preserved as .bak, reported at boot, and the store stays usable.
func TestCorruptStoreBackedUpNotDiscarded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, _, uiMock := bootTestSession(t, Config{ConfigDir: dir})

	if !contains(uiMock.drainPrinted(), "corrupt") {
		t.Error("corrupt store not reported at boot")
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("corrupt store.json not preserved as .bak: %v", err)
	}
	if !strings.Contains(string(backup), "{not json") {
		t.Errorf("backup content mangled: %q", backup)
	}

	// Store still works after recovery
	if err := s.engine.DoString("write", `assert(rune.store.set("k", "v"))`); err != nil {
		t.Fatalf("store unusable after corrupt-file recovery: %v", err)
	}
}

func TestStoreFailedChangesNeverCommit(t *testing.T) {
	s, _, _ := newTestSession(t)
	path := filepath.Join(s.config.ConfigDir, "store.json")
	assertSessionLua(t, s.engine, `assert(rune.store.set("key","original"))`)
	// Block replacement without relying on permission bits.
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	assertSessionLua(t, s.engine, `
		assert(not rune.store.set("key","changed"))
		assert(rune.store.get("key")=="original")
		assert(not rune.store.delete("key"))
		assert(rune.store.get("key")=="original")
	`)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	assertSessionLua(t, s.engine, `assert(rune.store.set("other",true))`)
	fresh, _, _ := bootTestSession(t, s.config)
	assertSessionLua(t, fresh.engine, `assert(rune.store.get("key")=="original")`)
}

func TestStoreNullRootRecovered(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.json")
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _, _ := bootTestSession(t, Config{ConfigDir: dir})
	if data, err := os.ReadFile(path + ".bak"); err != nil || string(data) != "null" {
		t.Fatalf("backup %q, %v", data, err)
	}
	assertSessionLua(t, s.engine, `assert(rune.store.set("key",1))`)
}

func TestStoreUnavailableRemainsReadOnly(t *testing.T) {
	for _, cause := range []string{"read", "backup"} {
		t.Run(cause, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "store.json")
			blocked := path
			if cause == "backup" {
				if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
				blocked += ".bak"
			}
			if err := os.Mkdir(blocked, 0o700); err != nil {
				t.Fatal(err)
			}
			s, _, _ := bootTestSession(t, Config{ConfigDir: dir})
			if err := os.Remove(blocked); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(`{"existing":1}`), 0o600); err != nil {
				t.Fatal(err)
			}
			reloadNow(s)
			assertSessionLua(t, s.engine, `
				assert(not rune.store.set("other",2))
				assert(not rune.store.delete("existing"))
			`)
			if data, err := os.ReadFile(path); err != nil || string(data) != `{"existing":1}` {
				t.Fatalf("original %q, %v", data, err)
			}
		})
	}
}

// --- Logging ---

// TestLogCapturesSessionToFile drives a logged session end-to-end and
// verifies the file's contents: ANSI-stripped output, the locally echoed
// command, script echoes, no gagged lines or Rune messages, start/stop stamps.
func TestLogCapturesSessionToFile(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	path := filepath.Join(s.config.ConfigDir, "session.log")
	userInput(s, "/log start "+path)
	if path, _ := s.log.Status(); path == "" {
		t.Fatal("log not active after /log start")
	}

	if err := s.engine.DoString("gag",
		`rune.trigger.contains("secret", function() rune.echo("tidied") end, {gag=true})`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Hello \x1b[31mred\x1b[0m world")
	completeLine(s, "a secret line")
	userInput(s, "kill rat")
	userInput(s, "/log status")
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
	if !strings.Contains(content, "tidied\n") {
		t.Errorf("expected the trigger's echo in log, got:\n%s", content)
	}
	if strings.Contains(content, "logging to") {
		t.Errorf("Rune's own message leaked into log:\n%s", content)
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

// --- Profile snapshots ---

// TestProfileCommandsWriteStateDir drives /profile through a session: the
// snapshot lands under <state dir>/profiles and outlives the Lua VM.
func TestProfileCommandsWriteStateDir(t *testing.T) {
	s, _, uiMock := newTestSession(t)

	userInput(s, "/profile on")
	userInput(s, "/profile save before")
	path := filepath.Join(s.config.StateDir, "profiles", "before.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("snapshot file: %v", err)
	}
	var snap map[string]any
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("snapshot is not JSON: %v", err)
	}
	if snap["format"] != float64(1) || snap["rune_version"] == nil || snap["engine"] == nil {
		t.Errorf("snapshot fields: %v", snap)
	}

	userInput(s, "/reload")
	uiMock.drainPrinted()
	userInput(s, "/profile list")
	userInput(s, "/profile delete before")
	printed := strings.Join(uiMock.drainPrinted(), "\n")
	if !strings.Contains(printed, "before") || !strings.Contains(printed, "deleted before") {
		t.Errorf("list after /reload and delete:\n%s", printed)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("delete must remove the file: %v", err)
	}
}
