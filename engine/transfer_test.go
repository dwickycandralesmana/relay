package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestTransferReplacesRowsInForeignKeyOrder(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'Source')")
	target, targetDB := fixture(t, "target.sqlite", "(1, 'Old'), (2, 'Destination only')")
	const ddl = `
		CREATE TABLE records (id INTEGER PRIMARY KEY, item_id INTEGER NOT NULL REFERENCES ITEMS(id) ON DELETE CASCADE, label TEXT);
		CREATE TABLE to_clear (id INTEGER PRIMARY KEY);
	`
	if _, err := sourceDB.Exec(ddl + "INSERT INTO records VALUES (1, 1, 'Source record')"); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(ddl + "INSERT INTO records VALUES (1, 2, 'Destination only'); INSERT INTO to_clear VALUES (1)"); err != nil {
		t.Fatal(err)
	}

	result, err := Transfer(t.Context(), SyncRequest{
		Source: source, Target: target,
		Tables: []Mapping{
			{Source: "records", Target: "records"},
			{Source: "items", Target: "items"},
			{Source: "to_clear", Target: "to_clear"},
		},
	})
	if err != nil || result != (Counts{Insert: 2, Delete: 4}) {
		t.Fatalf("unexpected transfer result: %+v, %v", result, err)
	}
	checkItems(t, targetDB, []string{"Source"})
	records, err := names(t.Context(), targetDB, "SELECT label FROM records")
	if err != nil || !reflect.DeepEqual(records, []string{"Source record"}) {
		t.Fatalf("destination records = %v, %v", records, err)
	}
	var count int
	if err := targetDB.QueryRow("SELECT count(*) FROM to_clear").Scan(&count); err != nil || count != 0 {
		t.Fatalf("destination to_clear has %d rows, %v", count, err)
	}
}

func TestTransferRejectsCascadeToUnmappedTable(t *testing.T) {
	source, _ := fixture(t, "source.sqlite", "(1, 'Source')")
	target, targetDB := fixture(t, "target.sqlite", "(2, 'Retained')")
	if _, err := targetDB.Exec(`
		CREATE TABLE records (id INTEGER PRIMARY KEY, item_id INTEGER REFERENCES items(id) ON DELETE SET NULL);
		INSERT INTO records VALUES (1, 2);
	`); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{Source: source, Target: target, Tables: []Mapping{{Source: "items", Target: "items"}}}
	_, err := Transfer(t.Context(), request)
	if err == nil || !strings.Contains(err.Error(), `Include destination table "records"`) {
		t.Fatalf("expected a transfer error identifying the unmapped table, got %v", err)
	}
	checkItems(t, targetDB, []string{"Retained"})
	var itemID int
	if err := targetDB.QueryRow("SELECT item_id FROM records WHERE id=1").Scan(&itemID); err != nil || itemID != 2 {
		t.Fatalf("the unmapped record references item %d, %v", itemID, err)
	}
}

func TestTransferAllowsForeignKeyWithUpdateCascadeOnly(t *testing.T) {
	source, _ := fixture(t, "source.sqlite", "(1, 'Source')")
	target, targetDB := fixture(t, "target.sqlite", "(2, 'Old')")
	if _, err := targetDB.Exec("CREATE TABLE records (item_id INTEGER REFERENCES items(id) ON UPDATE CASCADE)"); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{Source: source, Target: target, Tables: []Mapping{{Source: "items", Target: "items"}}}
	result, err := Transfer(t.Context(), request)
	if err != nil || result != (Counts{Insert: 1, Delete: 1}) {
		t.Fatalf("unexpected transfer result: %+v, %v", result, err)
	}
	checkItems(t, targetDB, []string{"Source"})
}

func TestTransferRollsBackEveryTableWhenCopyFails(t *testing.T) {
	source, sourceDB := fixture(t, "source.sqlite", "(1, 'New')")
	target, targetDB := fixture(t, "target.sqlite", "(3, 'Retained')")
	if _, err := sourceDB.Exec("CREATE TABLE secondary (id INTEGER PRIMARY KEY, label TEXT); INSERT INTO secondary VALUES (1, 'Rejected')"); err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec("CREATE TABLE secondary (id INTEGER PRIMARY KEY, label TEXT CHECK (label <> 'Rejected')); INSERT INTO secondary VALUES (2, 'Retained')"); err != nil {
		t.Fatal(err)
	}
	request := SyncRequest{Source: source, Target: target, Tables: []Mapping{
		{Source: "items", Target: "items"},
		{Source: "secondary", Target: "secondary"},
	}}
	if _, err := Transfer(t.Context(), request); err == nil {
		t.Fatal("expected transfer to fail")
	}
	checkItems(t, targetDB, []string{"Retained"})
	values, err := names(t.Context(), targetDB, "SELECT label FROM secondary")
	if err != nil || !reflect.DeepEqual(values, []string{"Retained"}) {
		t.Fatalf("destination secondary = %v, %v", values, err)
	}
}
