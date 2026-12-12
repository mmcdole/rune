package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProfileCommandsWriteStateDir drives /profile through a session: the
// snapshot lands under <state dir>/profiles and outlives the Lua VM.
func TestProfileCommandsWriteStateDir(t *testing.T) {
	s, _, uiMock := newTestSession(t)

	userInput(s, "/profile on")
	userInput(s, "/profile save before")
	path := filepath.Join(s.config.StateDir, "profiles", "before.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("snapshot file: %v", err)
	}
	var snap map[string]any
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("snapshot is not JSON: %v", err)
	}
	if snap["format"] != float64(1) || snap["rune_version"] == nil || snap["engine"] == nil {
		t.Errorf("snapshot fields: %v", snap)
	}

	userInput(s, "/reload")
	uiMock.drainPrinted()
	userInput(s, "/profile list")
	userInput(s, "/profile delete before")
	printed := strings.Join(uiMock.drainPrinted(), "\n")
	if !strings.Contains(printed, "before") || !strings.Contains(printed, "deleted before") {
		t.Errorf("list after /reload and delete:\n%s", printed)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("delete must remove the file: %v", err)
	}
}
