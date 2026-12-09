package commands

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"relay/engine"
	"relay/models"
)

type Demo struct{}

func (*Demo) Name() string        { return "relay:demo" }
func (*Demo) Description() string { return "Set up local demo databases for Data Sync" }

func (*Demo) Run(ctx context.Context, c *console.Console) error {
	app := config.From(ctx).App
	for _, demo := range []struct {
		name, filename string
		source         bool
	}{
		{"Northstar · Source", "northstar_source.sqlite", true},
		{"Northstar · Staging", "northstar_staging.sqlite", false},
	} {
		path := filepath.Join(app.BasePath, "database", demo.filename)
		if err := seedDemo(ctx, path, demo.source); err != nil {
			return err
		}
		_, _, err := model.FirstOrCreate[models.Connection](ctx, db.Values{"name": demo.name}, db.Values{
			"is_demo":  true,
			"settings": crypt.NewEncrypted(models.ConnectionSettings{Connection: engine.Connection{Driver: "sqlite", Path: path}}),
		})
		if err != nil {
			return err
		}
	}
	c.Success("Demo databases are ready.")
	return nil
}

func seedDemo(ctx context.Context, path string, source bool) error {
	if file, err := os.Stat(path); err == nil {
		if !file.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	temporary, err := os.CreateTemp(filepath.Dir(path), "relay-demo-*.tmp")
	if err != nil {
		return err
	}
	temporary.Close()
	defer os.Remove(temporary.Name())
	database, err := sql.Open("sqlite", temporary.Name())
	if err != nil {
		return err
	}
	defer database.Close()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL, email TEXT NOT NULL UNIQUE, status TEXT NOT NULL, city TEXT NOT NULL);
		CREATE TABLE products (id INTEGER PRIMARY KEY, name TEXT NOT NULL, price_cents INTEGER NOT NULL);
		CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers(id), product_id INTEGER NOT NULL REFERENCES products(id), quantity INTEGER NOT NULL);
	`)
	if err != nil {
		return err
	}
	people := [][]any{
		{101, "Olivia Chen", "olivia@northstar.test", "Active", "Singapore"},
		{102, "Noah Bennett", "noah@northstar.test", "Active", "Sydney"},
		{103, "Amelia Tan", "amelia@northstar.test", "Active", "Jakarta"},
		{104, "Liam Foster", "liam@northstar.test", "Pending", "Melbourne"},
		{105, "Sofia Reyes", "sofia@northstar.test", "Active", "Manila"},
		{106, "Ethan Park", "ethan@northstar.test", "Active", "Seoul"},
		{107, "Maya Patel", "maya@northstar.test", "Active", "Singapore"},
		{108, "Lucas Martin", "lucas@northstar.test", "Pending", "Perth"},
		{109, "Isla Nguyen", "isla@northstar.test", "Active", "Hanoi"},
		{110, "Aria Brooks", "aria@northstar.test", "Active", "Brisbane"},
	}
	price, quantity := 12900, 3
	if !source {
		people = people[:7]
		people[0][4] = "Kuala Lumpur"
		people[2][3] = "Pending"
		people[5][2] = "ethan.park@northstar.test"
		people = append(people,
			[]any{111, "Jack Moore", "jack@northstar.test", "Inactive", "Sydney"},
			[]any{112, "Zoe Hill", "zoe@northstar.test", "Inactive", "Perth"},
		)
		price, quantity = 9900, 1
	}
	for _, customer := range people {
		if _, err := tx.ExecContext(ctx, "INSERT INTO customers VALUES (?, ?, ?, ?, ?)", customer...); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO products VALUES (201, 'Studio subscription', ?)", price); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO orders VALUES (301, 101, 201, ?)", quantity); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := database.Close(); err != nil {
		return err
	}
	return os.Link(temporary.Name(), path)
}
