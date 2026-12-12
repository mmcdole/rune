package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStoreSurvivesRestart writes through rune.store in one session
// and reads it back in a fresh session sharing the config dir - the
// disk round trip that rune.session state deliberately lacks.
func TestStoreSurvivesRestart(t *testing.T) {
	dir := t.TempDir()

	s1, _, _ := bootTestSession(t, Config{ConfigDir: dir})
	if err := s1.engine.DoString("write",
		`assert(rune.store.set("worlds", { arctic = { address = "mud.arcticmud.org:2700" } }))`); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(dir, "store.json")); err != nil {
		t.Fatalf("store.json not written: %v", err)
	}

	s2, _, _ := bootTestSession(t, Config{ConfigDir: dir})
	if err := s2.engine.DoString("read", `
		local worlds = rune.store.get("worlds")
		assert(worlds and worlds.arctic, "worlds table missing after restart")
		assert(worlds.arctic.address == "mud.arcticmud.org:2700")
	`); err != nil {
		t.Fatalf("store did not survive restart: %v", err)
	}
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
