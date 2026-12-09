package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

func Transfer(ctx context.Context, input SyncRequest) (Counts, error) {
	driver := input.Source.Connection.Driver
	if driver != input.Target.Connection.Driver {
		return Counts{}, errors.New("Select a source and destination from the same database family.")
	}
	if len(input.Tables) == 0 {
		return Counts{}, errors.New("Select at least one table to transfer.")
	}
	if driver == "sqlite" {
		left, leftErr := os.Stat(input.Source.Connection.Path)
		right, rightErr := os.Stat(input.Target.Connection.Path)
		if leftErr == nil && rightErr == nil && os.SameFile(left, right) {
			return Counts{}, errors.New("Select different SQLite files for source and destination.")
		}
	}

	source, err := openDB(ctx, input.Source, false)
	if err != nil {
		return Counts{}, fmt.Errorf("Source: %w", err)
	}
	defer source.Close()
	target, err := openDB(ctx, input.Target, true)
	if err != nil {
		return Counts{}, fmt.Errorf("Destination: %w", err)
	}
	defer target.Close()

	isolation := sql.LevelDefault
	if driver == "mysql" {
		isolation = sql.LevelRepeatableRead
	}
	left, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: isolation})
	if err != nil {
		return Counts{}, err
	}
	defer left.Rollback()
	right, err := target.BeginTx(ctx, &sql.TxOptions{Isolation: isolation})
	if err != nil {
		return Counts{}, err
	}
	defer right.Rollback()

	if driver == "mysql" && strings.EqualFold(input.Source.Database, input.Target.Database) {
		if err := checkTransferOverlap(ctx, left, right, input.Tables); err != nil {
			return Counts{}, err
		}
	}

	plan := Preview{}
	columnsByTable := make(map[string][]column)
	for _, mapping := range input.Tables {
		if _, duplicate := columnsByTable[mapping.Target]; duplicate {
			return Counts{}, fmt.Errorf("Destination table %q is mapped more than once.", mapping.Target)
		}
		table, columns, err := planTransferTable(ctx, input, mapping, left, right)
		if err != nil {
			return Counts{}, fmt.Errorf("%s → %s: %w", mapping.Source, mapping.Target, err)
		}
		plan.Tables = append(plan.Tables, table)
		columnsByTable[mapping.Target] = columns
	}

	// Pin the source snapshot before emptying any destination tables.
	var marker int
	err = left.QueryRowContext(ctx, "SELECT 1 FROM "+ident(input.Tables[0].Source)+" LIMIT 1").Scan(&marker)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Counts{}, err
	}

	ordered := plan.orderedTables()
	var totals Counts
	progress := Progress{Tables: len(ordered), Stage: "Removing destination rows"}
	for index, table := range slices.Backward(ordered) {
		progress.Table, progress.Name = len(ordered)-index, table.Target
		input.report(progress)
		result, err := right.ExecContext(ctx, "DELETE FROM "+ident(table.Target))
		if err != nil {
			return Counts{}, fmt.Errorf("Clear destination table %q: %w", table.Target, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return Counts{}, err
		}
		totals.Delete += int(affected)
	}

	progress.Stage = "Copying source rows"
	for index, table := range ordered {
		progress.Table, progress.Name = index+1, table.Target
		input.report(progress)
		copied, err := transferTable(ctx, left, right, table, columnsByTable[table.Target], input, &progress)
		if err != nil {
			return Counts{}, fmt.Errorf("Copy %s → %s: %w", table.Source, table.Target, err)
		}
		totals.Insert += copied
	}
	if err := right.Commit(); err != nil {
		return Counts{}, fmt.Errorf("Commit destination: %w", err)
	}
	return totals, nil
}

