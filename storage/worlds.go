package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
)

// legacyWorldsKey held every bookmark in store.json before worlds.json existed.
const legacyWorldsKey = "worlds"

// OpenWorlds opens the world bookmarks, <configDir>/worlds.json, keyed by name.
// The first time, it moves them out of store. After that the old key belongs to
// scripts and is left alone. Like OpenStore, it always returns a usable reader.
func OpenWorlds(configDir string, store *Store) (*Store, error) {
	path := filepath.Join(configDir, "worlds.json")
	_, err := os.Stat(path)
	firstTime := errors.Is(err, os.ErrNotExist)
	worlds, err := openStore(path)
	if err != nil || !firstTime {
		return worlds, err
	}

	var legacy map[string]json.RawMessage
	if raw, ok := store.Get(legacyWorldsKey); !ok || json.Unmarshal([]byte(raw), &legacy) != nil || len(legacy) == 0 {
		return worlds, nil
	}
	// Save the new file before dropping the old key, so a failure between the
	// two loses nothing.
	err = worlds.edit(func(values map[string]json.RawMessage) bool {
		// Another client may have moved them since the check above.
		if len(values) > 0 {
			return false
		}
		maps.Copy(values, legacy)
		return true
	})
	if err != nil {
		worlds.values = legacy
		return worlds, fmt.Errorf("moving worlds to %s: %w (still in store.json)", path, err)
	}
	if err := store.Delete(legacyWorldsKey); err != nil {
		return worlds, fmt.Errorf("removing worlds from store.json after moving them to %s: %w", path, err)
	}
	return worlds, nil
}
