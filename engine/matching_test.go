package engine

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCompareAndSyncWithoutPrimaryKey(t *testing.T) {
	source, sourceDB := fixture(t, "keyless-source.sqlite", "(1, 'unused')")
	target, targetDB := fixture(t, "keyless-target.sqlite", "(1, 'unused')")

	const ddl = `CREATE TABLE password_resets (email TEXT COLLATE NOCASE NOT NULL, token TEXT NOT NULL, created_at INTEGER);
		CREATE INDEX password_resets_email ON password_resets (email);`
	for _, db := range []*sql.DB{sourceDB, targetDB} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	const sourceRows = "('Alice','new',NULL), ('duplicate','shared',NULL), ('CASE','same',1)"
	const targetRows = "('Alice','old',NULL), ('duplicate','shared',NULL), ('duplicate','shared',NULL), ('CASE','same',1), ('case','same',1)"
	if _, err := sourceDB.Exec("INSERT INTO password_resets VALUES " + sourceRows); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec("INSERT INTO password_resets VALUES " + targetRows); err != nil {
		t.Fatal(err)
	}

	request := SyncRequest{
		Source: source, Target: target, Tables: []Mapping{{Source: "password_resets", Target: "password_resets"}},
		Operations: [][]string{{"insert", "delete"}},
	}
	preview, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if got, want := preview.Tables[0].Counts, (Counts{Insert: 1, Delete: 3, Same: 2}); got != want || len(preview.Tables[0].Key) != 0 {
		t.Fatalf("keyless preview = %+v, want %+v", got, want)
	}

	rows, err := preview.Page(t.Context(), 0, "delete", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Before[0] == "duplicate" {
			request.Excluded = append(request.Excluded, row.ID)
		}
	}
	script, err := preview.Review(t.Context(), "keyless", request)
	if err != nil {
		t.Fatal(err)
	}
	statements, err := script.Page(t.Context(), 0)
	if err != nil || len(statements) != 3 {
		t.Fatalf("preview statements = %v, err = %v", statements, err)
	}
	if !strings.Contains(statements[0].SQL, "LIMIT 1") {
		t.Fatalf("keyless delete is missing a one-row predicate: %s", statements[0].SQL)
	}

	// Moving rows physically must not change which exact matches are selected.
	if _, err := targetDB.Exec("CREATE TEMP TABLE old_rows AS SELECT * FROM password_resets; DELETE FROM password_resets; INSERT INTO password_resets SELECT * FROM old_rows ORDER BY rowid DESC"); err != nil {
		t.Fatal(err)
	}
	request.Fingerprint = preview.Fingerprint
	applied, err := Apply(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Counts{Insert: 1, Delete: 2}); applied != want {
		t.Fatalf("applied = %+v, want %+v", applied, want)
	}
	values, err := names(t.Context(), targetDB, "SELECT email || ':' || token FROM password_resets ORDER BY email COLLATE BINARY")
	want := []string{"Alice:new", "CASE:same", "duplicate:shared", "duplicate:shared"}
	if err != nil || !reflect.DeepEqual(values, want) {
		t.Fatalf("destination = %v, want %v, err = %v", values, want, err)
	}
}

