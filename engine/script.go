package engine

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type Statement struct {
	ID        int    `json:"id"`
	Operation string `json:"operation"`
	SQL       string `json:"sql"`
}

type Script struct {
	Begin  []string `json:"begin"`
	Counts Counts   `json:"counts"`
	Total  int      `json:"total"`
	End    string   `json:"end"`

	plan   Preview
	token  string
	driver string
}

func (p Preview) Review(ctx context.Context, token string, req SyncRequest) (Script, error) {
	selected, err := p.selection(req)
	if err != nil {
		return Script{}, err
	}
	script := Script{
		Begin: []string{"PRAGMA foreign_keys = ON;", "BEGIN IMMEDIATE;"}, End: "COMMIT;",
		plan: p, token: token, driver: req.Target.Connection.Driver,
	}
	if script.driver == "mysql" {
		script.Begin = []string{
			"USE " + ident(req.Target.Database) + ";",
			"SET NAMES utf8mb4 COLLATE utf8mb4_unicode_ci;",
			"SET SESSION sql_mode = 'STRICT_ALL_TABLES,NO_ENGINE_SUBSTITUTION,NO_AUTO_VALUE_ON_ZERO';",
			"SET SESSION time_zone = " + sqlLiteral(script.driver, p.TimeZones.Target.Session) + ";",
			"START TRANSACTION;",
		}
	}
	tx, err := p.store.db.BeginTx(ctx, nil)
	if err != nil {
		return Script{}, err
	}
	defer tx.Rollback()
	insert, err := tx.PrepareContext(ctx, "INSERT INTO statements(token, sequence, change_id) VALUES (?, ?, ?)")
	if err != nil {
		return Script{}, err
	}
	defer insert.Close()
	progress := Progress{Stage: "Preparing SQL preview", Tables: len(p.Tables)}
	req.report(progress)
	script.Counts, err = p.walkChanges(ctx, tx, selected, func(_ *tableDiff, change change) error {
		script.Total++
		progress.Rows++
		if progress.Rows%500 == 0 {
			req.report(progress)
		}
		_, err := insert.ExecContext(ctx, token, script.Total, change.ID)
		return err
	})
	if err != nil {
		return Script{}, err
	}
	return script, tx.Commit()
}

func (s Script) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.plan.store.db.ExecContext(ctx, "DELETE FROM statements WHERE token = ?", s.token)
}

func (s Script) Page(ctx context.Context, offset int) ([]Statement, error) {
	items := []Statement{}
	err := s.visit(ctx, " AND sequence > ? ORDER BY sequence LIMIT 75", []any{offset}, func(item Statement) error {
		items = append(items, item)
		return nil
	})
	return items, err
}

func (s Script) HasDeletes(ctx context.Context, omitted []int) (bool, error) {
	if s.Counts.Delete == 0 {
		return false, nil
	}
	if len(omitted) == 0 {
		return true, nil
	}
	excluded := exclusionSet(omitted)
	rows, err := s.plan.store.db.QueryContext(ctx, `
		SELECT id FROM statements JOIN changes ON change_id = id
		WHERE token = ? AND operation = 'delete'
	`, s.token)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return false, err
		}
		if !excluded[id] {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s Script) Write(ctx context.Context, w io.Writer, omitted []int) error {
	for _, line := range s.Begin {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	excluded := exclusionSet(omitted)
	if err := s.visit(ctx, " ORDER BY sequence", nil, func(item Statement) error {
		if excluded[item.ID] {
			return nil
		}
		_, err := fmt.Fprintln(w, item.SQL)
		return err
	}); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w, s.End)
	return err
}

func (s Script) visit(ctx context.Context, suffix string, args []any, visit func(Statement) error) error {
	rows, err := s.plan.store.db.QueryContext(ctx, "SELECT table_id, value FROM statements JOIN changes ON change_id = id WHERE token = ?"+suffix, append([]any{s.token}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tableID int
		var data []byte
		var item change
		if err := rows.Scan(&tableID, &data); err != nil {
			return err
		}
		if err := decodeChange(data, &item); err != nil {
			return err
		}
		statement := s.plan.Tables[tableID].statement(item, func(value any) string {
			return sqlLiteral(s.driver, value)
		}) + ";"
		if err := visit(Statement{ID: item.ID, Operation: item.Op, SQL: statement}); err != nil {
			return err
		}
	}
	return rows.Err()
}

func sqlLiteral(driver string, value any) string {
	switch value := value.(type) {
	case nil:
		return "NULL"
	case []byte:
		return "X'" + hex.EncodeToString(value) + "'"
	case string:
		if strings.ContainsRune(value, '\\') || strings.ContainsFunc(value, unicode.IsControl) {
			hexValue := "X'" + hex.EncodeToString([]byte(value)) + "'"
			if driver == "mysql" {
				return "CONVERT(" + hexValue + " USING utf8mb4)"
			}
			return "CAST(" + hexValue + " AS TEXT)"
		}
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	case bool:
		if value {
			return "1"
		}
		return "0"
	case float64:
		number := strconv.FormatFloat(value, 'g', -1, 64)
		if !strings.ContainsAny(number, ".e") {
			number += ".0"
		}
		return number
	case time.Time:
		return sqlLiteral(driver, value.UTC().Format("2006-01-02 15:04:05.999999"))
	default:
		return fmt.Sprint(value)
	}
}
