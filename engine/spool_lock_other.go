//go:build !unix

package engine

import (
	"io/fs"
	"os"
)

// Without advisory locks, Relay cannot tell whether another process still uses a preview folder.
// Cleanup then treats every folder as unlocked and removes it only after it has been idle.
const spoolLocking = false

func lockFile(path string, create bool) (*os.File, error) {
	return nil, fs.ErrNotExist
}
