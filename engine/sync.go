package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
)

var ErrStale = errors.New("Source or destination data changed. Run Compare & preview again before syncing.")

type row []any

type Counts struct {
	Insert int `json:"insert"`
	Update int `json:"update"`
	Delete int `json:"delete"`
	Same   int `json:"same"`
}

func (c *Counts) add(op string) {
	switch op {
	case "insert":
		c.Insert++
	case "update":
		c.Update++
	case "delete":
		c.Delete++
	case "same":
		c.Same++
	}
}

type change struct {
	ID     int    `json:"id"`
	Op     string `json:"op"`
	Before row    `json:"before"`
	After  row    `json:"after"`
	Fields []int  `json:"fields"`
}

func (c change) MarshalJSON() ([]byte, error) {
	// Keep an absent source or destination row as JSON null.
	type wireChange change
	return json.Marshal(wireChange(c))
}

type tableDiff struct {
	Mapping
	Columns       []string          `json:"columns"`
	Key           []int             `json:"key"`
	Counts        Counts            `json:"counts"`
	Error         string            `json:"error,omitempty"`
	SkippedSource []string          `json:"skipped_source,omitempty"`
	SkippedTarget []string          `json:"skipped_target,omitempty"`
	Omitted       []string          `json:"omitted,omitempty"`
	AuditColumns  []string          `json:"audit_columns,omitempty"`
	Changed       []int             `json:"changed_columns,omitempty"`
	Blocked       map[string]string `json:"blocked,omitempty"`
	index         int
	driver        string
	rowID         string
	parents       []string
	cascade       bool
	auditIndices  []int
	autoAudit     []string
}

type tableReadError struct{ error }

func (e tableReadError) Unwrap() error { return e.error }

func canSkipTable(ctx context.Context, err error) bool {
	var tableErr tableReadError
	var networkErr net.Error
	return errors.As(err, &tableErr) && ctx.Err() == nil &&
		!errors.As(err, &networkErr) && !errors.Is(err, io.EOF) &&
		!errors.Is(err, driver.ErrBadConn) && !errors.Is(err, mysql.ErrInvalidConn) &&
		!errors.Is(err, sql.ErrTxDone)
}

type Preview struct {
	Fingerprint string       `json:"fingerprint"`
	Tables      []*tableDiff `json:"tables"`
	TimeZones   *timeZones   `json:"time_zones,omitempty"`
	store       *spool
}

type sessionTimeZone struct {
	Session string `json:"session"`
}

type timeZones struct {
	Source sessionTimeZone `json:"source"`
	Target sessionTimeZone `json:"target"`
}

