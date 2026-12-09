package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeSpoolDir(t *testing.T, root, name string, files ...string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func age(t *testing.T, dir string, when time.Time) {
	t.Helper()
	filepath.WalkDir(dir, func(path string, _ os.DirEntry, _ error) error {
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		return nil
	})
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestPruneKeepsOpenPreviewAndRemovesOrphans(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	now := time.Now()

	store, err := openSpool(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	age(t, store.dir, now.Add(-48*time.Hour))

	orphan := makeSpoolDir(t, root, "relay-preview-orphan", spoolLock, "preview.sqlite")
	recentLegacy := makeSpoolDir(t, root, "relay-preview-recent", "preview.sqlite")
	oldLegacy := makeSpoolDir(t, root, "relay-preview-old", "preview.sqlite")
	age(t, oldLegacy, now.Add(-2*unlockedSpoolAge))
	unrelated := makeSpoolDir(t, root, "something-else", "preview.sqlite")
	age(t, unrelated, now.Add(-48*time.Hour))

	if err := pruneSpools(root, now); err != nil {
		t.Fatal(err)
	}

	if spoolLocking {
		if !exists(store.dir) {
			t.Error("an open preview was removed")
		}
		if exists(orphan) {
			t.Error("a preview folder whose lock is free was kept")
		}
	}
	if !exists(recentLegacy) {
		t.Error("a recently used preview folder without a lock was removed")
	}
	if exists(oldLegacy) {
		t.Error("an idle preview folder without a lock was kept")
	}
	if !exists(unrelated) {
		t.Error("a folder that does not belong to Relay was removed")
	}
}

func TestClosedPreviewRemovesItsFolder(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	store, err := openSpool(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	store.close()
	if exists(store.dir) {
		t.Error("closing a preview kept its folder")
	}
}
