package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestScopedColumnSelectionAndSQL(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'Changed'), (3, 'New'), (8, 'Outside source')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'Old'), (2, 'Extra'), (9, 'Outside destination')")
	if _, err := sourceDB.Exec("ALTER TABLE items ADD COLUMN detail TEXT DEFAULT 'source'"); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec("ALTER TABLE items ADD COLUMN detail TEXT DEFAULT 'destination'"); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{
		Source: source, Target: target,
		Tables: []Mapping{{
			Source: "items", Target: "items", Columns: []string{"label"},
			Filter: &RowFilter{Column: "id", Mode: "range", From: "1", Before: "5"},
		}},
		Operations: [][]string{{"insert", "update", "delete"}},
	}
	preview, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	table := preview.Tables[0]
	if table.Counts != (Counts{Insert: 1, Update: 1, Delete: 1}) ||
		!reflect.DeepEqual(table.Columns, []string{"id", "label"}) ||
		!reflect.DeepEqual(table.Changed, []int{1}) || !reflect.DeepEqual(table.Omitted, []string{"detail"}) {
		t.Fatalf("unexpected preview: %+v", table)
	}
	review, err := preview.Review(t.Context(), "scoped", request)
	if err != nil {
		t.Fatal(err)
	}
	script, err := review.Page(t.Context(), 0)
	if err != nil || len(script) != 3 {
		t.Fatalf("unexpected script: %+v, %v", script, err)
	}
	for _, statement := range script {
		if strings.Contains(statement.SQL, "detail") {
			t.Fatalf("SQL includes omitted column: %s", statement.SQL)
		}
		if statement.Operation != "insert" && !strings.Contains(statement.SQL, "`id` < '5'") {
			t.Fatalf("SQL is missing scope: %s", statement.SQL)
		}
	}
	counts, err := preview.Apply(t.Context(), request)
	if err != nil || counts != (Counts{Insert: 1, Update: 1, Delete: 1}) {
		t.Fatalf("unexpected applied counts: %+v, %v", counts, err)
	}
	checkItems(t, targetDB, []string{"Changed", "New", "Outside destination"})
	rows, err := names(t.Context(), targetDB, "SELECT detail FROM items ORDER BY id")
	if err != nil || !reflect.DeepEqual(rows, []string{"destination", "destination", "destination"}) {
		t.Fatalf("unselected column values = %v, %v", rows, err)
	}
}

func TestPreviewWindowSearchMatchesBothSidesBeyondFirstRows(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'First')")
	target, _ := fixture(t, "target.sqlite", "(1, 'First'), (150, 'Éarly value')")
	if _, err := sourceDB.Exec(`
		WITH RECURSIVE ids(id) AS (SELECT 2 UNION ALL SELECT id+1 FROM ids WHERE id < 150)
		INSERT INTO items SELECT id, 'Item ' || id FROM ids;
	`); err != nil {
		t.Fatal(err)
	}
	preview, err := Compare(t.Context(), SyncRequest{
		Source: source, Target: target, Tables: []Mapping{{Source: "items", Target: "items"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()

	window, err := preview.Window(t.Context(), RowWindowQuery{Filter: "all", Offset: 120, Limit: 30, Count: true})
	if err != nil || window.Total != 150 || len(window.Rows) != 30 || window.Rows[29].After[0] != "150" {
		t.Fatalf("unexpected window at offset 120: %+v, %v", window, err)
	}
	for _, search := range []string{"éARLY", "Item 150"} {
		window, err := preview.Window(t.Context(), RowWindowQuery{Filter: "update", Search: search, Limit: 12, Count: true})
		if err != nil || window.Total != 1 || len(window.Rows) != 1 || window.Rows[0].After[0] != "150" {
			t.Fatalf("search %q = %+v, %v", search, window, err)
		}
	}
}

func TestScopedKeylessDeleteMatchesOnlyRowsInScope(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'unused')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'unused')")
	const ddl = "CREATE TABLE refs (label TEXT, branch INTEGER);"
	if _, err := sourceDB.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(ddl + "INSERT INTO refs VALUES ('same', 1), ('same', 2)"); err != nil {
		t.Fatal(err)
	}
	req := SyncRequest{
		Source: source, Target: target, Operations: [][]string{{"delete"}},
		Tables: []Mapping{{
			Source: "refs", Target: "refs", Columns: []string{"label"},
			Filter: &RowFilter{Column: "branch", Mode: "equals", Value: "2"},
		}},
	}
	preview, err := Compare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	counts, err := preview.Apply(t.Context(), req)
	if err != nil || counts != (Counts{Delete: 1}) {
		t.Fatalf("unexpected result: %+v, %v", counts, err)
	}
	values, err := names(t.Context(), targetDB, "SELECT CAST(branch AS TEXT) FROM refs")
	if err != nil || !reflect.DeepEqual(values, []string{"1"}) {
		t.Fatalf("out-of-scope row was changed, got %v, %v", values, err)
	}
}