func TestUsesSharedNonNullUniqueIndex(t *testing.T) {
	source, sourceDB := fixture(t, "unique-source.sqlite", "(1, 'unused')")
	target, targetDB := fixture(t, "unique-target.sqlite", "(1, 'unused')")
	for i, db := range []*sql.DB{sourceDB, targetDB} {
		query := fmt.Sprintf(`
			CREATE TABLE password_reset_tokens (email TEXT NOT NULL, token TEXT NOT NULL);
			CREATE UNIQUE INDEX email_index_%d ON password_reset_tokens (email);
			INSERT INTO password_reset_tokens VALUES ('test@example.net', '%d');
		`, i, i)
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	request := SyncRequest{
		Source: source, Target: target, Tables: []Mapping{{Source: "password_reset_tokens", Target: "password_reset_tokens"}},
		Operations: [][]string{{"update"}},
	}
	preview, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if got := preview.Tables[0]; !reflect.DeepEqual(got.Key, []int{0}) || got.Counts != (Counts{Update: 1}) {
		t.Fatalf("unique-key preview key = %v, counts = %+v", got.Key, got.Counts)
	}
	request.Fingerprint = preview.Fingerprint
	if _, err := Apply(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	var token string
	if err := targetDB.QueryRow("SELECT token FROM password_reset_tokens").Scan(&token); err != nil || token != "0" {
		t.Fatalf("destination token = %q, err = %v", token, err)
	}
}

func TestSharedColumnsPreserveDestinationOnlyValues(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'Updated'), (2, 'New')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'Old'), (3, 'Extra')")
	if _, err := sourceDB.Exec("ALTER TABLE items ADD COLUMN source_only TEXT DEFAULT 'ignore'"); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(`
		ALTER TABLE items ADD COLUMN target_only TEXT NOT NULL DEFAULT 'default';
		UPDATE items SET target_only = 'keep' WHERE id = 1;
	`); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{
		Source: source, Target: target, Tables: []Mapping{{Source: "items", Target: "items"}},
		Operations: [][]string{{"insert", "update"}},
	}
	preview, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	table := preview.Tables[0]
	if table.Error != "" || !reflect.DeepEqual(table.Key, []int{0}) ||
		!reflect.DeepEqual(table.SkippedSource, []string{"source_only"}) ||
		!reflect.DeepEqual(table.SkippedTarget, []string{"target_only"}) {
		t.Fatalf("unexpected comparison: %+v", table)
	}
	script, err := preview.Review(t.Context(), "shared", request)
	if err != nil {
		t.Fatal(err)
	}
	statements, err := script.Page(t.Context(), 0)
	if err != nil || len(statements) != 2 {
		t.Fatalf("unexpected script: %+v, %v", statements, err)
	}
	for _, statement := range statements {
		if strings.Contains(statement.SQL, "_only") {
			t.Fatalf("SQL includes a skipped column: %s", statement.SQL)
		}
	}
	counts, err := preview.Apply(t.Context(), request)
	if err != nil || counts != (Counts{Insert: 1, Update: 1}) {
		t.Fatalf("unexpected sync: %+v, %v", counts, err)
	}
	rows, err := names(t.Context(), targetDB, "SELECT label || ':' || target_only FROM items ORDER BY id")
	want := []string{"Updated:keep", "New:default", "Extra:default"}
	if err != nil || !reflect.DeepEqual(rows, want) {
		t.Fatalf("destination = %v, want %v, err = %v", rows, want, err)
	}
}

func TestDestinationOnlyRequiredColumnBlocksInsert(t *testing.T) {
	source, _ := fixture(t, "source.sqlite", "(1, 'Updated'), (2, 'New')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'Old')")
	if _, err := targetDB.Exec(`
		DROP TABLE items;
		CREATE TABLE items (label TEXT, required_value TEXT NOT NULL, id INTEGER PRIMARY KEY);
		INSERT INTO items VALUES ('Old', 'keep', 1);
	`); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{
		Source: source, Target: target, Tables: []Mapping{{Source: "items", Target: "items"}},
		Operations: [][]string{{"insert"}},
	}
	preview, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if got := preview.Tables[0]; got.Error != "" || got.Counts.Update != 1 || got.Blocked["insert"] == "" {
		t.Fatalf("unexpected comparison: %+v", got)
	}
	if _, err := preview.Review(t.Context(), "blocked", request); err == nil || !strings.Contains(err.Error(), "required_value") {
		t.Fatalf("expected INSERT to be blocked, got %v", err)
	}
	request.Operations = [][]string{{"update"}}
	counts, err := preview.Apply(t.Context(), request)
	if err != nil || counts != (Counts{Update: 1}) {
		t.Fatalf("expected UPDATE to work, got %+v, %v", counts, err)
	}
}

func TestProjectedDuplicateBlocksAmbiguousDelete(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'unused')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'unused')")
	if _, err := sourceDB.Exec(`
		CREATE TABLE refs (reference TEXT);
		INSERT INTO refs VALUES ('same'), ('new');
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(`
		CREATE TABLE refs (reference TEXT, local_id INTEGER PRIMARY KEY) STRICT;
		INSERT INTO refs VALUES ('same', 10), ('same', 11);
	`); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{
		Source: source, Target: target, Tables: []Mapping{{Source: "refs", Target: "refs"}},
		Operations: [][]string{{"delete"}},
	}
	preview, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if got := preview.Tables[0]; got.Error != "" || got.Counts.Delete != 1 || got.Blocked["delete"] == "" || got.Blocked["insert"] != "" {
		t.Fatalf("unexpected comparison: %+v", got)
	}
	if _, err := preview.Review(t.Context(), "ambiguous", request); err == nil {
		t.Fatal("expected DELETE to be blocked")
	}
	request.Operations = [][]string{{"insert"}}
	counts, err := preview.Apply(t.Context(), request)
	if err != nil || counts != (Counts{Insert: 1}) {
		t.Fatalf("expected INSERT to work, got %+v, %v", counts, err)
	}
}
