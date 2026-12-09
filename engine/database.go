package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	_ "modernc.org/sqlite"
)

const mysqlSyncTimeZone = "+00:00"

func openDB(ctx context.Context, e Endpoint, write bool) (*sql.DB, error) {
	var db *sql.DB
	var err error
	switch e.Connection.Driver {
	case "mysql":
		c := mysql.NewConfig()
		c.Net = "tcp"
		c.Addr = net.JoinHostPort(e.Connection.Host, strconv.Itoa(e.Connection.Port))
		c.User = e.Connection.Username
		c.Passwd = e.Connection.Password
		c.DBName = e.Database
		c.ClientFoundRows = true
		c.Timeout = 5 * time.Second
		c.ReadTimeout = 65 * time.Second
		c.WriteTimeout = 15 * time.Second
		if err := c.Apply(mysql.Charset("utf8mb4", "utf8mb4_unicode_ci")); err != nil {
			return nil, err
		}
		c.Params = map[string]string{
			"sql_mode":  "'STRICT_ALL_TABLES,NO_ENGINE_SUBSTITUTION,NO_AUTO_VALUE_ON_ZERO'",
			"time_zone": "'" + mysqlSyncTimeZone + "'",
		}
		if e.Connection.TLS {
			c.TLSConfig = "true"
		}
		connector, connectErr := mysql.NewConnector(c)
		if connectErr != nil {
			return nil, connectErr
		}
		db = sql.OpenDB(connector)
	case "sqlite":
		path := e.Connection.Path
		info, statErr := os.Stat(path)
		if statErr != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() {
			return nil, errors.New("Enter the absolute path to an existing SQLite database file.")
		}
		if err := CheckSQLitePath(path); err != nil {
			return nil, err
		}
		params := url.Values{"mode": {"ro"}, "_pragma": {"foreign_keys(1)", "busy_timeout(5000)"}}
		if write {
			params.Set("mode", "rw")
			params.Set("_txlock", "immediate")
		}
		uri := url.URL{Scheme: "file", Path: path, RawQuery: params.Encode()}
		db, err = sql.Open("sqlite", uri.String())
	default:
		return nil, errors.New("This database driver is unsupported.")
	}
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func Databases(ctx context.Context, e Endpoint) ([]string, error) {
	db, err := openDB(ctx, e, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if e.Connection.Driver == "sqlite" {
		var version int
		if err := db.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&version); err != nil {
			return nil, err
		}
		return []string{filepath.Base(e.Connection.Path)}, nil
	}
	return names(ctx, db, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN ('information_schema','mysql','performance_schema','sys') ORDER BY SCHEMA_NAME")
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func names(ctx context.Context, db querier, statement string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		list = append(list, name)
	}
	return list, rows.Err()
}

func Tables(ctx context.Context, e Endpoint) ([]string, error) {
	db, err := openDB(ctx, e, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if e.Connection.Driver == "sqlite" {
		return names(ctx, db, "SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'table' AND name NOT GLOB 'sqlite_*' ORDER BY name")
	}
	return names(ctx, db, "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE' AND ENGINE = 'InnoDB' ORDER BY TABLE_NAME", e.Database)
}

func ident(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

type column struct {
	Name           string
	Type           string
	Primary        int
	Generated      bool
	AutoUpdated    bool
	Default        sql.NullString
	InsertRequired bool
}

var integerWidth = regexp.MustCompile(`^(tinyint|smallint|mediumint|int|bigint)\([0-9]+\)(.*)$`)

func columns(ctx context.Context, tx *sql.Tx, e Endpoint, table string) ([]column, error) {
	var rows *sql.Rows
	var err error
	if e.Connection.Driver == "mysql" {
		rows, err = tx.QueryContext(ctx, `SELECT c.COLUMN_NAME, c.COLUMN_TYPE, COALESCE(k.ORDINAL_POSITION, 0), c.EXTRA,
			c.COLUMN_DEFAULT, c.IS_NULLABLE = 'NO' AND c.COLUMN_DEFAULT IS NULL AND c.EXTRA NOT LIKE '%auto_increment%'
			FROM information_schema.COLUMNS c JOIN information_schema.TABLES t
			ON t.TABLE_SCHEMA=c.TABLE_SCHEMA AND t.TABLE_NAME=c.TABLE_NAME
			LEFT JOIN information_schema.KEY_COLUMN_USAGE k ON k.TABLE_SCHEMA=c.TABLE_SCHEMA
			AND k.TABLE_NAME=c.TABLE_NAME AND k.COLUMN_NAME=c.COLUMN_NAME AND k.CONSTRAINT_NAME='PRIMARY'
			WHERE BINARY c.TABLE_SCHEMA=? AND BINARY c.TABLE_NAME=? AND t.ENGINE='InnoDB' ORDER BY c.ORDINAL_POSITION`, e.Database, table)
	} else {
		rows, err = tx.QueryContext(ctx, `SELECT p.name, p.type, p.pk, CAST(p.hidden AS TEXT), p.dflt_value,
			(p."notnull" OR (p.pk > 0 AND (t.wr OR t.strict))) AND (p.dflt_value IS NULL OR upper(trim(p.dflt_value)) = 'NULL')
			AND NOT (p.pk > 0 AND upper(trim(p.type)) = 'INTEGER' AND t.wr = 0
				AND NOT EXISTS (SELECT 1 FROM pragma_index_list(t.name) WHERE origin = 'pk'))
			FROM pragma_table_xinfo(?) p JOIN pragma_table_list t
			WHERE t.schema='main' AND t.type='table' AND t.name=? ORDER BY p.cid`, table, table)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []column
	for rows.Next() {
		var c column
		var extra string
		if err := rows.Scan(&c.Name, &c.Type, &c.Primary, &extra, &c.Default, &c.InsertRequired); err != nil {
			return nil, err
		}
		if e.Connection.Driver == "mysql" {
			c.Type = integerWidth.ReplaceAllString(c.Type, "$1$2")
			c.Generated = strings.Contains(extra, "VIRTUAL GENERATED") || strings.Contains(extra, "STORED GENERATED")
			c.AutoUpdated = strings.Contains(strings.ToLower(extra), "on update ")
		} else {
			c.Type = strings.ToUpper(strings.TrimSpace(c.Type))
			c.Generated = extra != "0"
		}
		result = append(result, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("Table %q is missing or uses an engine without transaction support.", table)
	}
	return result, nil
}

func targetParents(ctx context.Context, tx *sql.Tx, e Endpoint, table string) ([]string, error) {
	if e.Connection.Driver == "mysql" {
		var triggers int
		err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE EVENT_OBJECT_SCHEMA=? AND EVENT_OBJECT_TABLE=?", e.Database, table).Scan(&triggers)
		if err != nil {
			return nil, err
		}
		if triggers > 0 {
			return nil, fmt.Errorf("Destination table %q has a trigger that could change the result.", table)
		}
		return names(ctx, tx, `SELECT DISTINCT BINARY REFERENCED_TABLE_NAME FROM information_schema.KEY_COLUMN_USAGE
			WHERE BINARY TABLE_SCHEMA=? AND BINARY TABLE_NAME=? AND BINARY REFERENCED_TABLE_SCHEMA=? AND REFERENCED_TABLE_NAME IS NOT NULL ORDER BY 1`, e.Database, table, e.Database)
	}
	var triggers int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_schema WHERE type='trigger' AND tbl_name=? COLLATE NOCASE", table).Scan(&triggers); err != nil {
		return nil, err
	}
	if triggers > 0 {
		return nil, fmt.Errorf("Destination table %q has a trigger that could change the result.", table)
	}
	return names(ctx, tx, `SELECT DISTINCT COALESCE(p.name, f."table") FROM pragma_foreign_key_list(?) f
		LEFT JOIN pragma_table_list p ON p.schema='main' AND p.name=f."table" COLLATE NOCASE ORDER BY 1`, table)
}

type foreignKeyCascade struct {
	childSchema string
	childTable  string
	onDelete    string
}

func targetCascades(ctx context.Context, tx *sql.Tx, e Endpoint, table string) ([]foreignKeyCascade, error) {
	query := `SELECT DISTINCT t.schema, t.name, f.on_delete FROM pragma_table_list t JOIN pragma_foreign_key_list(t.name) f
		WHERE t.schema='main' AND t.type='table' AND f."table"=? COLLATE NOCASE
		AND (f.on_delete IN ('CASCADE','SET NULL','SET DEFAULT') OR f.on_update IN ('CASCADE','SET NULL','SET DEFAULT'))
		ORDER BY 1, 2, 3`
	args := []any{table}
	if e.Connection.Driver == "mysql" {
		query = `SELECT CONSTRAINT_SCHEMA, TABLE_NAME, DELETE_RULE FROM information_schema.REFERENTIAL_CONSTRAINTS
			WHERE BINARY UNIQUE_CONSTRAINT_SCHEMA=? AND BINARY REFERENCED_TABLE_NAME=?
			AND (DELETE_RULE IN ('CASCADE','SET NULL','SET DEFAULT') OR UPDATE_RULE IN ('CASCADE','SET NULL','SET DEFAULT'))
			ORDER BY 1, 2, 3`
		args = []any{e.Database, table}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cascades []foreignKeyCascade
	for rows.Next() {
		var cascade foreignKeyCascade
		if err := rows.Scan(&cascade.childSchema, &cascade.childTable, &cascade.onDelete); err != nil {
			return nil, err
		}
		cascades = append(cascades, cascade)
	}
	return cascades, rows.Err()
}
