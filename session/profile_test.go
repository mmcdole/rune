package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestProfileFilesSaveLoadListDelete(t *testing.T) {
	s, _, _ := newTestSession(t)
	dir := s.profileDir()

	if names, err := s.profileList(); err != nil || len(names) != 0 {
		t.Fatalf("no profiles directory must list empty: %v, %v", names, err)
	}
	if _, err := s.profileLoad("base"); !errors.Is(err, errNoProfile) {
		t.Fatalf("missing snapshot: got %v, want errNoProfile", err)
	}

	if err := s.profileSave("base", `{"format":1}`); err != nil {
		t.Fatal(err)
	}
	if err := s.profileSave("base", `{"format":1,"lines":2}`); err != nil {
		t.Fatal("replacing a snapshot:", err)
	}
	raw, err := s.profileLoad("base")
	if err != nil || !strings.Contains(raw, `"lines":2`) {
		t.Fatalf("load after replace: %q, %v", raw, err)
	}

	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("profiles directory mode: %v, %v", info.Mode().Perm(), err)
		}
		if info, err := os.Stat(filepath.Join(dir, "base.json")); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("snapshot file mode: %v, %v", info.Mode().Perm(), err)
		}
	}

	if err := s.profileSave("broken", `{"format":`); err == nil {
		t.Error("invalid JSON must be refused")
	}
	if err := s.profileSave("Base", `{}`); err == nil {
		t.Error("an invalid name must be refused")
	}
	if _, err := s.profileLoad("../escape"); err == nil {
		t.Error("load must check the name")
	}

	// Listing: valid <name>.json regular files only, sorted.
	if err := s.profileSave("alpha", `{}`); err != nil {
		t.Fatal(err)
	}
	for _, junk := range []string{"notes.txt", "Upper.json", ".hidden.json", "all.json"} {
		if err := os.WriteFile(filepath.Join(dir, junk), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	names, err := s.profileList()
	if err != nil || !slices.Equal(names, []string{"alpha", "base"}) {
		t.Fatalf("list: %v, %v", names, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temporary file left behind: %s", e.Name())
		}
	}

	if removed, err := s.profileDelete("base"); err != nil || !removed {
		t.Fatalf("delete: %v, %v", removed, err)
	}
	if removed, err := s.profileDelete("base"); err != nil || removed {
		t.Fatalf("second delete: %v, %v", removed, err)
	}
	if _, err := s.profileDelete("All"); err == nil {
		t.Error("delete must check the name")
	}
}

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

// TestProfileFilesReportFilesystemErrors: a filesystem failure comes back
// as an error, never as "no snapshot" or an empty list.
func TestProfileFilesReportFilesystemErrors(t *testing.T) {
	s, _, _ := newTestSession(t)
	host := luaHost{s}

	// save: the state dir is a file, so profiles/ can't be made.
	stateFile := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(stateFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := s.config.StateDir
	s.config.StateDir = stateFile
	if err := s.profileSave("base", `{}`); err == nil {
		t.Error("save with an unusable state dir must fail")
	}
	s.config.StateDir = stateDir

	// list: profiles is a file, so it can't be read as a directory. Not on
	// Windows, where opening a file as a directory reports it as missing,
	// which lists empty.
	if err := os.WriteFile(s.profileDir(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if names, err := s.profileList(); err == nil && runtime.GOOS != "windows" {
		t.Errorf("list of an unreadable profiles directory must fail, got %v", names)
	}
	if err := os.Remove(s.profileDir()); err != nil {
		t.Fatal(err)
	}

	// load: <name>.json is a directory, so reading it fails: an error,
	// not a missing snapshot, at the host boundary too.
	if err := os.MkdirAll(filepath.Join(s.profileDir(), "dir.json", "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.profileLoad("dir"); err == nil || errors.Is(err, errNoProfile) {
		t.Errorf("load of an unreadable snapshot: got %v, want a read error", err)
	}
	if _, found, err := host.ProfileLoad("dir"); err == nil || found {
		t.Errorf("host load of an unreadable snapshot: found %v, err %v", found, err)
	}

	// delete: <name>.json is a non-empty directory, so it can't be removed.
	if removed, err := s.profileDelete("dir"); err == nil || removed {
		t.Errorf("delete of an unremovable snapshot: removed %v, err %v", removed, err)
	}
}
