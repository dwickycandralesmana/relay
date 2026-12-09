package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func reserveForTest(t *testing.T, path string) {
	t.Helper()
	reservedFiles.Lock()
	previous := reservedFiles.paths
	reservedFiles.paths = nil
	reservedFiles.Unlock()
	ReserveDatabaseFile(path)
	t.Cleanup(func() {
		reservedFiles.Lock()
		reservedFiles.paths = previous
		reservedFiles.Unlock()
	})
}

func TestCheckSQLitePathRejectsRelayDatabase(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "relay.sqlite")
	other := filepath.Join(dir, "other.sqlite")
	for _, path := range []string{app, app + "-wal", other} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link.sqlite")
	if err := os.Symlink(app, link); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(dir, "hard.sqlite")
	if err := os.Link(app, hard); err != nil {
		t.Fatal(err)
	}
	reserveForTest(t, app)

	for _, path := range []string{app, filepath.Join(dir, ".", "relay.sqlite"), link, hard, app + "-wal"} {
		if err := CheckSQLitePath(path); !errors.Is(err, errReservedDatabase) {
			t.Errorf("CheckSQLitePath(%q) = %v, want the reserved database error", path, err)
		}
	}
	if err := CheckSQLitePath(other); err != nil {
		t.Errorf("CheckSQLitePath(other) = %v, want nil", err)
	}
}

func TestOpenDBRejectsRelayDatabase(t *testing.T) {
	app := filepath.Join(t.TempDir(), "relay.sqlite")
	if err := os.WriteFile(app, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	reserveForTest(t, app)
	endpoint := Endpoint{Connection: Connection{Driver: "sqlite", Path: app}}
	if _, err := openDB(context.Background(), endpoint, true); !errors.Is(err, errReservedDatabase) {
		t.Errorf("openDB = %v, want the reserved database error", err)
	}
}
