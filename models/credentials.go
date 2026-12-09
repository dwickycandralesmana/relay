package models

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"runtime"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"relay/engine"
	"relay/internal/keychain"
)

var ErrConnectionChanged = errors.New("The connection was changed. Reload it before trying again.")

func (c *Connection) Resolve(ctx context.Context) (engine.Connection, error) {
	settings := c.Settings.Value
	if settings.KeychainItem != "" {
		password, err := keychain.Read(settings.KeychainItem)
		if err != nil {
			return engine.Connection{}, err
		}
		settings.Password = password
	} else if c.needsCredentialMigration() {
		if err := c.SaveSettings(ctx, c.Name, settings.Connection); err != nil {
			return engine.Connection{}, err
		}
	}
	return settings.Connection, nil
}

func (c Connection) needsCredentialMigration() bool {
	settings := c.Settings.Value
	return runtime.GOOS == "darwin" && settings.Driver == "mysql" && settings.Password != "" && settings.KeychainItem == ""
}

func (c *Connection) SaveSettings(ctx context.Context, name string, settings engine.Connection) error {
	next := *c
	next.Name = name
	stored := ConnectionSettings{Connection: settings}

	if runtime.GOOS == "darwin" && settings.Driver == "mysql" && settings.Password != "" {
		account := rand.Text()
		if err := keychain.Add(account, settings.Password); err != nil {
			return err
		}
		password, err := keychain.Read(account)
		if err != nil || password != settings.Password {
			removeKeychainItem(account)
			if err != nil {
				return err
			}
			return errors.New("Relay could not verify the saved Keychain password.")
		}
		stored.KeychainItem, stored.Password = account, ""
	}
	next.Settings = crypt.NewEncrypted(stored)

	err := db.Transaction(ctx, func(ctx context.Context) error {
		if c.ID == 0 {
			return model.Create(ctx, &next)
		}
		if err := c.checkCurrent(ctx); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, "PRAGMA secure_delete = ON"); err != nil {
			return err
		}
		return model.Save(ctx, &next)
	})
	if err != nil {
		removeKeychainItem(stored.KeychainItem)
		return err
	}
	removeKeychainItem(c.Settings.Value.KeychainItem)
	*c = next
	return nil
}

func (c Connection) Delete(ctx context.Context) error {
	if err := db.Transaction(ctx, func(ctx context.Context) error {
		if err := c.checkCurrent(ctx); err != nil {
			return err
		}
		return model.Delete(ctx, &c)
	}); err != nil {
		return err
	}
	removeKeychainItem(c.Settings.Value.KeychainItem)
	return nil
}

func (c Connection) checkCurrent(ctx context.Context) error {
	saved, err := model.Find[Connection](ctx, c.ID)
	if err != nil {
		return err
	}
	if saved.Name != c.Name || saved.Settings.Value != c.Settings.Value {
		return ErrConnectionChanged
	}
	return nil
}

func removeKeychainItem(account string) {
	if account != "" && keychain.Available() {
		if err := keychain.Remove(account); err != nil {
			slog.Warn("Could not remove an unused Relay Keychain item", "error", err)
		}
	}
}

func MigrateCredentials(ctx context.Context) (int, error) {
	if runtime.GOOS != "darwin" {
		return 0, nil
	}
	profiles, err := model.Query[Connection]().OrderBy("id").Get(ctx)
	if err != nil {
		return 0, err
	}
	var moved int
	for _, profile := range profiles {
		if !profile.needsCredentialMigration() {
			continue
		}
		if err := profile.SaveSettings(ctx, profile.Name, profile.Settings.Value.Connection); err != nil {
			return moved, fmt.Errorf("Move password for connection %q: %w", profile.Name, err)
		}
		moved++
	}
	return moved, nil
}
