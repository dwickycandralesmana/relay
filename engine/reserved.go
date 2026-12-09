package engine

import (
	"errors"
	"os"
	"sync"
)

// reservedFiles lists Relay's own SQLite files. Connection profiles cannot open them, so a
// comparison, sync, or transfer never reads or replaces Relay's profiles, presets, or history.
var reservedFiles struct {
	sync.RWMutex
	paths []string
}

var errReservedDatabase = errors.New("This file is Relay's own database. Choose a different SQLite database file.")

// ReserveDatabaseFile prevents connection profiles from using the SQLite file at path or one of
// its -wal, -shm, or -journal files.
func ReserveDatabaseFile(path string) {
	reservedFiles.Lock()
	defer reservedFiles.Unlock()
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		reservedFiles.paths = append(reservedFiles.paths, path+suffix)
	}
}

// CheckSQLitePath reports whether path refers to a reserved file. The comparison uses file
// identity, so symbolic links, hard links, and different spellings of the path are detected.
func CheckSQLitePath(path string) error {
	target, err := os.Stat(path)
	if err != nil {
		return nil
	}
	reservedFiles.RLock()
	defer reservedFiles.RUnlock()
	for _, reserved := range reservedFiles.paths {
		if info, err := os.Stat(reserved); err == nil && os.SameFile(info, target) {
			return errReservedDatabase
		}
	}
	return nil
}
