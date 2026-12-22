package storage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const testWorlds = `{"arctic":{"address":"a:1","character":"Ragnar"},"viking":{"address":"v:2"}}`

func openTestWorlds(t *testing.T, dir string) (worlds, store *Store) {
	t.Helper()
	store = openTestStore(t, dir)
	worlds, err := OpenWorlds(dir, store)
	if err != nil {
		t.Fatal(err)
	}
	return worlds, store
}

func TestWorldsMoveOutOfStoreOnce(t *testing.T) {
	dir := t.TempDir()
	old := openTestStore(t, dir)
	for key, raw := range map[string]string{"worlds": testWorlds, "kills": "7"} {
		if err := old.Set(key, raw); err != nil {
			t.Fatal(err)
		}
	}

	openTestWorlds(t, dir)
	worlds, store := openTestWorlds(t, dir) // from disk, after the move
	if got := worlds.Keys(); !slices.Equal(got, []string{"arctic", "viking"}) {
		t.Fatalf("worlds = %v", got)
	}
	assertStored(t, store, "worlds", "")
	assertStored(t, store, "kills", "7")

	// From here on the key is an ordinary one that scripts may use.
	if err := store.Set("worlds", `{"mine":1}`); err != nil {
		t.Fatal(err)
	}
	worlds, store = openTestWorlds(t, dir)
	assertStored(t, worlds, "mine", "")
	if _, ok := store.Get("worlds"); !ok {
		t.Error("a script's own key was removed")
	}
}

// Two clients that both start before the move must not undo each other's edits.
func TestWorldsMoveKeepsOtherClientsEdits(t *testing.T) {
	dir := t.TempDir()
	if err := openTestStore(t, dir).Set("worlds", testWorlds); err != nil {
		t.Fatal(err)
	}
	stale := openTestStore(t, dir)
	first, _ := openTestWorlds(t, dir)
	if err := first.Delete("viking"); err != nil {
		t.Fatal(err)
	}
	second, err := OpenWorlds(dir, stale)
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Keys(); !slices.Equal(got, []string{"arctic"}) {
		t.Fatalf("worlds = %v", got)
	}
}

func TestWorldsFailedMoveKeepsThemUsable(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir)
	if err := store.Set("worlds", testWorlds); err != nil {
		t.Fatal(err)
	}
	// A directory in place of the lock file makes the save fail.
	if err := os.Mkdir(filepath.Join(dir, ".worlds.json.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	worlds, err := OpenWorlds(dir, store)
	if err == nil {
		t.Fatal("failed move not reported")
	}
	if got := worlds.Keys(); !slices.Equal(got, []string{"arctic", "viking"}) {
		t.Errorf("worlds = %v", got)
	}
	if _, ok := openTestStore(t, dir).Get("worlds"); !ok {
		t.Error("worlds removed from store.json though the move failed")
	}
}
