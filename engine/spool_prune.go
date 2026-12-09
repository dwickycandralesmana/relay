package engine

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

const (
	spoolPattern = "relay-preview-*"
	spoolLock    = "owner.lock"
	// Folders written by builds without an owner lock are removed only after they have been idle
	// longer than the in-memory preview expiry.
	unlockedSpoolAge = time.Hour
)

var errSpoolInUse = errors.New("The preview folder is in use.")

// claimSpool locks a new preview folder for the current process. The lock file is renamed into
// place only after it is locked, so another process never sees an unlocked owner file.
func claimSpool(dir string) (*os.File, error) {
	if !spoolLocking {
		return nil, nil
	}
	pending := filepath.Join(dir, spoolLock+".pending")
	file, err := lockFile(pending, true)
	if err != nil {
		return nil, err
	}
	if err := os.Rename(pending, filepath.Join(dir, spoolLock)); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// PruneOrphanedPreviews removes preview folders left by Relay processes that stopped without
// closing their previews. Folders locked by a running process are kept.
func PruneOrphanedPreviews(_ context.Context) error {
	return pruneSpools(os.TempDir(), time.Now())
}

func pruneSpools(root string, now time.Time) error {
	dirs, err := filepath.Glob(filepath.Join(root, spoolPattern))
	if err != nil {
		return err
	}
	removed := 0
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		ok, err := removeSpoolIfOrphaned(dir, now)
		if err != nil {
			slog.Warn("Could not remove a Relay preview folder", "path", dir, "error", err)
		}
		if ok {
			removed++
		}
	}
	if removed > 0 {
		slog.Info("Removed Relay preview folders left by stopped processes", "count", removed)
	}
	return nil
}

func removeSpoolIfOrphaned(dir string, now time.Time) (bool, error) {
	file, err := lockFile(filepath.Join(dir, spoolLock), false)
	switch {
	case err == nil:
		defer file.Close()
		return true, os.RemoveAll(dir)
	case errors.Is(err, errSpoolInUse):
		return false, nil
	case errors.Is(err, fs.ErrNotExist):
		if now.Sub(lastModified(dir)) < unlockedSpoolAge {
			return false, nil
		}
		return true, os.RemoveAll(dir)
	default:
		return false, err
	}
}

func lastModified(dir string) time.Time {
	var latest time.Time
	filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := entry.Info(); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		return nil
	})
	return latest
}
