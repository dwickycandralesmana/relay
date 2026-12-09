package bootstrap

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"go.laravel.com/config"

	"relay/engine"
)

// privateFile limits the app database to the current user. SQLite creates its -wal and -shm
// files with the permissions of the database file, so they follow this mode.
const privateFile fs.FileMode = 0o600

// secureAppDatabase runs before Laravel opens the database: it reserves the file so connection
// profiles cannot use it, creates a missing file as private, and restricts an existing one and
// its sidecar files.
func secureAppDatabase(cfg *config.Config, _ *config.Env) {
	path := sqlitePath(cfg.Database.URL, cfg.App.BasePath)
	if path == "" {
		return
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	engine.ReserveDatabaseFile(path)
	if err := restrictSQLiteFiles(path); err != nil {
		slog.Warn("Could not restrict the permissions of the Relay database", "path", path, "error", err)
	}
}

func sqlitePath(url, base string) string {
	rest, ok := strings.CutPrefix(url, "sqlite:")
	if !ok {
		return ""
	}
	path, _, _ := strings.Cut(strings.TrimPrefix(rest, "//"), "?")
	if path == "" || path == ":memory:" {
		return ""
	}
	if !filepath.IsAbs(path) && base != "" {
		path = filepath.Join(base, path)
	}
	return path
}

func restrictSQLiteFiles(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, privateFile)
	switch {
	case err == nil:
		return file.Close()
	case errors.Is(err, fs.ErrNotExist):
		// The directory is missing; Laravel reports that when it opens the database.
		return nil
	case !errors.Is(err, fs.ErrExist):
		return err
	}
	var failures []error
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, err := os.Lstat(path + suffix)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() == privateFile {
			continue
		}
		if err := os.Chmod(path+suffix, privateFile); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
