package storage

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mmcdole/rune/paths"
)

// Log owns the open transcript across Lua reloads.
type Log struct {
	dir  string
	file *os.File
	raw  bool
}

func NewLog(stateDir string) *Log { return &Log{dir: filepath.Join(stateDir, "logs")} }

// Start opens path in append mode, creating parent directories. An
// already-open log is closed and replaced. A relative path is taken under
// <state dir>/logs wherever Rune was started; absolute and ~ paths are used
// as given. Directories it creates are 0700 and a new log file 0600 (the
// XDG spec's mode for state directories): logs hold tells and chats.
// Existing directories and files keep their modes.
func (s *Log) Start(path string, raw bool) (string, error) {
	abs, err := paths.ResolveUnder(s.dir, path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if s.file != nil {
		s.file.Close()
	}
	s.file = f
	s.raw = raw
	return abs, nil
}

func (s *Log) Stop() bool {
	if s.file == nil {
		return false
	}
	s.file.Close()
	s.file = nil
	s.raw = false
	return true
}

// WriteLine reports whether the line was written. A failed write closes
// the log so subsequent writes stay quiet.
func (s *Log) WriteLine(line string) (bool, error) {
	if s.file == nil {
		return false, nil
	}
	if _, err := s.file.WriteString(line + "\n"); err != nil {
		path := s.file.Name()
		s.Stop()
		return false, fmt.Errorf("write to %s failed (%w) - logging stopped", path, err)
	}
	return true, nil
}

// Status returns the open file's path and mode, or an empty path if closed.
func (s *Log) Status() (path string, raw bool) {
	if s.file == nil {
		return "", false
	}
	return s.file.Name(), s.raw
}
