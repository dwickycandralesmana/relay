package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestAuditTimestampsApplyOnlyOnInsert(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'unused')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'unused')")
	const ddl = `CREATE TABLE bookings (
		id INTEGER PRIMARY KEY, status TEXT, created_at TEXT NOT NULL,
		updatedAt TEXT NOT NULL, deleted_at TEXT, scheduled_at TEXT NOT NULL
	);`
	if _, err := sourceDB.Exec(ddl + `INSERT INTO bookings VALUES
		(1, 'open', 'created-source', 'updated-source', NULL, 'scheduled'),
		(2, 'open', 'created-source', 'updated-source', 'soft-deleted', 'rescheduled'),
		(3, 'new', 'created-insert', 'updated-insert', NULL, 'scheduled');`); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(ddl + `INSERT INTO bookings VALUES
		(1, 'open', 'created-target', 'updated-target', NULL, 'scheduled'),
		(2, 'open', 'created-target', 'updated-target', NULL, 'scheduled');`); err != nil {
		t.Fatal(err)
	}
	req := SyncRequest{
		Source: source, Target: target,
		Tables:     []Mapping{{Source: "bookings", Target: "bookings"}},
		Operations: [][]string{{"insert", "update"}},
	}
	preview, err := Compare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	table := preview.Tables[0]
	if table.Counts != (Counts{Same: 1, Update: 1, Insert: 1}) ||
		!reflect.DeepEqual(table.AuditColumns, []string{"created_at", "updatedAt"}) {
		t.Fatalf("unexpected preview: %+v", table)
	}
	same, err := preview.Page(t.Context(), 0, "same", 0)
	if err != nil || len(same) != 1 || same[0].Before[2] != "created-target" || same[0].After[2] != "created-source" {
		t.Fatalf("same row should show each stored value: %+v, %v", same, err)
	}
	script, err := preview.Review(t.Context(), "audit-matching", req)
	if err != nil {
		t.Fatal(err)
	}
	statements, err := script.Page(t.Context(), 0)
	if err != nil || len(statements) != 2 {
		t.Fatalf("unexpected SQL: %+v, %v", statements, err)
	}
	if !strings.Contains(statements[0].SQL, "'created-insert', 'updated-insert'") ||
		strings.Contains(statements[1].SQL, "created_at") || strings.Contains(statements[1].SQL, "updatedAt") ||
		!strings.Contains(statements[1].SQL, "`deleted_at` = 'soft-deleted'") ||
		!strings.Contains(statements[1].SQL, "`scheduled_at` = 'rescheduled'") {
		t.Fatalf("unexpected insert and update SQL: %+v", statements)
	}
	if _, err := preview.Apply(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	rows, err := names(t.Context(), targetDB, `
		SELECT created_at || ':' || updatedAt || ':' || COALESCE(deleted_at, '-') || ':' || scheduled_at
		FROM bookings ORDER BY id`)
	want := []string{"created-target:updated-target:-:scheduled", "created-target:updated-target:soft-deleted:rescheduled", "created-insert:updated-insert:-:scheduled"}
	if err != nil || !reflect.DeepEqual(rows, want) {
		t.Fatalf("destination = %v, want %v, err = %v", rows, want, err)
	}
}

func TestKeylessAuditTimestampsKeepMatchedDestinationRows(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'unused')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'unused')")
	const ddl = "CREATE TABLE tasks (name TEXT NOT NULL, created_at TEXT NOT NULL);"
	if _, err := sourceDB.Exec(ddl + "INSERT INTO tasks VALUES ('keep', 'source-1'), ('keep', 'source-2'), ('add', 'source-3')"); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(ddl + "INSERT INTO tasks VALUES ('keep', 'target-1'), ('remove', 'target-2'), ('keep', 'target-3')"); err != nil {
		t.Fatal(err)
	}
	req := SyncRequest{
		Source: source, Target: target,
		Tables:     []Mapping{{Source: "tasks", Target: "tasks"}},
		Operations: [][]string{{"insert", "delete"}},
	}
	preview, err := Compare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if counts := preview.Tables[0].Counts; counts != (Counts{Same: 2, Insert: 1, Delete: 1}) {
		t.Fatalf("keyless comparison = %+v", counts)
	}
	if _, err := preview.Apply(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	rows, err := names(t.Context(), targetDB, "SELECT created_at FROM tasks ORDER BY created_at")
	if err != nil || !reflect.DeepEqual(rows, []string{"source-3", "target-1", "target-3"}) {
		t.Fatalf("keyless destination = %v, err = %v", rows, err)
	}
}
