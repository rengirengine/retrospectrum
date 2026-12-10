//go:build unix

package rrd

import (
	"errors"
	"os"
	"syscall"
)

// lockFile acquires an advisory flock on file. The lock is exclusive for
// writers and shared for readers. flock locks are effective between
// processes on Linux, macOS and the BSDs.
func lockFile(file *os.File, exclusive bool) error {
	operation := syscall.LOCK_SH
	if exclusive {
		operation = syscall.LOCK_EX
	}
	for {
		err := syscall.Flock(int(file.Fd()), operation)
		// flock is called again if a signal interrupts the wait for the
		// lock.
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// unlockFile releases the lock. Errors are ignored, because closing the file
// also releases the lock.
func unlockFile(file *os.File) {
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}
