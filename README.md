# Relay

Relay is a local web app for synchronizing selected changes or replacing whole table contents from a source database. It works across databases on the same connection and across separate connections.

When two databases drift, **Data Sync** shows which rows it would insert, update, or delete. You can inspect the values side by side, choose which changes to apply, and review the SQL before the destination is modified. Use **Data Transfer** to refresh selected tables by replacing their data in one operation.

Relay is built in Go with Laravel Go and a browser interface using HTML, CSS, and JavaScript. [Laravel Go](https://github.com/laravel/go)

## Quick start

Install Go 1.27 or later and use a modern browser.

```sh
./scripts/dev
```

The script builds Relay, runs its migrations, and starts the local server. On first setup it also creates two SQLite demo connections. Select **Northstar · Source** and **Northstar · Staging** to try the workflow with sample data. [Open Relay locally](http://127.0.0.1:8765)

Data Sync, Data Transfer, and Connections have separate URLs. Refresh opens the current page, and the browser's Back and Forward buttons follow workspace navigation. [Data Sync](http://127.0.0.1:8765/data-sync) · [Data Transfer](http://127.0.0.1:8765/data-transfer) · [Connections](http://127.0.0.1:8765/connections)

After setup, you can start Relay from the project directory with `go run . serve`. The environment settings are listed in the example config. [Environment template](.env.example)

## Supported databases

| Database | Supported connections |
| --- | --- |
| MySQL / MariaDB | Two databases on the same connection or across two connections. The mapped tables must use InnoDB. |
| SQLite | Two existing database files. Use an absolute file path for each connection. Relay's own database (`database/relay.sqlite`) cannot be used as a connection. |

Both endpoints must use the same database family. Destination tables must already exist and can have different names. Relay compares shared column names with compatible types and lists omitted columns in **Row comparison**.

## How to sync

1. Use **New connection** to save a profile. Select the source and destination connections and databases.
2. Open **Configure tables** to set the mappings. Use **Search tables** to find source or destination tables. **Select all** includes all mapped rows when the search is empty. **Select shown** applies to the visible mappings during a search.
3. Use **Columns & filter** to select searchable columns or limit the row scope. A full-table comparison is the default. An enabled filter applies to both endpoints. A range includes **From** and excludes **Before**.
4. Click **Compare & preview**. Relay compares in the background and reports inserts, updates, deletes, and unchanged rows per table. A failed table shows its error while successful tables remain available for review.
5. Open a table to inspect its rows. Search across both sides of the active table, use **Changed columns only** to focus on updates, and scroll through the results in one grid per side. **Link horizontal scroll** keeps the grids aligned horizontally. Drag a column header edge to resize both sides. Double-click the edge to reset it. Hover over a row to highlight its counterpart.
6. Choose changes using the operation checkboxes in the header or by selecting individual tables and rows. **Selected changes only** brings matching tables and rows into view.
7. Open **Preview SQL**. Review, copy, or deselect individual statements. Click **Run sync** when the script is ready. Selected deletes require explicit confirmation.

**Presets** save connections, databases, mappings, selected columns, filters, and operation preferences. **Run history** records when a sync or transfer ran, its destination, its result, and the applied row counts.

Use **Remove** in **Connections** to remove a saved profile, including a demo profile. The associated database file stays on disk. Run `go run . relay:demo` to recreate the demo profiles.

## Data Transfer

Use **Data Transfer** to replace all rows in selected destination tables with the current source rows. Choose the source and destination, configure the table mappings, then open **Replace destination data**. Confirm the database and tables shown in the dialog to start the transfer. Empty source tables clear their destination tables.

Relay transfers shared columns with compatible types and uses destination defaults for omitted columns. The destination schema stays in place. All mapped tables are written in one transaction, and a transfer failure rolls back the writes. For a foreign key with `ON DELETE CASCADE`, `SET NULL`, or `SET DEFAULT`, include the dependent destination table in the same transfer. Relay clears the dependent table first and identifies any outside table or foreign key it cannot order safely. **Run history** shows the result and the numbers of rows copied and removed.

## How Relay compares and applies changes

- Relay matches rows using a shared primary key or a shared unique key on non-null columns. Composite keys are supported. When a shared key is unavailable, Relay compares the values in the selected columns and the number of times each row occurs.
- MySQL and MariaDB `TIMESTAMP` values are compared, displayed, and written in UTC. Relay preserves the destination's `created_at` and `updated_at` values during updates. Those audit values and their camelCase equivalents still transfer on insert. Other timestamps such as `deleted_at` remain part of the comparison.
- Relay checks the source and destination snapshots again before applying SQL. It verifies the destination results inside a transaction and rolls back if the verification fails.
- For omitted destination columns, inserts use the database defaults or generated values. Relay blocks an insert when a required omitted column has no default. A delete without a shared key can also be blocked if omitted destination columns make the matching rows ambiguous.
- Preview results are stored in temporary files. Relay loads visible rows as you scroll and expires a preview after 30 minutes without activity. Restarting Relay closes open previews, and Relay removes preview files left by a stopped or crashed process when it starts and every 10 minutes after that.

[Development notes and trade-offs](docs/DEVELOPMENT.md)

## Local storage and credentials

Relay binds to the loopback interface for local use. By default, it stores connection profiles, presets, and run history in `database/relay.sqlite`. Relay restricts this file and its SQLite `-wal` and `-shm` files to your user account (mode `0600`) every time it starts. Profile settings are encrypted with `APP_KEY`. Presets and run history are not encrypted and include host, database, and table names. On macOS, Relay stores MySQL and MariaDB passwords in macOS Keychain and records a credential reference with the profile. macOS builds use cgo and the system Security framework. On other platforms, passwords are encrypted with the rest of the profile. MySQL and MariaDB profiles can use verified TLS.

On macOS, `./scripts/dev` moves existing saved passwords to Keychain after running the app migrations. To migrate a copy of Relay started another way, stop the app and run `bin/relay relay:migrate-credentials`. Relay verifies each Keychain entry before clearing its original password from the profile. Earlier backups can still contain the old encrypted credentials. macOS may ask you to allow Relay to read an entry, including after a rebuild.

Comparison previews copy the compared rows, unencrypted, into `relay-preview-*` folders in the system temporary directory (`$TMPDIR` on macOS). Only your user account can open these folders. Relay deletes a folder when its preview closes or expires, and removes folders left by a stopped process. Folders created by earlier Relay builds are removed after they have been idle for an hour.

The repository ignores `.env`, local SQLite database files, build output, and storage. Keep the app key and your saved profiles private. Use the sample data when sharing screenshots or exported SQL. [Git ignore rules](.gitignore)

## Development

```sh
go test ./...
go vet ./...
```

[Changelog](CHANGELOG.md) · [Development notes](docs/DEVELOPMENT.md) · [Documentation workflow](AGENTS.md)
