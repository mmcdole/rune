package storage

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestProfileFilesSaveLoadListDelete(t *testing.T) {
	s := NewProfiles(t.TempDir())
	dir := s.dir

	if names, err := s.List(); err != nil || len(names) != 0 {
		t.Fatalf("no profiles directory must list empty: %v, %v", names, err)
	}
	if _, found, err := s.Load("base"); err != nil || found {
		t.Fatalf("missing snapshot: got %v, want absent", err)
	}

	if err := s.Save("base", `{"format":1}`); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("base", `{"format":1,"lines":2}`); err != nil {
		t.Fatal("replacing a snapshot:", err)
	}
	raw, found, err := s.Load("base")
	if err != nil || !found || !strings.Contains(raw, `"lines":2`) {
		t.Fatalf("load after replace: %q, %v", raw, err)
	}

	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("profiles directory stat: %v, %v", info, err)
		}
		if info, err := os.Stat(filepath.Join(dir, "base.json")); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("snapshot file stat: %v, %v", info, err)
		}
	}

	if err := s.Save("broken", `{"format":`); err == nil {
		t.Error("invalid JSON must be refused")
	}
	if err := s.Save("Base", `{}`); err == nil {
		t.Error("an invalid name must be refused")
	}
	if _, _, err := s.Load("../escape"); err == nil {
		t.Error("load must check the name")
	}

	// Listing: valid <name>.json regular files only, sorted.
	if err := s.Save("alpha", `{}`); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("alpha-beta", `{}`); err != nil {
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
	names, err := s.List()
	if err != nil || !slices.Equal(names, []string{"alpha", "alpha-beta", "base"}) {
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

	if removed, err := s.Delete("base"); err != nil || !removed {
		t.Fatalf("delete: %v, %v", removed, err)
	}
	if removed, err := s.Delete("base"); err != nil || removed {
		t.Fatalf("second delete: %v, %v", removed, err)
	}
	if _, err := s.Delete("All"); err == nil {
		t.Error("delete must check the name")
	}
}

// TestProfileFilesReportFilesystemErrors: a filesystem failure comes back
// as an error, never as "no snapshot" or an empty list.
func TestProfileFilesReportFilesystemErrors(t *testing.T) {
	s := NewProfiles(t.TempDir())

	// save: the state dir is a file, so profiles/ can't be made.
	stateFile := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(stateFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewProfiles(stateFile).Save("base", `{}`); err == nil {
		t.Error("save with an unusable state dir must fail")
	}

	// list: profiles is a file, so it can't be read as a directory. Not on
	// Windows, where opening a file as a directory reports it as missing,
	// which lists empty.
	if err := os.WriteFile(s.dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if names, err := s.List(); err == nil && runtime.GOOS != "windows" {
		t.Errorf("list of an unreadable profiles directory must fail, got %v", names)
	}
	if err := os.Remove(s.dir); err != nil {
		t.Fatal(err)
	}

	// load: <name>.json is a directory, so reading it fails: an error,
	// not a missing snapshot.
	if err := os.MkdirAll(filepath.Join(s.dir, "dir.json", "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.Load("dir"); err == nil || found {
		t.Errorf("load of an unreadable snapshot: found %v, err %v", found, err)
	}

	// delete: <name>.json is a non-empty directory, so it can't be removed.
	if removed, err := s.Delete("dir"); err == nil || removed {
		t.Errorf("delete of an unremovable snapshot: removed %v, err %v", removed, err)
	}
}

func TestCheckProfileName(t *testing.T) {
	ok := []string{"base", "a", "0start", "run-2", "v1.2_x", "con2", "nul_", "comx", strings.Repeat("a", ProfileNameMax)}
	for _, name := range ok {
		if err := CheckProfileName(name); err != nil {
			t.Errorf("%q: unexpected error %v", name, err)
		}
	}
	bad := map[string]string{
		"":                                    "empty",
		strings.Repeat("a", ProfileNameMax+1): "longer than",
		"Base":                                "lowercase",
		".hidden":                             "start with",
		"-x":                                  "start with",
		"_x":                                  "start with",
		"..":                                  "start with",
		"a b":                                 "lowercase",
		"a/b":                                 "lowercase",
		`a\b`:                                 "lowercase",
		"all":                                 `"all"`,
		"12":                                  "number",
		"con":                                 "reserved on Windows",
		"nul.txt":                             "reserved on Windows",
		"com1":                                "reserved on Windows",
		"lpt9.x.y":                            "reserved on Windows",
	}
	for name, want := range bad {
		err := CheckProfileName(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want an error containing %q", name, err, want)
		}
	}
}
