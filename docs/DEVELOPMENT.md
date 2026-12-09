# Relay development notes

## Project scope

Relay supports one-way synchronization and full-table data replacement in a local workspace. The application uses Laravel Go for its routes, models, console commands, and encryption. The browser interface uses HTML, CSS, and JavaScript.

The original data transfer request became a data synchronization workflow so developers could review inserts, updates, and deletes before copying changes. The workflow starts with saved connections, database selection, and table mapping. Mappings can pair tables with different names. The column picker supports search, selected columns match by name, and Relay discovers row identity from database metadata.

## Comparison and SQL review

The initial workflow required previewing row changes and reviewing the generated SQL before any writes. That review sequence remains part of the workflow. Users can select changes at the table, operation, row, and SQL statement levels. Deletes require explicit confirmation.

Fixed mapping and preview limits prevented comparisons of larger databases. Relay now performs comparisons in background jobs, stages data in temporary SQLite files, and serves visible result windows to the browser. This keeps row comparison scrollable without rendering every record at once. The SQL preview is also loaded in batches. Capacity depends on the underlying databases, available disk space, and memory.

Preview folders originally disappeared only when a preview was closed, cancelled, or expired. A Relay process that stopped without a clean shutdown left its folder, including plain copies of the compared rows, in the temporary directory. Each preview folder now holds an exclusive advisory lock on its `owner.lock` file for as long as the preview is open. The operating system releases that lock when the process exits, including after a crash. The lock file is locked under a temporary name and then renamed into place, so another process never sees it unlocked. A `relay:prune-preview-files` tick runs at startup and every 10 minutes and removes `relay-preview-*` folders whose lock is free. It keeps folders locked by a running process, including previews in another Relay process that shares the same temporary directory.

Folders without a lock file come from builds before this change, or from a process that is still creating one. Relay removes them only after an hour without modification, longer than the 30-minute preview expiry. Platforms without `flock` use only this age rule. A preview in an older Relay process that is still being read, but has not been written for an hour, could be removed. Restarting that process avoids this.

Tables with a shared primary or non-null unique key can show updates to matching rows. Without a shared key, Relay compares shared column values and occurrence counts. Repeated rows are matched as a group by content. If omitted destination columns make the exact delete ambiguous, Relay blocks that delete. Extra columns are skipped and listed in the preview. An insert can use database defaults, and a missing required value blocks the insert. A table that cannot be compared reports an error alongside the results for the other tables.

Before applying SQL, Relay recreates and checks the comparison snapshot, then applies and verifies the changes in a destination transaction. A stale preview must be compared again. Relay also checks destination triggers and cascading foreign keys for effects outside the preview.

## Data Transfer

Data Transfer shares connection and table mapping controls with Data Sync. It immediately replaces every row in the explicitly confirmed destination tables. The backend checks the mappings and column compatibility, reads a source snapshot, deletes child rows before parent rows, and inserts the source rows in the reverse order in one destination transaction. Destination schema and defaults remain in effect. Relay checks for overlapping source and destination tables, destination triggers, and cascading foreign keys before writing.

Transfer jobs report rows copied and removed. Data Sync continues to use row selection and SQL review. Run history identifies both operations.

The initial transfer check rejected every incoming foreign key with a cascading action. Transfer now checks delete actions against the destination mappings and deletion order. A mapped child table is cleared before its parent. A child outside the transfer or a cascading dependency that cannot be ordered safely blocks the run before any writes. An update-only cascade does not trigger this check because a transfer uses DELETE and INSERT. Database constraints remain active throughout the transaction.

Data Sync and Data Transfer have distinct routes so a browser refresh stays on the current workflow. Connections also has its own route. Sidebar navigation updates browser history within the shared workspace, keeping the current connection and table selections during navigation. A full reload restores the page from the URL and starts a new workspace session in the browser.

## Timestamp decisions

