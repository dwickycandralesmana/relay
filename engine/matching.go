package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

func sharedColumns(source, target []column) ([]column, error) {
	destination := make(map[string]column, len(target))
	for _, c := range target {
		destination[c.Name] = c
	}
	var shared []column
	for _, c := range source {
		other, exists := destination[c.Name]
		if !exists || c.Generated || other.Generated {
			continue
		}
		if c.Type != other.Type {
			return nil, fmt.Errorf("Column %q has type %s in the source and %s in the destination.", c.Name, c.Type, other.Type)
		}
		shared = append(shared, c)
	}
	if len(shared) == 0 {
		return nil, errors.New("The tables have no shared columns that can be synced.")
	}
	return shared, nil
}

func keyPositions(shared []column, names []string) []int {
	var positions []int
	for index, c := range shared {
		if slices.Contains(names, c.Name) {
			positions = append(positions, index)
		}
	}
	if len(positions) == len(names) {
		return positions
	}
	return nil
}

func primaryColumns(columns []column) []string {
	var names []string
	for _, c := range columns {
		if c.Primary > 0 {
			names = append(names, c.Name)
		}
	}
	slices.Sort(names)
	return names
}

// Only a complete key declared unique on both sides can identify updates.
func matchKey(ctx context.Context, req SyncRequest, mapping Mapping, sourceTx, targetTx *sql.Tx, source, target, shared []column) ([]int, error) {
	leftPrimary, rightPrimary := primaryColumns(source), primaryColumns(target)
	if slices.Equal(leftPrimary, rightPrimary) {
		if key := keyPositions(shared, leftPrimary); len(key) > 0 {
			return key, nil
		}
	}
	left, err := uniqueKeys(ctx, sourceTx, req.Source, mapping.Source)
	if err != nil {
		return nil, err
	}
	if len(keyPositions(shared, leftPrimary)) > 0 {
		left = append(left, leftPrimary)
	}
	if len(left) == 0 {
		return nil, nil
	}
	right, err := uniqueKeys(ctx, targetTx, req.Target, mapping.Target)
	if err != nil {
		return nil, err
	}
	if len(keyPositions(shared, rightPrimary)) > 0 {
		right = append(right, rightPrimary)
	}
	for _, candidate := range left {
		if !slices.ContainsFunc(right, func(other []string) bool { return slices.Equal(candidate, other) }) {
			continue
		}
		if match := keyPositions(shared, candidate); len(match) > 0 {
			return match, nil
		}
	}
	return nil, nil
}