func planTransferTable(ctx context.Context, input SyncRequest, mapping Mapping, left, right *sql.Tx) (*tableDiff, []column, error) {
	if mapping.Columns != nil || mapping.Filter != nil {
		return nil, nil, errors.New("Data Transfer replaces entire tables. Remove column selections and row filters from this request.")
	}
	if err := lockMappedTables(ctx, mapping, left, right); err != nil {
		return nil, nil, err
	}
	source, err := columns(ctx, left, input.Source, mapping.Source)
	if err != nil {
		return nil, nil, err
	}
	destination, err := columns(ctx, right, input.Target, mapping.Target)
	if err != nil {
		return nil, nil, err
	}
	common, err := sharedColumns(source, destination)
	if err != nil {
		return nil, nil, err
	}
	table := &tableDiff{Mapping: mapping}
	for _, col := range common {
		table.Columns = append(table.Columns, col.Name)
	}
	for _, col := range destination {
		if !col.Generated && col.InsertRequired && !slices.Contains(table.Columns, col.Name) {
			return nil, nil, fmt.Errorf("Destination column %q requires a value and has no default.", col.Name)
		}
	}
	parents, cascade, err := targetRules(ctx, right, input.Target, mapping.Target)
	if err != nil {
		return nil, nil, err
	}
	if cascade {
		return nil, nil, errors.New("A cascading foreign key could change rows outside the transfer.")
	}
	table.parents = parents
	return table, common, nil
}

func transferTable(ctx context.Context, left, right *sql.Tx, table *tableDiff, columns []column, input SyncRequest, progress *Progress) (int, error) {
	var names, placeholders []string
	for _, name := range table.Columns {
		names = append(names, ident(name))
		placeholders = append(placeholders, "?")
	}
	insert := "INSERT INTO " + ident(table.Target) + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
	statement, err := right.PrepareContext(ctx, insert)
	if err != nil {
		return 0, err
	}
	defer statement.Close()

	var copied int
	err = scanRows(ctx, left, input.Source.Connection.Driver, table.Source, columns, nil, nil, false, func(values row) error {
		for index, value := range values {
			if blob, ok := value.([]byte); ok && blob == nil {
				values[index] = []byte{}
			}
		}
		if _, err := statement.ExecContext(ctx, values...); err != nil {
			return err
		}
		copied++
		progress.Rows++
		if progress.Rows%500 == 0 {
			input.report(*progress)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	var count int
	if err := right.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+ident(table.Target)).Scan(&count); err != nil {
		return 0, err
	}
	if count != copied {
		return 0, fmt.Errorf("Expected %d rows in the destination, found %d.", copied, count)
	}
	return copied, nil
}

func checkTransferOverlap(ctx context.Context, left, right *sql.Tx, mappings []Mapping) error {
	sources := make(map[string]bool)
	for _, mapping := range mappings {
		sources[strings.ToLower(mapping.Source)] = true
	}
	var overlapping string
	for _, mapping := range mappings {
		if sources[strings.ToLower(mapping.Target)] {
			overlapping = mapping.Target
			break
		}
	}
	if overlapping == "" {
		return nil
	}
	source, err := mysqlServerIdentity(ctx, left)
	if err != nil {
		return err
	}
	target, err := mysqlServerIdentity(ctx, right)
	if err != nil {
		return err
	}
	if source == target {
		return fmt.Errorf("Destination table %q is also a source table on the same server.", overlapping)
	}
	return nil
}

func mysqlServerIdentity(ctx context.Context, tx *sql.Tx) (string, error) {
	rows, err := tx.QueryContext(ctx, `SHOW VARIABLES WHERE Variable_name IN
		('server_uuid', 'server_uid', 'hostname', 'port', 'server_id', 'datadir')`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	values := make(map[string]string)
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return "", err
		}
		values[name] = value
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	for _, key := range []string{"server_uuid", "server_uid"} {
		if values[key] != "" {
			return values[key], nil
		}
	}
	if values["hostname"] == "" || values["datadir"] == "" {
		return "", errors.New("Could not verify that the source and destination are distinct MySQL servers.")
	}
	return strings.Join([]string{values["hostname"], values["port"], values["server_id"], values["datadir"]}, "\x00"), nil
}
