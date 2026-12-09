package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"relay/handlers/connections"
	"relay/handlers/datasync"
)

func Web(route *routing.Router, _ *config.Config) {
	type side struct{ Key, Label, Description string }
	endpoints := []side{
		{"source", "Source", "Read records from"},
		{"target", "Destination", "Apply changes to"},
	}
	route.Redirect("/", "/data-sync")
	for _, path := range []string{"/data-sync", "/data-transfer", "/connections"} {
		route.View(path, "relay", endpoints)
	}

	route.Prefix("/api").JSON().Group(func(route *routing.Router) {
		route.Get("/connections", connections.Index)
		route.Post("/connections/test", connections.Test)
		route.Post("/connections", connections.Store)
		route.Put("/connections/{connection}", connections.Update)
		route.Delete("/connections/{connection}", connections.Destroy)
		route.Get("/connections/{connection}/databases", connections.Databases)
		route.Get("/connections/{connection}/tables", connections.Tables)
		route.Post("/sync/preview", datasync.Preview)
		route.Post("/sync/columns", datasync.MappingColumns)
		route.Post("/sync/script", datasync.Review)
		route.Post("/sync/apply", datasync.Apply)
		route.Post("/transfer", datasync.Transfer)
		route.Get("/sync/presets", datasync.Presets)
		route.Post("/sync/presets", datasync.SavePreset)
		route.Delete("/sync/presets/{preset}", datasync.RemovePreset)
		route.Get("/sync/history", datasync.History)
		route.Get("/sync/jobs/{job}", datasync.JobStatus)
		route.Delete("/sync/jobs/{job}", datasync.CancelJob)
		route.Get("/sync/jobs/{job}/rows", datasync.PreviewRows)
		route.Post("/sync/jobs/{job}/rows", datasync.PreviewRows)
		route.Post("/sync/jobs/{job}/row-window", datasync.PreviewWindow)
		route.Get("/sync/jobs/{job}/script", datasync.ScriptPage)
		route.Post("/sync/jobs/{job}/export", datasync.ExportScript)
	})
}
