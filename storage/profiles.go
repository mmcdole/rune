package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Profiles stores opaque JSON snapshots. Lua owns the snapshot schema.
type Profiles struct{ dir string }

func NewProfiles(stateDir string) *Profiles {
	return &Profiles{dir: filepath.Join(stateDir, "profiles")}
}

func (s *Profiles) path(name string) (string, error) {
	if err := CheckProfileName(name); err != nil {
		return "", err
	}
	return filepath.Join(s.dir, name+".json"), nil
}

// Save writes rawJSON as the snapshot name, replacing any file of
// that name. The write is atomic (temp file, then rename). Directories it
// creates are 0o700 and the file 0600, the XDG spec's mode for state.
func (s *Profiles) Save(name, rawJSON string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	if !json.Valid([]byte(rawJSON)) {
		return errors.New("snapshot is not valid JSON")
	}
	return WriteJSON(path, []byte(rawJSON), 0o700)
}

// Load distinguishes an absent snapshot from an unreadable one.
func (s *Profiles) Load(name string) (string, bool, error) {
	path, err := s.path(name)
	if err != nil {
		return "", false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// List returns the snapshot names on disk, sorted: every regular
// <name>.json whose name passes CheckProfileName. Other files are ignored.
// No profiles directory is an empty list.
func (s *Profiles) List() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || CheckProfileName(name) != nil {
			continue
		}
		names = append(names, name)
	}
	// Removing .json changes prefix ordering (alpha vs alpha-beta).
	slices.Sort(names)
	return names, nil
}

// Delete removes the snapshot file. It reports whether one existed.
func (s *Profiles) Delete(name string) (bool, error) {
	path, err := s.path(name)
	if err != nil {
		return false, err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ProfileNameMax is the longest profile snapshot name accepted.
const ProfileNameMax = 64

// Lowercase only, so names never collide on case-insensitive filesystems,
// and an alphanumeric start, so a name is never ".", ".." or a dotfile.
var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

var profileAllDigits = regexp.MustCompile(`^[0-9]+$`)

// Device names Windows reserves, with or without an extension.
var windowsReservedProfileNames = map[string]bool{
	"con": true, "nul": true, "prn": true, "aux": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// CheckProfileName returns nil for a profile snapshot name that is safe as
// a file name on every platform and unambiguous in /profile's arguments:
// "all" and all-digit names are refused because /profile compare reads
// those as its row limit.
func CheckProfileName(name string) error {
	switch {
	case name == "":
		return errors.New("snapshot name is empty")
	case len(name) > ProfileNameMax:
		return fmt.Errorf("snapshot name is longer than %d characters", ProfileNameMax)
	case !profileNamePattern.MatchString(name):
		return errors.New("snapshot name must be lowercase letters, digits, _ . - and start with a letter or digit")
	case name == "all" || profileAllDigits.MatchString(name):
		return errors.New(`snapshot name must not be a number or "all"`)
	}
	if base, _, _ := strings.Cut(name, "."); windowsReservedProfileNames[base] {
		return fmt.Errorf("snapshot name %q is reserved on Windows", name)
	}
	return nil
}
