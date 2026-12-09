package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

type spool struct {
	db   *sql.DB
	dir  string
	lock *os.File
	once sync.Once
}

func openSpool(ctx context.Context) (*spool, error) {
	dir, err := os.MkdirTemp("", spoolPattern)
	if err != nil {
		return nil, err
	}
	lock, err := claimSpool(dir)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "preview.sqlite")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		os.RemoveAll(dir)
		if lock != nil {
			lock.Close()
		}
		return nil, err
	}
	store := &spool{db: db, dir: dir, lock: lock}
	_, err = db.ExecContext(ctx, `
		CREATE TABLE staged (
			side INTEGER NOT NULL, sequence INTEGER NOT NULL, row_key BLOB NOT NULL, value BLOB NOT NULL,
			occurrence INTEGER NOT NULL, PRIMARY KEY (side, row_key, occurrence)
		);
		CREATE INDEX stage_order ON staged(side, sequence);
		CREATE TABLE changes (
			id INTEGER PRIMARY KEY, table_id INTEGER NOT NULL, operation TEXT NOT NULL,
			row_key BLOB NOT NULL, value BLOB NOT NULL, search_text TEXT NOT NULL
		);
		CREATE INDEX changes_table ON changes(table_id, id);
		CREATE INDEX changes_operation ON changes(table_id, operation, id);
		CREATE TABLE statements (
			token TEXT NOT NULL, sequence INTEGER NOT NULL, change_id INTEGER NOT NULL,
			PRIMARY KEY (token, sequence)
		) WITHOUT ROWID;
	`)
	if err != nil {
		store.close()
		return nil, err
	}
	return store, nil
}

func (s *spool) close() {
	s.once.Do(func() {
		s.db.Close()
		os.RemoveAll(s.dir)
		if s.lock != nil {
			s.lock.Close()
		}
	})
}

type storedChange struct {
	ID     int
	Op     string
	Before []byte
	After  []byte
	Fields []int
}

