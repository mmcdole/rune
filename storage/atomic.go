// Package storage owns Rune's durable values, profile snapshots and session logs.
// The session goroutine owns each instance.
package storage

import (
	"os"
	"path/filepath"
)

// WriteJSON replaces path with already encoded JSON and a trailing newline.
// A sibling temporary file keeps the previous contents intact on failure.
func WriteJSON(path string, data []byte, dirMode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	// Keep state files private and readable by their owner even under a restrictive umask.
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
