package storage

import (
	"os"
	"path/filepath"
	"strings"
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
