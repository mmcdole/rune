package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
)

// Store holds the last committed contents of store.json.
type Store struct {
	path     string
	values   map[string]json.RawMessage
	disabled error
}

// OpenStore always returns a usable reader. Report the diagnostic once at boot.
// A corrupt store can be replaced only after its original bytes are backed up.
func OpenStore(configDir string) (*Store, error) {
	s := &Store{path: filepath.Join(configDir, "store.json"), values: make(map[string]json.RawMessage)}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		s.disabled = fmt.Errorf("reading %s: %w (durable store disabled this session)", s.path, err)
		return s, s.disabled
	}
	var values map[string]json.RawMessage
	err = json.Unmarshal(data, &values)
	if err == nil && values != nil {
		s.values = values
		return s, nil
	}
	if err == nil {
		err = errors.New("expected a JSON object, got null")
	}
	backup := s.path + ".bak"
	if renameErr := os.Rename(s.path, backup); renameErr != nil {
		s.disabled = fmt.Errorf("%s is corrupt (%v), backup failed: %w (durable store disabled this session)", s.path, err, renameErr)
		return s, s.disabled
	}
	return s, fmt.Errorf("%s is corrupt (%v); preserved as %s, starting empty", s.path, err, backup)
}

func (s *Store) Get(key string) (string, bool) {
	raw, ok := s.values[key]
	return string(raw), ok
}

func (s *Store) Set(key, rawJSON string) error {
	if s.disabled != nil {
		return s.disabled
	}
	next := maps.Clone(s.values)
	next[key] = json.RawMessage(rawJSON)
	return s.commit(next)
}

func (s *Store) Delete(key string) error {
	if s.disabled != nil {
		return s.disabled
	}
	if _, ok := s.values[key]; !ok {
		return nil
	}
	next := maps.Clone(s.values)
	delete(next, key)
	return s.commit(next)
}

// Raw messages are immutable. Publish the new map only after the rename.
func (s *Store) commit(next map[string]json.RawMessage) error {
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := WriteJSON(s.path, data, 0o755); err != nil {
		return err
	}
	s.values = next
	return nil
}
