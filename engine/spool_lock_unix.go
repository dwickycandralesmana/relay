//go:build unix

package engine

import (
	"errors"
	"os"
	"syscall"
)

const spoolLocking = true

// lockFile holds an exclusive advisory lock that the operating system releases when the process exits.
func lockFile(path string, create bool) (*os.File, error) {
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errSpoolInUse
		}
		return nil, err
	}
	return file, nil
}
