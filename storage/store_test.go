package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A save whose final rename fails must not leave its temporary file behind:
// every later failed save would add another.
func TestFailedStoreSaveRemovesTempFile(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A non-empty directory at the store path makes the rename fail.
	if err := os.MkdirAll(filepath.Join(s.path, "occupied"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("k", `"v"`); err == nil {
		t.Fatal("save onto a directory succeeded")
	}
	entries, err := os.ReadDir(filepath.Dir(s.path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("failed save left %s behind", e.Name())
		}
	}
}

func openTestStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func assertStored(t *testing.T, s *Store, key, want string) {
	t.Helper()
	if got, ok := s.Get(key); got != want || ok != (want != "") {
		t.Errorf("%s = %q, %v; want %q", key, got, ok, want)
	}
}

// Two clients share a config directory. Each must keep what the other saved
// after it opened the store.
func TestStoreKeepsOtherClientsEdits(t *testing.T) {
	dir := t.TempDir()
	a, b := openTestStore(t, dir), openTestStore(t, dir)
	for _, err := range []error{
		a.Set("from_a", "1"),
		b.Set("from_b", "2"),
		a.Set("shared", "3"),
		b.Set("shared", "4"),
		b.Delete("from_a"),
		a.Set("last", "5"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []*Store{a, openTestStore(t, dir)} {
		assertStored(t, s, "from_a", "")
		assertStored(t, s, "from_b", "2")
		assertStored(t, s, "shared", "4")
		assertStored(t, s, "last", "5")
	}
}

// Separate stores open the lock file separately, so they exclude each other as
// separate processes do.
func TestStoreConcurrentEdits(t *testing.T) {
	dir := t.TempDir()
	const clients, edits = 8, 20
	var wg sync.WaitGroup
	for c := range clients {
		wg.Go(func() {
			s, err := OpenStore(dir)
			if err != nil {
				t.Error(err)
				return
			}
			for i := range edits {
				if err := s.Set(fmt.Sprintf("%d-%d", c, i), "true"); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if got := len(openTestStore(t, dir).values); got != clients*edits {
		t.Fatalf("%d of %d edits survived", got, clients*edits)
	}
}

// A hand edit that breaks the file mid-session must not be overwritten.
func TestStoreRefusesToReplaceFileBrokenSinceBoot(t *testing.T) {
	s := openTestStore(t, t.TempDir())
	if err := s.Set("k", "1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path, []byte(`{"k": 2,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("other", "3"); err == nil {
		t.Fatal("saved over a broken file")
	}
	if data, err := os.ReadFile(s.path); err != nil || string(data) != `{"k": 2,` {
		t.Fatalf("file = %q, %v", data, err)
	}
	assertStored(t, s, "k", "1")
	assertStored(t, s, "other", "")
}
