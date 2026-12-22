package storage

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockExclusive waits for the lock. Closing f releases it, as does process exit.
func lockExclusive(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}
