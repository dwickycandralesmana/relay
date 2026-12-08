package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type RowFilter struct {
	Column string `json:"column"`
	Mode   string `json:"mode"`
	Value  string `json:"value,omitempty"`
	From   string `json:"from,omitempty"`
	Before string `json:"before,omitempty"`
}

func (f *RowFilter) validate(shared []column) error {
	if f == nil {
		return nil
	}
	if !slices.ContainsFunc(shared, func(c column) bool { return c.Name == f.Column }) {
		return fmt.Errorf("Filter column %q must exist in both tables.", f.Column)
	}
	switch f.Mode {
	case "equals":
		if f.From == "" && f.Before == "" {
			return nil
		}
	case "range":
		if f.Value == "" && (f.From != "" || f.Before != "") {
			return nil
		}
	}
	return errors.New("Use the Equals filter or enter at least one Range bound.")
}

func (f *RowFilter) predicates(bind func(any) string) []string {
	if f == nil {
		return nil
	}
	name := ident(f.Column)
	if f.Mode == "equals" {
		return []string{name + " = " + bind(f.Value)}
	}
	var conditions []string
	if f.From != "" {
		conditions = append(conditions, name+" >= "+bind(f.From))
	}
	if f.Before != "" {
		conditions = append(conditions, name+" < "+bind(f.Before))
	}
	return conditions
}

type ColumnOption struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Key  bool   `json:"key"`
}

func MappingColumns(ctx context.Context, req SyncRequest, mapping Mapping) ([]ColumnOption, error) {
	if req.Source.Connection.Driver != req.Target.Connection.Driver {
		return nil, errors.New("Select a source and destination from the same database family.")
	}
	source, err := openDB(ctx, req.Source, false)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	target, err := openDB(ctx, req.Target, false)
	if err != nil {
		return nil, err
	}
	defer target.Close()
	left, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer left.Rollback()
	right, err := target.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer right.Rollback()
	_, _, shared, key, err := inspectColumns(ctx, req, mapping, left, right)
	if err != nil {
		return nil, err
	}
	options := make([]ColumnOption, 0, len(shared))
	for index, col := range shared {
		options = append(options, ColumnOption{Name: col.Name, Type: col.Type, Key: slices.Contains(key, index)})
	}
	return options, nil
}

func inspectColumns(ctx context.Context, req SyncRequest, mapping Mapping, sourceTx, targetTx *sql.Tx) (source, target, shared []column, key []int, err error) {
	source, err = columns(ctx, sourceTx, req.Source, mapping.Source)
	if err != nil {
		return
	}
	target, err = columns(ctx, targetTx, req.Target, mapping.Target)
	if err != nil {
		return
	}
	shared, err = sharedColumns(source, target)
	if err != nil {
		return
	}
	key, err = matchKey(ctx, req, mapping, sourceTx, targetTx, source, target, shared)
	return
}

func selectColumns(shared []column, key []int, requested []string) ([]column, []int, []string, error) {
	if requested == nil {
		return shared, key, nil, nil
	}
	available := make(map[string]bool, len(shared))
	for _, col := range shared {
		available[col.Name] = true
	}
	selected := make(map[string]bool, len(requested))
	for _, name := range requested {
		if !available[name] {
			return nil, nil, nil, fmt.Errorf("Column %q must exist in both tables.", name)
		}
		selected[name] = true
	}
	var projection []column
	var positions []int
	var omitted []string
	for index, col := range shared {
		isKey := slices.Contains(key, index)
		if selected[col.Name] || isKey {
			if isKey {
				positions = append(positions, len(projection))
			}
			projection = append(projection, col)
		} else {
			omitted = append(omitted, col.Name)
		}
	}
	if len(projection) == 0 {
		return nil, nil, nil, errors.New("Select at least one column to sync.")
	}
	return projection, positions, omitted, nil
}

func (f *RowFilter) whereArgs() (string, []any) {
	var args []any
	predicates := f.predicates(func(value any) string {
		args = append(args, value)
		return "?"
	})
	if len(predicates) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(predicates, " AND "), args
}
