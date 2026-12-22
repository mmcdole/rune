//go:build unix

package storage

import (
	"errors"
	"os"
	"syscall"
)

// lockExclusive waits for the lock. Closing f releases it, as does process exit.
func lockExclusive(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