func synchronize(ctx context.Context, req SyncRequest) (Preview, Counts, error) {
	if req.Source.Connection.Driver != req.Target.Connection.Driver {
		return Preview{}, Counts{}, errors.New("Select a source and destination from the same database family.")
	}
	if len(req.Tables) == 0 {
		return Preview{}, Counts{}, errors.New("Select at least one table to sync.")
	}
	if req.Source.Connection.Driver == "sqlite" {
		left, leftErr := os.Stat(req.Source.Connection.Path)
		right, rightErr := os.Stat(req.Target.Connection.Path)
		if leftErr == nil && rightErr == nil && os.SameFile(left, right) {
			return Preview{}, Counts{}, errors.New("Select different SQLite files for source and destination.")
		}
	}
	write := req.action == "apply"
	source, err := openDB(ctx, req.Source, false)
	if err != nil {
		return Preview{}, Counts{}, fmt.Errorf("Source: %w", err)
	}
	defer source.Close()
	target, err := openDB(ctx, req.Target, write)
	if err != nil {
		return Preview{}, Counts{}, fmt.Errorf("Destination: %w", err)
	}
	defer target.Close()
	options := &sql.TxOptions{ReadOnly: true}
	if req.Source.Connection.Driver == "mysql" {
		options.Isolation = sql.LevelRepeatableRead
	}
	sourceTx, err := source.BeginTx(ctx, options)
	if err != nil {
		return Preview{}, Counts{}, err
	}
	defer sourceTx.Rollback()
	targetTx, err := target.BeginTx(ctx, &sql.TxOptions{Isolation: options.Isolation, ReadOnly: !write})
	if err != nil {
		return Preview{}, Counts{}, err
	}
	defer targetTx.Rollback()

	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode([]any{req.Source, req.Target, req.Tables}); err != nil {
		return Preview{}, Counts{}, err
	}
	var zones *timeZones
	if req.Source.Connection.Driver == "mysql" {
		zone := sessionTimeZone{Session: mysqlSyncTimeZone}
		zones = &timeZones{Source: zone, Target: zone}
		if err := encoder.Encode(zones); err != nil {
			return Preview{}, Counts{}, err
		}
	}
	store, err := openSpool(ctx)
	if err != nil {
		return Preview{}, Counts{}, err
	}
	retain := false
	defer func() {
		if !retain {
			store.close()
		}
	}()
	plan := Preview{store: store, TimeZones: zones}
	seen := map[string]bool{}
	id := 0
	progress := Progress{Stage: "Comparing tables", Tables: len(req.Tables)}
	for index, m := range req.Tables {
		if seen[m.Target] {
			return Preview{}, Counts{}, fmt.Errorf("Destination table %q is mapped more than once.", m.Target)
		}
		seen[m.Target] = true
		if req.Source.Connection.Driver == "mysql" &&
			strings.EqualFold(req.Source.Connection.Host, req.Target.Connection.Host) &&
			req.Source.Connection.Port == req.Target.Connection.Port &&
			req.Source.Database == req.Target.Database && m.Source == m.Target {
			return Preview{}, Counts{}, fmt.Errorf("Source and destination both point to table %q.", m.Source)
		}
		progress.Table = index + 1
		progress.Name = m.Source
		req.report(progress)
		if req.skipped[index] {
			plan.Tables = append(plan.Tables, &tableDiff{Mapping: m, Error: "Comparison failed for this table during preview.", index: index})
			continue
		}
		tableDigest := sha256.New()
		nextID := id
		diff, err := compareTable(ctx, req, m, sourceTx, targetTx, store, index, &nextID, json.NewEncoder(tableDigest), &progress)
		if err != nil {
			if req.action != "preview" || !canSkipTable(ctx, err) {
				return Preview{}, Counts{}, fmt.Errorf("%s → %s: %w", m.Source, m.Target, err)
			}
			plan.Tables = append(plan.Tables, &tableDiff{Mapping: m, Error: err.Error(), index: index})
			continue
		}
		id = nextID
		if err := encoder.Encode(tableDigest.Sum(nil)); err != nil {
			return Preview{}, Counts{}, err
		}
		plan.Tables = append(plan.Tables, diff)
	}
	plan.Fingerprint = hex.EncodeToString(digest.Sum(nil))
	if req.action == "preview" {
		retain = true
		return plan, Counts{}, nil
	}
	if plan.Fingerprint != req.Fingerprint {
		return Preview{}, Counts{}, ErrStale
	}
	if !write {
		retain = true
		return plan, Counts{}, nil
	}
	applied, err := plan.apply(ctx, targetTx, req)
	if err != nil {
		return Preview{}, Counts{}, err
	}
	if err := targetTx.Commit(); err != nil {
		return Preview{}, Counts{}, fmt.Errorf("Commit destination: %w", err)
	}
	return Preview{}, applied, nil
}

func lockMappedTables(ctx context.Context, m Mapping, sourceTx, targetTx *sql.Tx) error {
	// Hold MySQL metadata locks before inspecting column definitions.
	for _, input := range []struct {
		tx    *sql.Tx
		table string
	}{{sourceTx, m.Source}, {targetTx, m.Target}} {
		probe, err := input.tx.QueryContext(ctx, "SELECT 1 FROM "+ident(input.table)+" LIMIT 0")
		if err != nil {
			return err
		}
		if err := probe.Close(); err != nil {
			return err
		}
	}

	return nil
}

