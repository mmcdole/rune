package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Store is a JSON object on disk, shared by every client using the same config
// directory. Reads come from memory. Each edit locks the file, re-reads it and
// changes one key, so clients never erase each other's keys; the last write to
// a key wins.
type Store struct {
	path     string
	values   map[string]json.RawMessage // contents as of the last read or edit
	disabled error
}

// OpenStore opens the values scripts save, <configDir>/store.json.
func OpenStore(configDir string) (*Store, error) {
	return openStore(filepath.Join(configDir, "store.json"))
}

// openStore always returns a usable reader. Report the diagnostic once at boot.
// A corrupt store can be replaced only after its original bytes are backed up.
func openStore(path string) (*Store, error) {
	s := &Store{path: path, values: make(map[string]json.RawMessage)}
	// A config directory that is missing or read-only can still be read.
	if unlock, err := s.lock(); err == nil {
		defer unlock()
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		s.disabled = fmt.Errorf("reading %s: %w (saving to it is disabled this session)", s.path, err)
		return s, s.disabled
	}
	values, err := decodeStore(data)
	if err == nil {
		s.values = values
		return s, nil
	}
	backup := s.path + ".bak"
	if renameErr := os.Rename(s.path, backup); renameErr != nil {
		s.disabled = fmt.Errorf("%s is corrupt (%v), backup failed: %w (saving to it is disabled this session)", s.path, err, renameErr)
		return s, s.disabled
	}
	return s, fmt.Errorf("%s is corrupt (%v); preserved as %s, starting empty", s.path, err, backup)
}

func (s *Store) Get(key string) (string, bool) {
	raw, ok := s.values[key]
	return string(raw), ok
}

// Keys returns the stored keys, sorted.
func (s *Store) Keys() []string {
	return slices.Sorted(maps.Keys(s.values))
}

func (s *Store) Set(key, rawJSON string) error {
	return s.edit(func(values map[string]json.RawMessage) bool {
		values[key] = json.RawMessage(rawJSON)
		return true
	})
}

func (s *Store) Delete(key string) error {
	return s.edit(func(values map[string]json.RawMessage) bool {
		_, ok := values[key]
		delete(values, key)
		return ok
	})
}

// edit applies change to the current file contents and saves them if it reports
// a difference. Memory is updated only once the file is.
func (s *Store) edit(change func(map[string]json.RawMessage) bool) error {
	if s.disabled != nil {
		return s.disabled
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()

	values, err := s.read()
	if err != nil {
		return err
	}
	if change(values) {
		data, err := json.MarshalIndent(values, "", "  ")
		if err != nil {
			return err
		}
		if err := WriteJSON(s.path, data, 0o755); err != nil {
			return err
		}
	}
	s.values = values
	return nil
}

// read returns the file's contents for editing. If the file has been removed it
// returns what this client last saw. A file broken by hand since boot is an
// error, so the next save cannot overwrite it.
func (s *Store) read() (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return maps.Clone(s.values), nil
	}
	if err != nil {
		return nil, err
	}
	values, err := decodeStore(data)
	if err != nil {
		return nil, fmt.Errorf("%s is corrupt (%w); not saved", s.path, err)
	}
	return values, nil
}

// lock excludes other clients until unlock is called. The lock needs its own
// file because each save replaces the store file.
func (s *Store) lock() (unlock func(), err error) {
	path := filepath.Join(filepath.Dir(s.path), "."+filepath.Base(s.path)+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockExclusive(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return func() { f.Close() }, nil
}

func decodeStore(data []byte) (map[string]json.RawMessage, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, errors.New("expected a JSON object, got null")
	}
	return values, nil
}
