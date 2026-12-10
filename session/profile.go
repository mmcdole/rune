package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mmcdole/rune/paths"
)

// Profile snapshots: one JSON file per snapshot under <state dir>/profiles,
// named <name>.json. Go owns the files (names, atomic writes, listing);
// what a snapshot holds and how it is checked on load is Lua policy
// (lua/core/profile.lua). All methods run on the session goroutine.

// errNoProfile reports a snapshot name with no file.
var errNoProfile = errors.New("no saved snapshot")

func (s *Session) profileDir() string {
	return filepath.Join(s.config.StateDir, "profiles")
}

func (s *Session) profilePath(name string) (string, error) {
	if err := paths.CheckProfileName(name); err != nil {
		return "", err
	}
	return filepath.Join(s.profileDir(), name+".json"), nil
}

// profileSave writes rawJSON as the snapshot name, replacing any file of
// that name. The write is atomic (temp file, then rename). Directories it
// creates are 0700 and the file 0600, the XDG spec's mode for state.
func (s *Session) profileSave(name, rawJSON string) error {
	path, err := s.profilePath(name)
	if err != nil {
		return err
	}
	if !json.Valid([]byte(rawJSON)) {
		return errors.New("snapshot is not valid JSON")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".profile-*.tmp")
	if err != nil {
		return err
	}
	// Once renamed, the temporary name is gone and Remove is a no-op;
	// on any failure it removes the partial file.
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(rawJSON + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// profileLoad returns the snapshot file's contents, or errNoProfile when
// there is none.
func (s *Session) profileLoad(name string) (string, error) {
	path, err := s.profilePath(name)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", errNoProfile
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// profileList returns the snapshot names on disk, sorted: every regular
// <name>.json whose name passes paths.CheckProfileName. Other files are ignored.
// No profiles directory is an empty list.
func (s *Session) profileList() ([]string, error) {
	entries, err := os.ReadDir(s.profileDir())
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
		if !ok || paths.CheckProfileName(name) != nil {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// profileDelete removes the snapshot file. It reports whether one existed.
func (s *Session) profileDelete(name string) (bool, error) {
	path, err := s.profilePath(name)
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
