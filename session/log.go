package session

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mmcdole/rune/paths"
	"github.com/mmcdole/rune/text"
)

// Session logging. The file handle is Go-owned so an active log survives
// /reload; Run's defer closes it on exit. All methods run on the session
// goroutine (called from Lua), so no locking is needed.

// logStart opens path in append mode, creating parent directories. An
// already-open log is closed and replaced. A relative path is taken under
// <state dir>/logs wherever Rune was started; absolute and ~ paths are used
// as given. Directories it creates are 0700 and a new log file 0600 (the
// XDG spec's mode for state directories): logs hold tells and chats.
// Existing directories and files keep their modes.
func (s *Session) logStart(path string) (string, error) {
	abs, err := paths.ResolveUnder(filepath.Join(s.config.StateDir, "logs"), path)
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
	if s.logFile != nil {
		s.logFile.Close()
	}
	s.logFile = f
	s.logPath = abs
	return abs, nil
}

func (s *Session) logStop() bool {
	if s.logFile == nil {
		return false
	}
	s.logFile.Close()
	s.logFile = nil
	s.logPath = ""
	return true
}

// logWrite appends one line to the active log. A write failure (disk full,
// file deleted) closes the log and reports once, rather than erroring on every
// subsequent line.
func (s *Session) logWrite(line string) {
	if s.logFile == nil {
		return
	}
	if _, err := s.logFile.WriteString(line + "\n"); err != nil {
		path := s.logPath
		s.logStop()
		s.printLocal(text.Red(fmt.Sprintf("[Log] write to %s failed (%v) - logging stopped", path, err)))
	}
}

func (s *Session) logStatus() (string, bool) {
	return s.logPath, s.logFile != nil
}
