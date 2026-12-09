package bootstrap

import (
	"net"
	"net/http"
	"slices"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	"relay/commands"
	"relay/database/migrations"
	"relay/engine"
	"relay/handlers/datasync"
	"relay/resources"
	"relay/routes"
)

func Options() laravel.Options {
	return laravel.Options{
		Configure:  secureAppDatabase,
		Routes:     laravel.Routes{Web: routes.Web, Health: "/up"},
		Views:      resources.Views,
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations.All,
		Commands:   []laravel.Command{&commands.Demo{}, &commands.MigrateCredentials{}},
		Ticks: []laravel.Tick{
			{Name: "relay:prune-sync-jobs", Every: time.Minute, Run: datasync.PruneJobs},
			{Name: "relay:prune-preview-files", Every: 10 * time.Minute, Immediately: true, Run: engine.PruneOrphanedPreviews},
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			m.Global.Prepend(web.MiddlewareFunc(localOnly))
			m.Replace(middleware.TrustHosts{Hosts: []string{"127.0.0.1", "localhost", "::1"}})
		},
	}
}

func localOnly(r *web.Request, next web.Next) *web.Response {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() ||
		!slices.Contains([]string{"127.0.0.1", "localhost", "::1"}, r.Hostname()) {
		return web.Abort(http.StatusForbidden)
	}
	return next(r).WithHeader("Cache-Control", "no-store")
}