MySQL and MariaDB store `TIMESTAMP` values as an instant and interpret text values using the current connection's time zone. The server's default zone, a client's session zone, and Laravel's application zone can differ. MySQL `DATETIME` values represent the date and time as written. [MySQL time zone behavior](https://dev.mysql.com/doc/refman/8.4/en/time-zone-support.html)

Relay briefly compared the displayed times using each server's default zone. That matched the wall-clock values of data written with different zone assumptions. It could also generate an update between two timestamps representing the same actual instant. Relay now uses UTC for both reading and writing `TIMESTAMP` values, and the SQL preview sets the destination session to UTC. Existing values stored at different instants still appear as differences.

Audit columns `created_at`, `updated_at`, `createdAt`, and `updatedAt` are copied for newly inserted rows. Relay keeps the destination's existing values during updates and ignores audit-only differences for matching. They retain their normal comparison role when used as a matching key or when they are the only mapped columns. Other timestamps, including `deleted_at`, still affect comparison and can be updated.

### Laravel trade-offs

- A job that reads only records newer than an `updated_at` watermark can miss an update applied by Relay, because Relay keeps that timestamp at its existing destination value.
- UTC preserves the stored instant. If an earlier write or import stored an incorrect instant, the discrepancy remains visible until the data itself is corrected.
- Audit values still participate in snapshot revalidation before Apply. A background process that updates an audit timestamp after Compare can require another comparison.
- Review `deleted_at` changes carefully. In an Eloquent model using soft deletes, changing between NULL and a timestamp changes whether that row appears in normal queries. [Laravel soft deletes](https://laravel.com/docs/12.x/eloquent#soft-deleting)

### Diagnosing a displayed clock offset

Run this query in the same SQL client connection that displays the values.

```sql
SELECT @@session.time_zone AS session_zone,
       @@global.time_zone AS global_zone,
       @@system_time_zone AS host_zone,
       TIMESTAMPDIFF(MINUTE, UTC_TIMESTAMP(), NOW()) AS session_offset_minutes;
```

`SYSTEM` means that the session follows the database host's zone. Two servers can both report `SYSTEM` while one resolves to UTC and the other to WITA. This explains how a client such as Navicat or TablePlus can show a different clock value when its session follows a server default. If the session offset is zero, compare the `TIMESTAMP` column and `CAST(column_name AS CHAR)` for the same row to see the text MySQL sends. Laravel's date formatting and the timestamps already stored by the application can also affect the values a developer sees.

## Saved profiles and local data

The app database stores profiles, presets, and run history in SQLite. Relay encrypts profile settings with `APP_KEY`. The connections API publishes profile metadata.

The app database was created with the default umask, usually `0644`, so other accounts on the same Mac could read it. Encrypted profiles stayed protected without `APP_KEY`, but presets and run history exposed host, database, and table names. Before Laravel opens the database, Relay creates a missing SQLite file with mode `0600`. On every start it also restricts an existing file and its `-wal`, `-shm`, and `-journal` files. SQLite creates new sidecar files with the database file's permissions. A failed `chmod` logs a warning and does not stop the app. Relay does not restrict the permissions of demo databases or of SQLite files that connection profiles point to.

A SQLite connection profile could previously point at the app database. Using it as the destination of a sync or transfer would overwrite Relay's own profiles, presets, and history. Using it as a source would display Relay's internal tables. Relay now reserves the app database and its `-wal`, `-shm`, and `-journal` paths at startup. Testing or saving a profile rejects those files, and the engine rejects them again when it opens a SQLite connection. This second check covers profiles saved before the change, presets, and Data Transfer. The check compares file identity with `os.SameFile` instead of path text, so symbolic links, hard links, and alternate spellings of the path are rejected too. A profile that already points at the app database stays saved, but comparison, sync, and transfer fail until its path is changed.

The macOS credential design uses the system Security framework to save MySQL and MariaDB passwords as generic password items. The database stores an opaque account reference inside the encrypted profile. Each credential update creates a new item and verifies the password before the profile switches to it. Relay removes the old item after the profile change succeeds. Non-macOS builds retain the encrypted password store. [Apple Keychain item documentation](https://developer.apple.com/documentation/security/ksecclassgenericpassword)

The migration reads legacy encrypted profiles, writes and reads back their Keychain entries, and then clears the password in SQLite. The development script runs the bulk migration before starting Relay. Individual connection use can also migrate a legacy profile. Backups created before migration still require private storage. macOS controls access to Keychain entries and may prompt after a rebuild.

Demo connections can be removed like other profiles. The file contents stay on disk. Automatic demo creation happens when the development script creates local configuration for the first time. Later demo restores use `relay:demo` explicitly.

## Documentation and verification

English is the language for the UI, API messages, CLI output, and repository documentation. The README introduces Relay for GitHub readers and explains the problem it solves. Each technical discussion and implementation change is recorded in Markdown under the repository guidance. [Documentation workflow](../AGENTS.md)

The original repository guidance carried over a PHP arrow-function rule. That rule was removed because Relay's application code uses Go.

To restart the local workspace, stop the running Relay process and run `./scripts/dev` from the checkout. The script rebuilds the current code, applies pending migrations, migrates any remaining saved passwords to Keychain on macOS, and starts Relay on port 8765 using the existing local configuration.

The sync behavior has been exercised with SQLite fixtures, isolated MySQL servers, and browser checks. The tests cover preview and apply, keyless tables, extra columns, scoped sync, and audit timestamps. The MySQL checks cover cross-server sessions, UTC SQL, and preserving destination audit values on update.

Data Transfer was verified in the browser with SQLite demo data and through the API with isolated MySQL servers. These checks covered transfers between databases on the same server and across separate servers, the confirmation step, source preservation, and run history. SQLite regression tests cover empty source tables, foreign key order, and rollback across mapped tables when an insert fails. The Keychain workflow was verified by migrating a legacy encrypted profile, opening it in a separate Relay process, and testing new and edited MySQL profiles.

Cascade checks in SQLite and MySQL cover a mapped child, an omitted child, and an update-only cascade. The MySQL check also verifies that a dependent table in another database blocks the transfer and retains its rows.

Preview cleanup tests cover keeping an open preview, removing a folder whose lock is free, the age rule for folders without a lock, ignoring unrelated temporary folders, and removing a folder when its preview closes. App database tests cover creating a private file, tightening an existing database and its sidecar files, and resolving the database path. Reserved-file tests cover rejecting the app database through its path, an alternate spelling, a symbolic link, a hard link, and its `-wal` file, accepting other SQLite files, and rejecting the app database when the engine opens it.

Browser navigation checks covered direct URLs, refresh on each workspace page, Back and Forward, and retaining table mappings during sidebar navigation.
