# Relay development notes

## Project scope

Relay focuses on reviewing and applying one-way table data changes in a local workspace. The application uses Laravel Go for its routes, models, console commands, and encryption. The browser interface uses HTML, CSS, and JavaScript.

The original data transfer request became a data synchronization workflow so developers could review inserts, updates, and deletes before copying changes. The workflow starts with saved connections, database selection, and table mapping. Mappings can pair tables with different names. The column picker supports search, selected columns match by name, and Relay discovers row identity from database metadata.

## Comparison and SQL review

The initial workflow required previewing row changes and reviewing the generated SQL before any writes. That review sequence remains part of the workflow. Users can select changes at the table, operation, row, and SQL statement levels. Deletes require explicit confirmation.

Fixed mapping and preview limits prevented comparisons of larger databases. Relay now performs comparisons in background jobs, stages data in temporary SQLite files, and serves visible result windows to the browser. This keeps row comparison scrollable without rendering every record at once. The SQL preview is also loaded in batches. Capacity depends on the underlying databases, available disk space, and memory.

Tables with a shared primary or non-null unique key can show updates to matching rows. Without a shared key, Relay compares shared column values and occurrence counts. Repeated rows are matched as a group by content. If omitted destination columns make the exact delete ambiguous, Relay blocks that delete. Extra columns are skipped and listed in the preview. An insert can use database defaults, and a missing required value blocks the insert. A table that cannot be compared reports an error alongside the results for the other tables.

Before applying SQL, Relay recreates and checks the comparison snapshot, then applies and verifies the changes in a destination transaction. A stale preview must be compared again. Relay also checks destination triggers and cascading foreign keys for effects outside the preview.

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

The app database stores profiles, presets, and sync history in SQLite. Relay encrypts saved profile settings, including passwords. The connections API publishes profile metadata. Relay decrypts a saved password to connect to its database. The matching app key can decrypt a copy of the profile database, so both files need private storage. macOS Keychain was discussed as an OS-managed credential store. The current storage design uses Laravel Go encryption with `APP_KEY`.

Demo connections can be removed like other profiles. The file contents stay on disk. Automatic demo creation happens when the development script creates local configuration for the first time. Later demo restores use `relay:demo` explicitly.

## Documentation and verification

English is the language for the UI, API messages, CLI output, and repository documentation. The README introduces Relay for GitHub readers and explains the problem it solves. Each technical discussion and implementation change is recorded in Markdown under the repository guidance. [Documentation workflow](../AGENTS.md)

The original repository guidance carried over a PHP arrow-function rule. That rule was removed because Relay's application code uses Go.

The sync behavior has been exercised with SQLite fixtures, isolated MySQL servers, and browser checks. The tests cover preview and apply, keyless tables, extra columns, scoped sync, and audit timestamps. The MySQL checks cover cross-server sessions, UTC SQL, and preserving destination audit values on update.
