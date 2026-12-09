package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

var All = []db.Migration{
	{Name: "2026_12_07_000000_create_connections", Run: createConnections},
	{Name: "2026_12_08_000000_create_sync_presets", Run: createSyncPresets},
	{Name: "2026_12_08_000001_create_sync_runs", Run: createSyncRuns},
	{Name: "2026_12_09_000000_add_sync_run_kind", Run: addSyncRunKind},
}

func addSyncRunKind(ctx context.Context) error {
	return schema.Alter(ctx, "sync_runs", func(table *schema.Blueprint) {
		table.String("kind").Default("sync")
	})
}

func createSyncPresets(ctx context.Context) error {
	return schema.Create(ctx, "sync_presets", func(table *schema.Blueprint) {
		table.ID()
		table.String("name").Unique()
		table.Text("configuration")
	})
}

func createSyncRuns(ctx context.Context) error {
	return schema.Create(ctx, "sync_runs", func(table *schema.Blueprint) {
		table.ID()
		table.String("job_token")
		table.String("source_name")
		table.String("source_database")
		table.String("target_name")
		table.String("target_database")
		table.String("status")
		table.DateTime("started_at")
		table.DateTime("finished_at").Nullable()
		table.Text("counts")
	})
}

func createConnections(ctx context.Context) error {
	return schema.Create(ctx, "connections", func(table *schema.Blueprint) {
		table.ID()
		table.String("name").Unique()
		table.Text("settings")
		table.Boolean("is_demo").Default(false)
	})
}