func uniqueKeys(ctx context.Context, tx *sql.Tx, endpoint Endpoint, table string) ([][]string, error) {
	var rows *sql.Rows
	var err error
	if endpoint.Connection.Driver == "mysql" {
		rows, err = tx.QueryContext(ctx, `
			SELECT s.INDEX_NAME, s.COLUMN_NAME, COALESCE(s.SUB_PART IS NULL AND c.IS_NULLABLE = 'NO', 0)
			FROM information_schema.STATISTICS s
			LEFT JOIN information_schema.COLUMNS c ON c.TABLE_SCHEMA=s.TABLE_SCHEMA AND c.TABLE_NAME=s.TABLE_NAME AND c.COLUMN_NAME=s.COLUMN_NAME
			WHERE BINARY s.TABLE_SCHEMA=? AND BINARY s.TABLE_NAME=? AND s.NON_UNIQUE=0 AND s.INDEX_NAME <> 'PRIMARY'
			ORDER BY s.INDEX_NAME, s.SEQ_IN_INDEX
		`, endpoint.Database, table)
	} else {
		rows, err = tx.QueryContext(ctx, `
			SELECT i.name, k.name, COALESCE(c."notnull", 0)
			FROM pragma_index_list(?) i JOIN pragma_index_xinfo(i.name) k
			LEFT JOIN pragma_table_xinfo(?) c ON c.cid=k.cid
			WHERE i."unique"=1 AND i.partial=0 AND i.origin <> 'pk' AND k."key"=1
			ORDER BY i.name, k.seqno
		`, table, table)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	indexes := map[string][]string{}
	rejected := map[string]bool{}
	var names []string
	for rows.Next() {
		var index string
		var name sql.NullString
		var usable bool
		if err := rows.Scan(&index, &name, &usable); err != nil {
			return nil, err
		}
		if _, seen := indexes[index]; !seen {
			names = append(names, index)
		}
		indexes[index] = append(indexes[index], name.String)
		rejected[index] = rejected[index] || !usable || !name.Valid
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var keys [][]string
	for _, name := range names {
		if !rejected[name] {
			key := indexes[name]
			slices.Sort(key)
			keys = append(keys, key)
		}
	}
	slices.SortStableFunc(keys, func(a, b []string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return slices.Compare(a, b)
	})
	return keys, nil
}

func isAuditTimestamp(name string) bool {
	switch strings.ToLower(name) {
	case "created_at", "createdat", "updated_at", "updatedat":
		return true
	default:
		return false
	}
}

func (d tableDiff) identity(r row, data []byte) ([]byte, error) {
	if len(d.Key) > 0 {
		return rowKey(r, d.Key), nil
	}
	if len(d.AuditColumns) > 0 {
		values := slices.Clone(r)
		for _, index := range d.auditIndices {
			values[index] = nil
		}
		var err error
		data, err = encodeRow(values)
		if err != nil {
			return nil, err
		}
	}
	return rowHash(data), nil
}

func rowHash(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

func sqliteRowID(cols []column) string {
	for _, candidate := range []string{"rowid", "_rowid_", "oid"} {
		if !slices.ContainsFunc(cols, func(col column) bool {
			return strings.EqualFold(col.Name, candidate)
		}) {
			return candidate
		}
	}
	return ""
}

// Hash the multiset in a fixed order so changing physical row order cannot
// change preview IDs or make a valid preview stale.
func fingerprintKeyless(ctx context.Context, tx *sql.Tx, side int, digest *json.Encoder) error {
	rows, err := tx.QueryContext(ctx, "SELECT value FROM staged WHERE side=? ORDER BY row_key, value, occurrence", side)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return err
		}
		if err := digest.Encode(data); err != nil {
			return err
		}
	}
	return rows.Err()
}

const keylessDiff = `
	WITH numbered AS MATERIALIZED (
		SELECT side, row_key, occurrence,
			ROW_NUMBER() OVER (PARTITION BY side, row_key ORDER BY value, occurrence) AS n
		FROM staged
	)
	SELECT l.row_key AS match_key, dst.value, src.value, 0 AS side, l.n AS occurrence
	FROM numbered l
	JOIN staged src ON src.side=0 AND src.row_key=l.row_key AND src.occurrence=l.occurrence
	LEFT JOIN numbered r ON r.side=1 AND r.row_key=l.row_key AND r.n=l.n
	LEFT JOIN staged dst ON dst.side=1 AND dst.row_key=r.row_key AND dst.occurrence=r.occurrence
	WHERE l.side=0
	UNION ALL
	SELECT r.row_key, dst.value, NULL, 1, r.n
	FROM numbered r
	JOIN staged dst ON dst.side=1 AND dst.row_key=r.row_key AND dst.occurrence=r.occurrence
	WHERE r.side=1 AND NOT EXISTS (
		SELECT 1 FROM numbered l WHERE l.side=0 AND l.row_key=r.row_key AND l.n=r.n
	)
	ORDER BY side, match_key, occurrence
`

func (d tableDiff) exactDelete(before row, bind func(any) string) string {
	table := ident(d.Target)
	predicates := make([]string, 0, len(d.Columns))
	for i, name := range d.Columns {
		c := ident(name)
		value := before[i]
		if value == nil {
			predicates = append(predicates, c+" IS NULL")
			continue
		}
		placeholder := bind(value)
		if d.driver == "mysql" {
			switch value.(type) {
			case string:
				predicates = append(predicates, "CAST(CONVERT("+c+" USING utf8mb4) AS BINARY) <=> CAST("+placeholder+" AS BINARY)")
			case []byte:
				predicates = append(predicates, "CAST("+c+" AS BINARY) <=> CAST("+placeholder+" AS BINARY)")
			default:
				predicates = append(predicates, c+" <=> "+placeholder)
			}
			continue
		}
		predicates = append(predicates, fmt.Sprintf("typeof(%s) = '%s' AND +%s COLLATE BINARY IS %s", c, sqliteStorageType(value), c, placeholder))
	}
	predicates = append(predicates, d.Filter.predicates(bind)...)
	where := strings.Join(predicates, " AND ")
	if d.driver == "mysql" {
		return "DELETE FROM " + table + " WHERE " + where + " LIMIT 1"
	}
	rowID := ident(d.rowID)
	return "DELETE FROM " + table + " WHERE " + rowID + " = (SELECT " + rowID +
		" FROM " + table + " WHERE " + where + " ORDER BY " + rowID + " LIMIT 1)"
}

func sqliteStorageType(value any) string {
	switch value.(type) {
	case string:
		return "text"
	case []byte:
		return "blob"
	case float32, float64:
		return "real"
	default:
		return "integer"
	}
}
