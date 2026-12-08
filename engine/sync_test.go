package engine

import (
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSQLiteSelectiveSync(t *testing.T) {
	source, _ := fixture(t, "source.sqlite", "(1, 'Updated'), (2, 'New'), (4, 'Same')")
	target, database := fixture(t, "target.sqlite", "(1, 'Old'), (3, 'Extra'), (4, 'Same')")
	request := SyncRequest{
		Source: source, Target: target,
		Tables: []Mapping{{Source: "items", Target: "items"}},
	}

	diff, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := diff.Tables[0].Counts, (Counts{Insert: 1, Update: 1, Delete: 1, Same: 1}); got != want {
		t.Fatalf("preview counts = %+v, want %+v", got, want)
	}
	defer diff.Close()
	page, err := diff.Page(t.Context(), 0, "all", 0)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"op":"delete","before":["3","Extra"],"after":null`) ||
		!strings.Contains(string(body), `"op":"insert","before":null,"after":["2","New"]`) {
		t.Fatalf("missing row sides should be JSON null: %s", body)
	}

	request.Fingerprint = diff.Fingerprint
	request.Operations = [][]string{{"insert", "update"}}
	review, err := diff.Review(t.Context(), "test-script", request)
	if err != nil {
		t.Fatal(err)
	}
	checkItems(t, database, []string{"Old", "Extra", "Same"})
	wantSQL := []string{
		"INSERT INTO `items` (`id`, `label`) VALUES (2, 'New');",
		"UPDATE `items` SET `label` = 'Updated' WHERE `id` = 1;",
	}
	var statements []string
	scriptPage, err := review.Page(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range scriptPage {
		statements = append(statements, statement.SQL)
	}
	if !reflect.DeepEqual(statements, wantSQL) {
		t.Fatalf("SQL preview = %q, want %q", statements, wantSQL)
	}

	_, copy := fixture(t, "copy.sqlite", "(1, 'Old'), (3, 'Extra'), (4, 'Same')")
	lines := append(append([]string{}, review.Begin...), statements...)
	if _, err := copy.Exec(strings.Join(append(lines, review.End), "\n")); err != nil {
		t.Fatal(err)
	}
	checkItems(t, copy, []string{"Updated", "New", "Extra", "Same"})

	applied, err := Apply(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Counts{Insert: 1, Update: 1}); applied != want {
		t.Fatalf("applied = %+v, want %+v", applied, want)
	}
	checkItems(t, database, []string{"Updated", "New", "Extra", "Same"})

	request.Operations = [][]string{{"delete"}}
	if _, err := Apply(t.Context(), request); !errors.Is(err, ErrStale) {
		t.Fatalf("apply with stale snapshot returned %v", err)
	}
	checkItems(t, database, []string{"Updated", "New", "Extra", "Same"})
}

func TestApplySkipsFailedTableAndPreservesReviewedRowIDs(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'Updated'), (2, 'New')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'Old')")
	if _, err := sourceDB.Exec("CREATE TABLE missing (id INTEGER PRIMARY KEY); INSERT INTO missing VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{
		Source: source, Target: target,
		Tables:     []Mapping{{Source: "missing", Target: "missing"}, {Source: "items", Target: "items"}},
		Operations: [][]string{{"insert"}, {"insert", "update"}},
	}
	preview, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if len(preview.Tables) != 2 || preview.Tables[0].Error == "" || preview.Tables[1].Counts.Update != 1 {
		t.Fatalf("unexpected comparison: %+v", preview.Tables)
	}
	script, err := preview.Review(t.Context(), "partial", request)
	if err != nil {
		t.Fatal(err)
	}
	statements, err := script.Page(t.Context(), 0)
	if err != nil || len(statements) != 2 || statements[0].Operation != "insert" {
		t.Fatalf("unexpected script: %+v, %v", statements, err)
	}

	if _, err := targetDB.Exec("CREATE TABLE missing (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	request.Excluded = []int{statements[0].ID}
	counts, err := preview.Apply(t.Context(), request)
	if err != nil || counts != (Counts{Update: 1}) {
		t.Fatalf("unexpected result: %+v, %v", counts, err)
	}
	checkItems(t, targetDB, []string{"Updated"})
	var count int
	if err := targetDB.QueryRow("SELECT COUNT(*) FROM missing").Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed table received rows: %d, %v", count, err)
	}
}

func TestLargePreviewAndScriptStayPageable(t *testing.T) {
	const total = 12001
	source, sourceDB := fixture(t, "large-source.sqlite", "(1, 'temporary')")
	target, targetDB := fixture(t, "large-target.sqlite", "(1, 'temporary')")
	if _, err := sourceDB.Exec(`
		DELETE FROM items;
		WITH RECURSIVE sequence(id) AS (SELECT 1 UNION ALL SELECT id + 1 FROM sequence WHERE id < ?)
		INSERT INTO items (id, label) SELECT id, printf('%02300d', id) FROM sequence
	`, total); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec("DELETE FROM items"); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{
		Source: source, Target: target, Tables: []Mapping{{Source: "items", Target: "items"}},
		Operations: [][]string{{"insert"}},
	}
	for i := 0; i < 11; i++ {
		name := fmt.Sprintf("items_%d", i)
		for _, database := range []*sql.DB{sourceDB, targetDB} {
			if _, err := database.Exec("CREATE TABLE " + ident(name) + " (id INTEGER PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
		}
		request.Tables = append(request.Tables, Mapping{Source: name, Target: name})
		request.Operations = append(request.Operations, []string{})
	}
	diff, err := Compare(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer diff.Close()
	if len(diff.Tables) != 12 || diff.Tables[0].Counts.Insert != total {
		t.Fatalf("preview has %d tables and %d inserts", len(diff.Tables), diff.Tables[0].Counts.Insert)
	}
	rows, err := diff.Page(t.Context(), 0, "insert", total-1)
	if err != nil || len(rows) != 1 || rows[0].After[0] != "12001" {
		t.Fatalf("last row = %v, err = %v", rows, err)
	}
	selected, err := diff.SelectedPage(t.Context(), 0, 1, []string{"insert"}, []int{1, 3})
	if err != nil || len(selected) != 12 || selected[0].ID != 4 {
		t.Fatalf("selected page = %v, err = %v", selected, err)
	}
	selected, err = diff.SelectedPage(t.Context(), 0, 0, []string{"update"}, nil)
	if err != nil || len(selected) != 0 {
		t.Fatalf("update-only page = %v, err = %v", selected, err)
	}
	script, err := diff.Review(t.Context(), "large-test", request)
	if err != nil {
		t.Fatal(err)
	}
	rowsSQL, err := script.Page(t.Context(), total-1)
	if err != nil || script.Total != total || len(rowsSQL) != 1 || rowsSQL[0].ID != total {
		t.Fatalf("last statement = %v, total = %d, err = %v", rowsSQL, script.Total, err)
	}
	if err := script.Write(t.Context(), io.Discard, []int{1, total}); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, name, values string) (Endpoint, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT NOT NULL); INSERT INTO items VALUES " + values); err != nil {
		t.Fatal(err)
	}
	return Endpoint{Connection: Connection{Driver: "sqlite", Path: path}, Database: name}, db
}

func checkItems(t *testing.T, db *sql.DB, want []string) {
	t.Helper()
	got, err := names(t.Context(), db, "SELECT label FROM items ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("destination values = %v, want %v", got, want)
	}
}