func compareTable(ctx context.Context, req SyncRequest, m Mapping, sourceTx, targetTx *sql.Tx, store *spool, index int, id *int, digest *json.Encoder, progress *Progress) (*tableDiff, error) {
	if err := lockMappedTables(ctx, m, sourceTx, targetTx); err != nil {
		return nil, tableReadError{err}
	}

	sourceCols, targetCols, shared, key, err := inspectColumns(ctx, req, m, sourceTx, targetTx)
	if err != nil {
		return nil, tableReadError{err}
	}
	if err := m.Filter.validate(shared); err != nil {
		return nil, tableReadError{err}
	}
	projected, key, omitted, err := selectColumns(shared, key, m.Columns)
	if err != nil {
		return nil, tableReadError{err}
	}
	if err := digest.Encode([]any{sourceCols, targetCols}); err != nil {
		return nil, err
	}
	diff := &tableDiff{Mapping: m, Key: key, Omitted: omitted, index: index, driver: req.Target.Connection.Driver, Blocked: map[string]string{}}
	if diff.driver == "sqlite" && len(key) == 0 {
		diff.rowID = sqliteRowID(targetCols)
	}
	common := make(map[string]bool, len(shared))
	for _, c := range shared {
		common[c.Name] = true
	}
	synced := make(map[string]bool, len(projected))
	for index, c := range projected {
		diff.Columns = append(diff.Columns, c.Name)
		synced[c.Name] = true
		if isAuditTimestamp(c.Name) && !slices.Contains(key, index) {
			diff.AuditColumns = append(diff.AuditColumns, c.Name)
			diff.auditIndices = append(diff.auditIndices, index)
		}
	}
	if len(diff.auditIndices) == len(projected) {
		diff.AuditColumns, diff.auditIndices = nil, nil
	}
	for _, c := range sourceCols {
		if !c.Generated && !common[c.Name] {
			diff.SkippedSource = append(diff.SkippedSource, c.Name)
		}
	}
	var required []string
	for _, c := range targetCols {
		if c.AutoUpdated && slices.Contains(diff.AuditColumns, c.Name) {
			diff.autoAudit = append(diff.autoAudit, c.Name)
		}
		if !c.Generated && !synced[c.Name] {
			if !common[c.Name] {
				diff.SkippedTarget = append(diff.SkippedTarget, c.Name)
			}
			if c.InsertRequired {
				required = append(required, c.Name)
			}
		}
	}
	diff.parents, err = targetParents(ctx, targetTx, req.Target, m.Target)
	if err != nil {
		return nil, tableReadError{err}
	}
	cascades, err := targetCascades(ctx, targetTx, req.Target, m.Target)
	if err != nil {
		return nil, tableReadError{err}
	}
	diff.cascade = len(cascades) > 0
	if err := digest.Encode([]any{diff.parents, diff.cascade, diff.Key, diff.auditIndices}); err != nil {
		return nil, err
	}
	work, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer work.Rollback()

	stage, err := work.PrepareContext(ctx, "INSERT INTO staged(side, sequence, row_key, occurrence, value) VALUES (?, ?, ?, ?, ?)")
	if err != nil {
		return nil, err
	}
	defer stage.Close()
	for side, tx := range []*sql.Tx{sourceTx, targetTx} {
		table := []string{m.Source, m.Target}[side]
		sequence := 0
		if err := digest.Encode(side); err != nil {
			return nil, err
		}
		var stagingErr error
		stageRow := func(r row) error {
			sequence++
			progress.Rows++
			if progress.Rows%500 == 0 {
				req.report(*progress)
			}
			data, err := encodeRow(r)
			if err != nil {
				return err
			}
			occurrence := 0
			if len(key) == 0 {
				occurrence = sequence
			} else if err := digest.Encode(data); err != nil {
				return err
			}
			identity, err := diff.identity(r, data)
			if err != nil {
				return err
			}
			_, err = stage.ExecContext(ctx, side, sequence, identity, occurrence, data)
			return err
		}
		err = scanRows(ctx, tx, req.Source.Connection.Driver, table, projected, key, m.Filter, side == 1 && req.action == "apply", func(r row) error {
			stagingErr = stageRow(r)
			return stagingErr
		})
		if err != nil {
			if stagingErr != nil {
				return nil, stagingErr
			}
			return nil, tableReadError{err}
		}
		if len(key) == 0 {
			if err := fingerprintKeyless(ctx, work, side, digest); err != nil {
				return nil, err
			}
		}
	}

	query := `
		SELECT source.row_key, target.value, source.value, 0 AS side, source.sequence AS sequence
		FROM staged source LEFT JOIN staged target ON target.side = 1 AND target.row_key = source.row_key
		WHERE source.side = 0
		UNION ALL
		SELECT target.row_key, target.value, NULL, 1, target.sequence FROM staged target
		WHERE target.side = 1 AND NOT EXISTS (
			SELECT 1 FROM staged source WHERE source.side = 0 AND source.row_key = target.row_key
		)
		ORDER BY side, sequence
	`
	if len(key) == 0 {
		query = keylessDiff
	}
	rows, err := work.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	insert, err := work.PrepareContext(ctx, "INSERT INTO changes(id, table_id, operation, row_key, value, search_text) VALUES (?, ?, ?, ?, ?, ?)")
	if err != nil {
		return nil, err
	}
	defer insert.Close()
	changed := make([]bool, len(projected))
	for rows.Next() {
		var key, beforeData, afterData []byte
		var side, sequence int
		if err := rows.Scan(&key, &beforeData, &afterData, &side, &sequence); err != nil {
			return nil, err
		}
		*id++
		item := change{ID: *id}
		if err := decodeRow(beforeData, &item.Before); err != nil {
			return nil, err
		}
		if err := decodeRow(afterData, &item.After); err != nil {
			return nil, err
		}
		switch {
		case beforeData == nil:
			item.Op = "insert"
		case afterData == nil:
			item.Op = "delete"
		case bytes.Equal(beforeData, afterData):
			item.Op, item.Before, beforeData = "same", nil, nil
		default:
			for i, value := range item.After {
				if !slices.Contains(diff.auditIndices, i) && !reflect.DeepEqual(item.Before[i], value) {
					item.Fields = append(item.Fields, i)
					changed[i] = true
				}
			}
			switch {
			case len(item.Fields) == 0:
				item.Op = "same"
			case len(diff.Key) == 0:
				return nil, errors.New("Two different rows produced the same content identity.")
			default:
				item.Op = "update"
			}
		}
		data, err := encodeChange(item, beforeData, afterData)
		if err != nil {
			return nil, err
		}
		var search string
		if req.action == "preview" {
			search = searchableValues(item)
		}
		if _, err := insert.ExecContext(ctx, item.ID, index, item.Op, key, data, search); err != nil {
			return nil, err
		}
		diff.Counts.add(item.Op)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for index, changed := range changed {
		if changed {
			diff.Changed = append(diff.Changed, index)
		}
	}
	if diff.Counts.Insert > 0 && len(required) > 0 {
		diff.Blocked["insert"] = fmt.Sprintf("Destination columns %s require values and have no default.", strings.Join(required, ", "))
	} else if diff.Counts.Insert > 0 && m.Filter != nil && !synced[m.Filter.Column] {
		diff.Blocked["insert"] = fmt.Sprintf("Include filter column %q so new rows fall within the sync scope.", m.Filter.Column)
	}
	if diff.Counts.Delete > 0 && len(key) == 0 && (len(diff.SkippedTarget) > 0 || len(diff.Omitted) > 0) {
		const query = `SELECT EXISTS (
			SELECT 1 FROM changes c WHERE c.table_id=? AND c.operation='delete'
			AND EXISTS (SELECT 1 FROM staged s WHERE s.side=1 AND s.row_key=c.row_key LIMIT 1 OFFSET 1)
		)`
		var ambiguous bool
		if err := work.QueryRowContext(ctx, query, index).Scan(&ambiguous); err != nil {
			return nil, err
		}
		if ambiguous {
			diff.Blocked["delete"] = "Multiple destination rows have the same compared values and no shared key."
		}
	}
	if _, err := work.ExecContext(ctx, "DELETE FROM staged"); err != nil {
		return nil, err
	}
	return diff, work.Commit()
}

func scanRows(ctx context.Context, tx *sql.Tx, driver, table string, cols []column, key []int, filter *RowFilter, lock bool, visit func(row) error) error {
	var names, values []string
	var types []string
	for _, c := range cols {
		if c.Generated {
			continue
		}
		name := ident(c.Name)
		names = append(names, name)
		types = append(types, strings.ToLower(c.Type))
		if driver == "sqlite" {
			name = "+" + name
		}
		values = append(values, name)
	}
	var order []string
	for _, i := range key {
		order = append(order, names[i])
	}
	where, args := filter.whereArgs()
	statement := "SELECT " + strings.Join(values, ",") + " FROM " + ident(table) + where
	if len(order) > 0 {
		statement += " ORDER BY " + strings.Join(order, ",")
	}
	if lock && driver == "mysql" {
		statement += " FOR UPDATE"
	}
	rows, err := tx.QueryContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	pointers := make([]any, len(names))
	for rows.Next() {
		current := make(row, len(names))
		for i := range current {
			pointers[i] = &current[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return err
		}
		for i, val := range current {
			switch val := val.(type) {
			case []byte:
				if driver == "mysql" && !strings.Contains(types[i], "binary") && !strings.Contains(types[i], "blob") && !strings.HasPrefix(types[i], "bit(") && utf8.Valid(val) {
					current[i] = string(val)
				}
			case string:
				if !utf8.ValidString(val) {
					current[i] = []byte(val)
				}
			}
		}
		for _, i := range key {
			if current[i] == nil {
				return errors.New("A row has a NULL value in its matching key.")
			}
		}
		if err := visit(current); err != nil {
			return err
		}
	}
	return rows.Err()
}

func rowKey(r row, key []int) []byte {
	var b bytes.Buffer
	for _, i := range key {
		value, ok := r[i].([]byte)
		if !ok {
			value, _ = json.Marshal(r[i])
		}
		fmt.Fprintf(&b, "%T:%d:", r[i], len(value))
		b.Write(value)
	}
	return b.Bytes()
}

func displayRow(values row) row {
	if values == nil {
		return nil
	}
	out := make(row, len(values))
	for i, value := range values {
		switch value := value.(type) {
		case nil:
			out[i] = nil
		case []byte:
			out[i] = "0x" + hex.EncodeToString(value)
		default:
			out[i] = fmt.Sprint(value)
		}
	}
	return out
}

func (p Preview) apply(ctx context.Context, tx *sql.Tx, req SyncRequest) (Counts, error) {
	selected, err := p.selection(req)
	if err != nil {
		return Counts{}, err
	}
	progress := Progress{Stage: "Applying changes", Tables: len(p.Tables)}
	req.report(progress)
	totals, err := p.walkChanges(ctx, p.store.db, selected, func(table *tableDiff, change change) error {
		var args []any
		statement := table.statement(change, func(value any) string {
			if blob, ok := value.([]byte); ok && blob == nil {
				value = []byte{}
			}
			args = append(args, value)
			return "?"
		})
		result, err := tx.ExecContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("expected one affected row, got %d", affected)
		}
		progress.Rows++
		if progress.Rows%500 == 0 {
			req.report(progress)
		}
		return nil
	})
	if err != nil {
		return Counts{}, err
	}

	req.report(Progress{Stage: "Verifying destination", Tables: len(p.Tables)})
	for _, table := range p.Tables {
		if table.Error != "" {
			continue
		}
		if err := p.verify(ctx, tx, req.Target, table, selected); err != nil {
			return Counts{}, err
		}
	}
	return totals, nil
}

func (p Preview) verify(ctx context.Context, targetTx *sql.Tx, target Endpoint, table *tableDiff, selected func(*tableDiff, change) bool) error {
	verify, err := p.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer verify.Rollback()
	insert, err := verify.PrepareContext(ctx, "INSERT INTO staged(side, sequence, row_key, occurrence, value) VALUES (0, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	expectedCount := 0
	err = visitChanges(ctx, verify, "SELECT value FROM changes WHERE table_id = ?", []any{table.index}, func(r change) error {
		values := r.Before
		if selected(table, r) {
			values = r.After
			if r.Op == "update" && len(table.auditIndices) > 0 {
				values = slices.Clone(values)
				for _, index := range table.auditIndices {
					values[index] = r.Before[index]
				}
			}
		} else if r.Op == "same" && values == nil {
			values = r.After
		}
		if values == nil {
			return nil
		}
		data, err := encodeRow(values)
		if err != nil {
			return err
		}
		expectedCount++
		_, err = insert.ExecContext(ctx, expectedCount, rowHash(data), expectedCount, data)
		return err
	})
	if err != nil {
		return err
	}
	cols, err := columns(ctx, targetTx, target, table.Target)
	if err != nil {
		return err
	}
	byName := map[string]column{}
	for _, c := range cols {
		byName[c.Name] = c
	}
	cols = cols[:0]
	for _, name := range table.Columns {
		cols = append(cols, byName[name])
	}
	lookup, err := verify.PrepareContext(ctx, `
		DELETE FROM staged WHERE side=0 AND row_key=?1 AND occurrence=(
			SELECT MIN(occurrence) FROM staged WHERE side=0 AND row_key=?1
		) RETURNING value
	`)
	if err != nil {
		return err
	}
	defer lookup.Close()
	actualCount := 0
	err = scanRows(ctx, targetTx, target.Connection.Driver, table.Target, cols, table.Key, table.Filter, true, func(row row) error {
		actualCount++
		data, err := encodeRow(row)
		if err != nil {
			return err
		}
		var expected []byte
		err = lookup.QueryRowContext(ctx, rowHash(data)).Scan(&expected)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !bytes.Equal(data, expected) {
			return fmt.Errorf("The values written to table %q differ from the preview.", table.Target)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if actualCount != expectedCount {
		return fmt.Errorf("The resulting row count in table %q differs from the preview.", table.Target)
	}
	// Rollback removes the temporary verification rows.
	return verify.Rollback()
}

func (p Preview) orderedTables() []*tableDiff {
	tables := map[string]*tableDiff{}
	for _, t := range p.Tables {
		tables[t.Target] = t
	}
	var result []*tableDiff
	seen := map[string]bool{}
	var visit func(*tableDiff)
	visit = func(t *tableDiff) {
		if t == nil || t.Error != "" || seen[t.Target] {
			return
		}
		seen[t.Target] = true
		for _, parent := range t.parents {
			visit(tables[parent])
		}
		result = append(result, t)
	}
	for _, t := range p.Tables {
		visit(t)
	}
	return result
}

func (p Preview) selection(req SyncRequest) (func(*tableDiff, change) bool, error) {
	if len(req.Operations) != len(p.Tables) {
		return nil, errors.New("Provide an operation selection for each compared table.")
	}
	excluded := exclusionSet(req.Excluded)
	operations := map[*tableDiff][]string{}
	for i, table := range p.Tables {
		operations[table] = req.Operations[i]
	}
	return func(table *tableDiff, row change) bool {
		return !excluded[row.ID] && slices.Contains(operations[table], row.Op)
	}, nil
}

func exclusionSet(ids []int) map[int]bool {
	excluded := make(map[int]bool, len(ids))
	for _, id := range ids {
		excluded[id] = true
	}
	return excluded
}

func (p Preview) walkChanges(ctx context.Context, db querier, selected func(*tableDiff, change) bool, run func(*tableDiff, change) error) (Counts, error) {
	var totals Counts
	ordered := p.orderedTables()
	for _, phase := range []struct {
		operation string
		keyless   bool
	}{{"delete", true}, {"insert", false}, {"update", false}, {"delete", false}} {
		operation := phase.operation
		for i := range ordered {
			if operation == "delete" {
				i = len(ordered) - i - 1
			}
			table := ordered[i]
			if operation == "delete" && (len(table.Key) == 0) != phase.keyless {
				continue
			}
			err := visitChanges(ctx, db, "SELECT value FROM changes WHERE table_id = ? AND operation = ? ORDER BY id",
				[]any{table.index, operation}, func(row change) error {
					if !selected(table, row) {
						return nil
					}
					if reason := table.Blocked[operation]; reason != "" {
						return errors.New(reason)
					}
					if phase.keyless && table.driver == "sqlite" && table.rowID == "" {
						return errors.New("No usable SQLite rowid alias is available to delete a single row.")
					}
					if table.cascade && operation != "insert" {
						return fmt.Errorf("foreign key cascade or SET rules could change rows outside the preview")
					}
					if err := run(table, row); err != nil {
						return err
					}
					totals.add(operation)
					return nil
				})
			if err != nil {
				return Counts{}, fmt.Errorf("Table %s, operation %s: %w", table.Target, operation, err)
			}
		}
	}
	if totals.Insert+totals.Update+totals.Delete == 0 {
		return Counts{}, errors.New("Select at least one change to apply.")
	}
	return totals, nil
}

func visitChanges(ctx context.Context, db querier, query string, args []any, visit func(change) error) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		var item change
		if err := rows.Scan(&data); err != nil {
			return err
		}
		if err := decodeChange(data, &item); err != nil {
			return err
		}
		if err := visit(item); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (d tableDiff) statement(c change, bind func(any) string) string {
	table := ident(d.Target)
	if c.Op == "delete" && len(d.Key) == 0 {
		return d.exactDelete(c.Before, bind)
	}
	if c.Op == "insert" {
		var names, values []string
		for i, name := range d.Columns {
			names = append(names, ident(name))
			values = append(values, bind(c.After[i]))
		}
		return "INSERT INTO " + table + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")"
	}
	var statement string
	if c.Op == "update" {
		var sets []string
		for _, i := range c.Fields {
			sets = append(sets, ident(d.Columns[i])+" = "+bind(c.After[i]))
		}
		for _, name := range d.autoAudit {
			column := ident(name)
			sets = append(sets, column+" = "+column)
		}
		statement = "UPDATE " + table + " SET " + strings.Join(sets, ", ")
	} else {
		statement = "DELETE FROM " + table
	}
	var keys []string
	for _, i := range d.Key {
		keys = append(keys, ident(d.Columns[i])+" = "+bind(c.Before[i]))
	}
	keys = append(keys, d.Filter.predicates(bind)...)
	return statement + " WHERE " + strings.Join(keys, " AND ")
}