// The type list preserves database values that would otherwise decode as JSON numbers or strings.
func encodeRow(values row) ([]byte, error) {
	types := make([]byte, len(values))
	for i, value := range values {
		switch value.(type) {
		case nil:
			types[i] = 'n'
		case string:
			types[i] = 's'
		case []byte:
			types[i] = 'b'
		case int64:
			types[i] = 'i'
		case uint64:
			types[i] = 'u'
		case float32:
			types[i] = 'f'
		case float64:
			types[i] = 'd'
		case bool:
			types[i] = 'o'
		case time.Time:
			types[i] = 't'
		default:
			return nil, fmt.Errorf("Relay does not support database values of type %T.", value)
		}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	return append(types, data...), nil
}

func decodeRow(data []byte, values *row) error {
	if len(data) == 0 {
		return nil
	}
	var raw []json.RawMessage
	i := 0
	for i < len(data) && data[i] != '[' {
		i++
	}
	if err := json.Unmarshal(data[i:], &raw); err != nil || i != len(raw) {
		return errors.New("The preview row data is invalid.")
	}
	*values = make(row, len(raw))
	for index, kind := range data[:i] {
		var target any
		switch kind {
		case 'n':
			continue
		case 's':
			target = new(string)
		case 'b':
			target = new([]byte)
		case 'i':
			target = new(int64)
		case 'u':
			target = new(uint64)
		case 'f':
			target = new(float32)
		case 'd':
			target = new(float64)
		case 'o':
			target = new(bool)
		case 't':
			target = new(time.Time)
		default:
			return errors.New("The preview value type is invalid.")
		}
		if err := json.Unmarshal(raw[index], target); err != nil {
			return err
		}
		(*values)[index] = reflect.ValueOf(target).Elem().Interface()
	}
	return nil
}

func encodeChange(c change, before, after []byte) ([]byte, error) {
	return json.Marshal(storedChange{ID: c.ID, Op: c.Op, Before: before, After: after, Fields: c.Fields})
}

func decodeChange(data []byte, result *change) error {
	var stored storedChange
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	*result = change{ID: stored.ID, Op: stored.Op, Fields: stored.Fields}
	if err := decodeRow(stored.Before, &result.Before); err != nil {
		return err
	}
	return decodeRow(stored.After, &result.After)
}

func (p Preview) Close() {
	if p.store != nil {
		p.store.close()
	}
}

type RowWindowQuery struct {
	Table      int      `json:"table"`
	Offset     int      `json:"offset"`
	Limit      int      `json:"limit"`
	Filter     string   `json:"filter"`
	Search     string   `json:"search"`
	Count      bool     `json:"count"`
	Selected   bool     `json:"selected"`
	Operations []string `json:"operations"`
	Excluded   []int    `json:"excluded"`
}

type RowWindow struct {
	Rows  []change `json:"rows"`
	Total int      `json:"total"`
}

func searchableValues(item change) string {
	var values strings.Builder
	for _, side := range []row{item.Before, item.After} {
		for _, cell := range displayRow(side) {
			if cell == nil {
				values.WriteString("null")
			} else {
				values.WriteString(strings.ToLower(cell.(string)))
			}
			values.WriteByte(0)
		}
	}
	return values.String()
}

func (p Preview) Page(ctx context.Context, tableIndex int, filter string, offset int) ([]change, error) {
	window, err := p.Window(ctx, RowWindowQuery{Table: tableIndex, Offset: offset, Limit: 12, Filter: filter})
	return window.Rows, err
}

func (p Preview) SelectedPage(ctx context.Context, tableIndex, offset int, operations []string, excluded []int) ([]change, error) {
	window, err := p.Window(ctx, RowWindowQuery{
		Table: tableIndex, Offset: offset, Limit: 12, Selected: true, Operations: operations, Excluded: excluded,
	})
	return window.Rows, err
}

func (q RowWindowQuery) conditions() (string, []any, error) {
	if !q.Selected {
		switch q.Filter {
		case "all":
			return "", nil, nil
		case "differences":
			return " AND operation <> 'same'", nil, nil
		case "insert", "update", "delete", "same":
			return " AND operation = ?", []any{q.Filter}, nil
		default:
			return "", nil, errors.New("The row filter is invalid.")
		}
	}
	if len(q.Operations) == 0 {
		return " AND 1 = 0", nil, nil
	}
	if len(q.Operations) > 3 {
		return "", nil, errors.New("The operation selection is invalid.")
	}
	args := make([]any, 0, len(q.Operations)+1)
	placeholders := make([]string, 0, len(q.Operations))
	for _, operation := range q.Operations {
		switch operation {
		case "insert", "update", "delete":
			args = append(args, operation)
			placeholders = append(placeholders, "?")
		default:
			return "", nil, errors.New("The operation selection is invalid.")
		}
	}
	where := " AND operation IN (" + strings.Join(placeholders, ", ") + ")"
	if len(q.Excluded) > 0 {
		ids, err := json.Marshal(q.Excluded)
		if err != nil {
			return "", nil, err
		}
		where += " AND id NOT IN (SELECT value FROM json_each(?))"
		args = append(args, string(ids))
	}
	return where, args, nil
}

func (p Preview) Window(ctx context.Context, q RowWindowQuery) (RowWindow, error) {
	result := RowWindow{Rows: []change{}}
	if q.Table < 0 || q.Table >= len(p.Tables) || q.Offset < 0 || q.Limit < 1 || q.Limit > 120 {
		return result, errors.New("The preview row position is invalid.")
	}
	where, filters, err := q.conditions()
	if err != nil {
		return result, err
	}
	args := append([]any{q.Table}, filters...)
	if search := strings.ToLower(strings.TrimSpace(q.Search)); search != "" {
		where += " AND instr(search_text, ?) > 0"
		args = append(args, search)
	}
	where = " FROM changes WHERE table_id = ?" + where
	if q.Count {
		if err := p.store.db.QueryRowContext(ctx, "SELECT COUNT(*)"+where, args...).Scan(&result.Total); err != nil {
			return result, err
		}
	}
	query := "SELECT value" + where + " ORDER BY id LIMIT ? OFFSET ?"
	rows, err := p.store.db.QueryContext(ctx, query, append(args, q.Limit, q.Offset)...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		var item change
		if err := rows.Scan(&data); err != nil {
			return result, err
		}
		if err := decodeChange(data, &item); err != nil {
			return result, err
		}
		item.Before = displayRow(item.Before)
		item.After = displayRow(item.After)
		result.Rows = append(result.Rows, item)
	}
	return result, rows.Err()
}
