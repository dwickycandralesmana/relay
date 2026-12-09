package commands

import (
	"context"
	"fmt"

	"go.laravel.com/console"
	"go.laravel.com/db"

	"relay/models"
)

type MigrateCredentials struct{}

func (*MigrateCredentials) Name() string { return "relay:migrate-credentials" }
func (*MigrateCredentials) Description() string {
	return "Move saved MySQL passwords into macOS Keychain"
}

func (*MigrateCredentials) Run(ctx context.Context, c *console.Console) error {
	count, err := models.MigrateCredentials(ctx)
	if err != nil || count == 0 {
		return err
	}
	c.Success(fmt.Sprintf("Moved %d saved password(s) to macOS Keychain.", count))
	if _, err := db.Exec(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("Compact the Relay profile database: %w", err)
	}
	_, err = db.Exec(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}
