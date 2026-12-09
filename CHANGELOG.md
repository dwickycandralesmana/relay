# Changelog

## Unreleased

### Application and connections

- Built a local, one-way data sync application with Go and Laravel Go for MySQL, MariaDB, and SQLite.
- Added source and destination selection across databases on one connection or across separate connections. Connection, database, and table dropdowns support search.
- Added connection testing and profile management with encrypted saved settings and optional verified TLS for MySQL and MariaDB.
- Added SQLite demo data for first setup. Saved profiles, including demo profiles, can be removed from **Connections**. The `relay:demo` command restores demo profiles on demand.
- Used English throughout the interface, API messages, and CLI output. Added English documentation for the application's purpose, workflow, and design decisions.
- Removed the PHP arrow-function rule from Relay's repository guidance after confirming the application uses Go and Laravel Go.
- Moved saved MySQL and MariaDB passwords into macOS Keychain and added migration for existing encrypted profiles.
- Restricted the app database and its SQLite sidecar files to the current user. Relay creates the file with mode `0600` and corrects the permissions of an existing database at startup.
- Prevented SQLite connection profiles from using Relay's own app database, including through symbolic or hard links. Saving, testing, comparing, syncing, and transferring all reject that file.
- Gave Data Sync, Data Transfer, and Connections their own URLs. Refresh and browser history restore the selected page.

### Table mapping and comparison

- Added table mapping with **Select all**, search by either table name, and **Select shown** for search results. Removed the fixed limit on the number of mappings.
- Added searchable column selection and an optional per-table scope filter. Full-table comparison is the default. Filters support equality and ranges on shared columns.
- Moved comparison into background jobs that read records incrementally and write results to temporary storage. Removed fixed preview row and statement limits.
- Removed preview files left in the temporary directory by a Relay process that stopped without closing its previews. Cleanup runs at startup and every 10 minutes, and keeps previews that a running process still holds open.
- Added support for shared primary keys, composite keys, non-null unique keys, and comparison by row values and occurrence counts when no shared key exists.
- Allowed extra columns on either side. Relay compares the shared columns, reports omitted columns, and surfaces errors for individual tables while other tables continue comparing.
- Added per-table counts for inserts, updates, deletes, and unchanged rows. Operations can be selected across all tables, per table, or per row. **Selected changes only** finds tables and rows with selected operations.

### Review and apply

- Added side-by-side row comparison with cell changes, row search, and **Changed columns only**. Replaced row pagination with a single scrollable view that loads visible rows on demand.
- Added synchronized vertical scrolling, optional linked horizontal scrolling, adjustable column widths, and matching-row highlights on hover.
- Added a separate SQL preview with statement selection and copy/export support. Applying changes requires explicit action, with an additional confirmation for deletes.
- Added snapshot revalidation, transactional execution, and result verification. Relay rolls back if the destination does not match the reviewed changes.
- Added reusable sync presets and local sync history with source, destination, timestamps, status, and applied row counts.
- Added Data Transfer to replace the contents of mapped destination tables in one transaction after explicit confirmation. Run history records transfers alongside syncs.
- Allowed Data Transfer to replace a parent and its dependent tables with cascading deletes when all affected tables are mapped and can be cleared in dependency order. Errors identify omitted dependent tables.

### Timestamp handling

- Tested comparison using each server's default session time zone. It was initially optional, then made automatic for comparisons based on displayed local time.
- Adopted UTC for MySQL and MariaDB `TIMESTAMP` comparison and writes to preserve the stored instant across servers. The workflow uses this automatically.
- Excluded audit-only differences in `created_at` and `updated_at` from update selection, including camelCase equivalents. Those fields transfer on insert and retain their destination values on update. Business timestamps such as `deleted_at` remain comparable.
