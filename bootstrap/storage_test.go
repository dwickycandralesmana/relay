//go:build unix

package bootstrap

import (
	"os"
	"path/filepath"
	"testing"
)

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestRestrictSQLiteFilesCreatesPrivateDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.sqlite")
	if err := restrictSQLiteFiles(path); err != nil {
		t.Fatal(err)
	}
	if got := mode(t, path); got != privateFile {
		t.Errorf("new database mode = %v, want %v", got, privateFile)
	}
}

func TestRestrictSQLiteFilesTightensExistingFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.sqlite")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.WriteFile(path+suffix, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path+suffix, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := restrictSQLiteFiles(path); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if got := mode(t, path+suffix); got != privateFile {
			t.Errorf("%s mode = %v, want %v", filepath.Base(path+suffix), got, privateFile)
		}
	}
}

func TestSQLitePath(t *testing.T) {
	cases := map[string]string{
		"sqlite:database/relay.sqlite":         "/app/database/relay.sqlite",
		"sqlite:///data/relay.sqlite?mode=rwc": "/data/relay.sqlite",
		"sqlite::memory:":                      "",
		"mysql://root@127.0.0.1/relay":         "",
	}
	for url, want := range cases {
		if got := sqlitePath(url, "/app"); got != want {
			t.Errorf("sqlitePath(%q) = %q, want %q", url, got, want)
		}
	}
}
