package connections

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"relay/engine"
	"relay/models"
)

type form struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Driver       string `json:"driver"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	KeepPassword bool   `json:"keep_password"`
	TLS          bool   `json:"tls"`
	Path         string `json:"path"`
}

func (f *form) Rules() validation.Rules {
	rules := []validation.FieldRules{
		rule.Field(&f.Name, rule.Required, rule.Max(80)),
		rule.Field(&f.Driver, rule.Required, rule.In("mysql", "sqlite")),
		rule.Field(&f.Password, rule.Max(2000)),
	}
	if f.Driver == "mysql" {
		rules = append(rules,
			rule.Field(&f.Host, rule.Required, rule.Max(253), rule.Regex(`^[[:alnum:]_.:%-]+$`)),
			rule.Field(&f.Port, rule.Required, rule.Between(1, 65535)),
			rule.Field(&f.Username, rule.Required, rule.Max(120)),
		)
	} else {
		rules = append(rules, rule.Field(&f.Path, rule.Required, rule.Max(2048)))
	}
	return validation.For(f, rules...)
}

func Index(r *web.Request) *web.Response {
	connections, err := model.Query[models.Connection]().OrderBy("id").Get(r)
	if err != nil {
		return web.Fail(err)
	}
	details := make([]models.ConnectionDetails, 0, len(connections))
	for _, connection := range connections {
		details = append(details, connection.Details())
	}
	return web.JSON(details)
}

func Store(r *web.Request) *web.Response {
	return save(r, models.Connection{})
}

func Update(r *web.Request) *web.Response {
	connection, err := model.FromRoute[models.Connection](r, "connection")
	if err != nil {
		return web.Fail(err)
	}
	if connection.IsDemo {
		return web.Abortf(422, "Relay manages the settings for demo connections.")
	}
	return save(r, connection)
}

func Destroy(r *web.Request) *web.Response {
	connection, err := model.FromRoute[models.Connection](r, "connection")
	if err != nil {
		return web.Fail(err)
	}
	if err := connection.Delete(r); err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]bool{"deleted": true})
}

func Test(r *web.Request) *web.Response {
	input, err := r.Validate[form]()
	if err != nil {
		return web.Fail(err)
	}
	var connection models.Connection
	if input.ID > 0 {
		connection, err = model.Find[models.Connection](r, input.ID)
		if err != nil {
			return web.Fail(err)
		}
	}
	settings, err := input.settings(r, &connection)
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return databaseList(r, settings)
}

func Databases(r *web.Request) *web.Response {
	connection, err := model.FromRoute[models.Connection](r, "connection")
	if err != nil {
		return web.Fail(err)
	}
	settings, err := connection.Resolve(r)
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return databaseList(r, settings)
}

func Tables(r *web.Request) *web.Response {
	connection, err := model.FromRoute[models.Connection](r, "connection")
	if err != nil {
		return web.Fail(err)
	}
	database := r.URL.Query().Get("database")
	if database == "" || len(database) > 255 {
		return web.Abortf(422, "Select a database first.")
	}
	ctx, cancel := context.WithTimeout(r, 12*time.Second)
	defer cancel()
	settings, err := connection.Resolve(ctx)
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	tables, err := engine.Tables(ctx, engine.Endpoint{Connection: settings, Database: database})
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return web.JSON(tables)
}

func save(r *web.Request, connection models.Connection) *web.Response {
	input, err := r.Validate[form]()
	if err != nil {
		return web.Fail(err)
	}
	settings, err := input.settings(r, &connection)
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	ctx, cancel := context.WithTimeout(r, 12*time.Second)
	defer cancel()
	if _, err := engine.Databases(ctx, engine.Endpoint{Connection: settings}); err != nil {
		return web.Abortf(422, "%v", err)
	}

	err = connection.SaveSettings(r, strings.TrimSpace(input.Name), settings)
	if db.IsUniqueViolation(err) {
		return web.Abortf(http.StatusUnprocessableEntity, "This connection name is already in use.")
	}
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return web.JSON(connection.Details())
}

func (form form) settings(ctx context.Context, connection *models.Connection) (engine.Connection, error) {
	if form.Driver == "sqlite" {
		path := filepath.Clean(strings.TrimSpace(form.Path))
		if err := engine.CheckSQLitePath(path); err != nil {
			return engine.Connection{}, err
		}
		return engine.Connection{Driver: "sqlite", Path: path}, nil
	}
	password := form.Password
	if form.KeepPassword && password == "" && connection.Settings.Value.Driver == "mysql" {
		previous, err := connection.Resolve(ctx)
		if err != nil {
			return engine.Connection{}, err
		}
		password = previous.Password
	}
	return engine.Connection{
		Driver: "mysql", Host: form.Host, Port: form.Port, Username: form.Username,
		Password: password, TLS: form.TLS,
	}, nil
}

func databaseList(r *web.Request, settings engine.Connection) *web.Response {
	ctx, cancel := context.WithTimeout(r, 12*time.Second)
	defer cancel()
	databases, err := engine.Databases(ctx, engine.Endpoint{Connection: settings})
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return web.JSON(databases)
}
